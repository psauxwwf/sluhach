// Package service manages the background daemon that keeps a speech
// recognition model warm in memory and serves recognition requests over a
// private Unix socket.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"sluhach/pkg/transcribe"
)

// DaemonArg is the hidden command-line argument used to re-exec the binary as
// the background daemon.
const DaemonArg = "__sluhach_daemon"

const (
	socketName = "service.sock"
	logName    = "service.log"

	dialTimeout      = 2 * time.Second
	requestTimeout   = 10 * time.Second
	recognizeTimeout = time.Hour
	startTimeout     = time.Minute
	stopTimeout      = 10 * time.Second
	stopPollInterval = 25 * time.Millisecond
)

// ErrNotRunning is returned when the background service is not running.
var ErrNotRunning = errors.New("service is not running")

// Options describes the model preloaded by the daemon, its compute backend
// and its idle policy.
type Options struct {
	ModelDir    string             `json:"model_dir"`
	Model       string             `json:"model"`
	IdleTimeout time.Duration      `json:"idle_timeout"`
	Backend     transcribe.Backend `json:"backend,omitempty"`
	Input       string             `json:"input,omitempty"`
	Language    string             `json:"language,omitempty"`
}

// Validate reports whether the options are usable by the daemon.
func (o Options) Validate() error {
	if o.ModelDir == "" {
		return errors.New("model directory must not be empty")
	}
	if o.Model == "" {
		return errors.New("model must not be empty")
	}
	if o.IdleTimeout <= 0 {
		return errors.New("idle timeout must be positive")
	}
	if o.Backend != "" {
		if _, err := transcribe.ParseBackend(string(o.Backend)); err != nil {
			return fmt.Errorf("backend: %w", err)
		}
	}
	return nil
}

// Request is a command sent to the daemon over its Unix socket.
type Request struct {
	Action   string  `json:"action"`
	Model    string  `json:"model,omitempty"`
	Wait     int     `json:"wait,omitempty"`
	Input    *string `json:"input,omitempty"`
	Language *string `json:"language,omitempty"`
}

// Reply is a daemon response to a Request or the readiness notification.
type Reply struct {
	Error       string  `json:"error,omitempty"`
	PID         int     `json:"pid,omitempty"`
	LoadedModel string  `json:"loaded_model,omitempty"`
	Text        string  `json:"text,omitempty"`
	Stopped     bool    `json:"stopped,omitempty"`
	Options     Options `json:"options"`
}

// Engine is the speech recognition engine whose model the daemon keeps in
// memory.
type Engine interface {
	// Warm loads model into memory unless it is already loaded.
	Warm(ctx context.Context, model string) error
	// Loaded returns the name of the model currently in memory, or "".
	Loaded() string
	// Unload frees the model currently in memory.
	Unload()
	// Recognize records audio and recognizes speech using model, input device
	// (empty selects the system default) and language hint ("auto" or empty
	// selects automatic language handling).
	Recognize(ctx context.Context, model string, wait int, input string, language string) (string, error)
}

// OptionChanges describes which options the user explicitly set on restart.
type OptionChanges struct {
	Model       bool
	IdleTimeout bool
	Backend     bool
	Input       bool
	Language    bool
}

// Service manages the background daemon lifecycle and talks to it over a Unix
// socket.
type Service struct {
	root       string
	executable func() (string, error)
}

// New returns a Service that stores its socket and log under root for the
// current user.
func New(root string) *Service {
	return &Service{root: root, executable: os.Executable}
}

type launch struct {
	Root    string  `json:"root"`
	Options Options `json:"options"`
}

// Info returns the daemon status.
func (s *Service) Info(ctx context.Context) (Reply, error) {
	return s.infoAt(ctx, s.socketPath())
}

// Recognize asks the daemon to record audio from input and recognize speech.
// An empty input selects the system default input device; an empty or "auto"
// language selects automatic language handling.
func (s *Service) Recognize(ctx context.Context, model string, wait int, input string, language string) (string, error) {
	reply, err := s.request(ctx, s.socketPath(), Request{
		Action:   "recognize",
		Model:    model,
		Wait:     wait,
		Input:    &input,
		Language: &language,
	}, recognizeTimeout)
	if err != nil {
		return "", err
	}
	return reply.Text, nil
}

// StopRecording asks the daemon to stop the active recognition's recording
// early and transcribe the audio captured so far. It reports whether a
// recognition was active.
func (s *Service) StopRecording(ctx context.Context) (bool, error) {
	reply, err := s.request(ctx, s.socketPath(), Request{Action: "stop-recording"}, requestTimeout)
	if err != nil {
		return false, err
	}
	return reply.Stopped, nil
}

// Start starts the background daemon and preloads the configured model. The
// boolean result reports whether the service was already running.
func (s *Service) Start(ctx context.Context, opts Options) (Reply, bool, error) {
	if err := opts.Validate(); err != nil {
		return Reply{}, false, err
	}
	lock, err := lockService(s.root)
	if err != nil {
		return Reply{}, false, err
	}
	defer unlockService(lock)

	dir, err := s.serviceDir()
	if err != nil {
		return Reply{}, false, err
	}
	socket := filepath.Join(dir, socketName)
	if running, err := s.infoAt(ctx, socket); err == nil {
		return running, true, nil
	} else if !errors.Is(err, ErrNotRunning) {
		return Reply{}, false, fmt.Errorf("contact service: %w", err)
	}
	reply, err := s.startService(ctx, dir, opts)
	if err != nil {
		if cleanupErr := removeServiceDir(dir); cleanupErr != nil {
			return Reply{}, false, errors.Join(err, cleanupErr)
		}
		return Reply{}, false, err
	}
	return reply, false, nil
}

// Restart stops the running daemon, if any, and starts a new one. Options from
// the previous daemon are preserved unless OptionChanges marks a flag as overridden.
func (s *Service) Restart(ctx context.Context, opts Options, changed OptionChanges) (Reply, error) {
	if err := opts.Validate(); err != nil {
		return Reply{}, err
	}
	lock, err := lockService(s.root)
	if err != nil {
		return Reply{}, err
	}
	defer unlockService(lock)

	dir, err := s.serviceDir()
	if err != nil {
		return Reply{}, err
	}
	socket := filepath.Join(dir, socketName)
	startOpts := opts

	previous, stopErr := s.stopService(ctx, socket)
	switch {
	case errors.Is(stopErr, ErrNotRunning):
		if err := removeServiceDir(dir); err != nil {
			return Reply{}, errors.Join(stopErr, err)
		}
		dir, err = s.serviceDir()
		if err != nil {
			return Reply{}, err
		}
	case stopErr != nil:
		if _, probeErr := s.infoAt(ctx, socket); errors.Is(probeErr, ErrNotRunning) {
			if cleanupErr := removeServiceDir(dir); cleanupErr != nil {
				return Reply{}, errors.Join(stopErr, cleanupErr)
			}
		}
		return Reply{}, stopErr
	default:
		if err := removeServiceDir(dir); err != nil {
			return Reply{}, err
		}
		dir, err = s.serviceDir()
		if err != nil {
			return Reply{}, err
		}
		merged := previous.Options
		if merged.ModelDir == "" {
			merged.ModelDir = opts.ModelDir
		}
		if merged.Backend == "" {
			merged.Backend = opts.Backend
		}
		if merged.Input == "" {
			merged.Input = opts.Input
		}
		if merged.Language == "" {
			merged.Language = opts.Language
		}
		if changed.Model {
			merged.Model = opts.Model
		}
		if changed.IdleTimeout {
			merged.IdleTimeout = opts.IdleTimeout
		}
		if changed.Backend {
			merged.Backend = opts.Backend
		}
		if changed.Input {
			merged.Input = opts.Input
		}
		if changed.Language {
			merged.Language = opts.Language
		}
		if err := merged.Validate(); err != nil {
			return Reply{}, fmt.Errorf("previous service options: %w", err)
		}
		startOpts = merged
	}

	reply, err := s.startService(ctx, dir, startOpts)
	if err != nil {
		if cleanupErr := removeServiceDir(dir); cleanupErr != nil {
			return Reply{}, errors.Join(err, cleanupErr)
		}
		return Reply{}, err
	}
	return reply, nil
}

// Stop stops the background daemon and removes its private directory.
func (s *Service) Stop(ctx context.Context) error {
	lock, err := lockService(s.root)
	if err != nil {
		return err
	}
	defer unlockService(lock)

	dir, err := s.serviceDir()
	if err != nil {
		return err
	}
	socket := filepath.Join(dir, socketName)
	if _, err := s.stopService(ctx, socket); err != nil {
		if errors.Is(err, ErrNotRunning) {
			if _, probeErr := s.infoAt(ctx, socket); errors.Is(probeErr, ErrNotRunning) {
				if cleanupErr := removeServiceDir(dir); cleanupErr != nil {
					return errors.Join(err, cleanupErr)
				}
			}
			return err
		}
		if _, probeErr := s.infoAt(ctx, socket); errors.Is(probeErr, ErrNotRunning) {
			if cleanupErr := removeServiceDir(dir); cleanupErr != nil {
				return errors.Join(err, cleanupErr)
			}
		}
		return err
	}
	if err := removeServiceDir(dir); err != nil {
		return err
	}
	return nil
}

func (s *Service) socketPath() string {
	return filepath.Join(s.dirPath(), socketName)
}

func (s *Service) dirPath() string {
	return filepath.Join(s.root, fmt.Sprintf("sluhach-%d", os.Getuid()))
}

func (s *Service) serviceDir() (string, error) {
	return serviceDirAt(s.root)
}

// serviceDirAt creates and validates a service directory private to the user:
// possession of the socket permits stopping the service.
func serviceDirAt(base string) (string, error) {
	dir := filepath.Join(base, fmt.Sprintf("sluhach-%d", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create service directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("service directory %s must be owned by the current user and private (0700)", dir)
	}
	return dir, nil
}

// Lock the existing root directory so deleting the service directory cannot
// split concurrent commands across different lock-file inodes.
func lockService(root string) (*os.File, error) {
	lock, err := os.Open(root)
	if err != nil {
		return nil, fmt.Errorf("open service root: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock service root: %w", err)
	}
	return lock, nil
}

func unlockService(lock *os.File) {
	_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	_ = lock.Close()
}

func removeServiceDir(dir string) error {
	for _, name := range []string{socketName, logName} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if name == socketName && info.Mode()&os.ModeSocket == 0 ||
			name != socketName && !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to remove unexpected file %s", path)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove service directory: %w", err)
	}
	return nil
}

func (s *Service) infoAt(ctx context.Context, socket string) (Reply, error) {
	return s.request(ctx, socket, Request{Action: "info"}, requestTimeout)
}

func (s *Service) request(ctx context.Context, socket string, req Request, timeout time.Duration) (Reply, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		if socketUnavailable(err) {
			return Reply{}, ErrNotRunning
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Reply{}, ctxErr
		}
		return Reply{}, fmt.Errorf("dial service: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return Reply{}, err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stop()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Reply{}, ctxErr
		}
		return Reply{}, fmt.Errorf("send service request: %w", err)
	}
	var reply Reply
	if err := json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&reply); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Reply{}, ctxErr
		}
		return Reply{}, fmt.Errorf("read service reply: %w", err)
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func requestAt(ctx context.Context, socket string, req Request, timeout time.Duration) (Reply, error) {
	return (&Service{}).request(ctx, socket, req, timeout)
}

func socketUnavailable(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func (s *Service) stopService(ctx context.Context, socket string) (Reply, error) {
	reply, err := s.request(ctx, socket, Request{Action: "stop"}, requestTimeout)
	if errors.Is(err, ErrNotRunning) {
		return reply, ErrNotRunning
	}
	if err != nil {
		return reply, fmt.Errorf("stop service: %w", err)
	}
	deadline := time.Now().Add(stopTimeout)
	for time.Now().Before(deadline) {
		_, err := s.infoAt(ctx, socket)
		if errors.Is(err, ErrNotRunning) {
			return reply, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return reply, ctxErr
		}
		select {
		case <-ctx.Done():
			return reply, ctx.Err()
		case <-time.After(stopPollInterval):
		}
	}
	return reply, errors.New("timed out waiting for service to stop")
}

func (s *Service) startService(ctx context.Context, dir string, opts Options) (Reply, error) {
	socket := filepath.Join(dir, socketName)
	// Only a socket may be removed; never remove a user-created file.
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return Reply{}, fmt.Errorf("%s is not a socket", socket)
		}
		if err := os.Remove(socket); err != nil {
			return Reply{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Reply{}, err
	}
	executable, err := s.executable()
	if err != nil {
		return Reply{}, fmt.Errorf("find executable: %w", err)
	}
	data, err := json.Marshal(launch{Root: s.root, Options: opts})
	if err != nil {
		return Reply{}, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return Reply{}, err
	}
	defer reader.Close()
	defer writer.Close()
	logFile, err := os.OpenFile(filepath.Join(dir, logName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return Reply{}, err
	}
	defer logFile.Close()
	cmd := exec.Command(executable, DaemonArg, string(data))
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.ExtraFiles = []*os.File{writer}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return Reply{}, fmt.Errorf("start daemon: %w", err)
	}
	_ = writer.Close()
	type result struct {
		reply Reply
		err   error
	}
	ready := make(chan result, 1)
	go func() {
		var reply Reply
		err := json.NewDecoder(io.LimitReader(reader, 64*1024)).Decode(&reply)
		ready <- result{reply, err}
	}()
	timer := time.NewTimer(startTimeout)
	defer timer.Stop()
	select {
	case result := <-ready:
		if result.err != nil || result.reply.Error != "" {
			_ = cmd.Wait()
			if result.reply.Error != "" {
				return result.reply, errors.New(result.reply.Error)
			}
			return result.reply, fmt.Errorf("service failed to start: %w", result.err)
		}
		_ = cmd.Process.Release()
		return result.reply, nil
	case <-timer.C:
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Reply{}, errors.New("timed out starting service")
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Reply{}, ctx.Err()
	}
}
