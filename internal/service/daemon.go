package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"sluhach/pkg/stt"
)

// RunDaemon runs the background daemon. The ready file receives the startup
// reply once the model is loaded and the socket is listening.
func RunDaemon(
	ctx context.Context,
	data string,
	ready *os.File,
	newEngine func(Options) (Engine, error),
) (result error) {
	var l launch
	sent := false
	defer func() {
		if !sent && ready != nil {
			message := "service exited before starting"
			if result != nil {
				message = result.Error()
			}
			_ = json.NewEncoder(ready).Encode(Reply{Error: message})
			_ = ready.Close()
		}
	}()
	if err := json.Unmarshal([]byte(data), &l); err != nil {
		return fmt.Errorf("decode service options: %w", err)
	}
	if err := l.Options.Validate(); err != nil {
		return err
	}
	dir, err := serviceDirAt(l.Root)
	if err != nil {
		return err
	}
	eng, err := newEngine(l.Options)
	if err != nil {
		return fmt.Errorf("create engine: %w", err)
	}
	defer eng.Unload()
	if err := eng.Warm(ctx, l.Options.Model); err != nil {
		return fmt.Errorf("preload model %q: %w", l.Options.Model, err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, socketName))
	if err != nil {
		return fmt.Errorf("listen service socket: %w", err)
	}
	// Cleanup is serialized with start/stop; automatic unlink could otherwise
	// remove the socket of a newly started process during restart.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	dirFile, err := os.Open(dir)
	if err != nil {
		listener.Close()
		return err
	}
	defer dirFile.Close()
	dirInfo, err := dirFile.Stat()
	if err != nil {
		listener.Close()
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	defer func() {
		if !sent {
			return // The parent handles unsuccessful starts while holding the lock.
		}
		lock, err := lockService(l.Root)
		if err != nil {
			return
		}
		defer unlockService(lock)
		current, err := os.Lstat(dir)
		if err == nil && os.SameFile(dirInfo, current) {
			// A new process may have started in the same directory after
			// our listener closed but before we acquired the lock.
			if _, err := requestAt(context.Background(), filepath.Join(dir, socketName), Request{Action: "info"}, requestTimeout); !errors.Is(err, ErrNotRunning) {
				return
			}
			if err := removeServiceDir(dir); err != nil {
				logger.Error("remove service directory", "error", err)
			}
		}
	}()
	defer listener.Close()
	if err := os.Chmod(listener.Addr().String(), 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &daemon{
		engine: eng,
		opts:   l.Options,
		logger: logger,
		cancel: cancel,
		touch:  make(chan struct{}, 1),
	}
	d.lastUsed = time.Now()
	go d.idleLoop(ctx)
	go d.accept(ctx, listener)

	reply := Reply{PID: os.Getpid(), LoadedModel: eng.Loaded(), Options: l.Options}
	if err := json.NewEncoder(ready).Encode(reply); err != nil {
		return err
	}
	_ = ready.Close()
	sent = true
	<-ctx.Done()
	return nil
}

type daemon struct {
	engine Engine
	opts   Options
	logger *slog.Logger
	cancel context.CancelFunc

	recognizeMu sync.Mutex

	mu       sync.Mutex
	lastUsed time.Time
	busy     bool
	touch    chan struct{}

	activeCancel context.CancelCauseFunc
}

func (d *daemon) accept(ctx context.Context, listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go d.handle(ctx, conn)
	}
}

func (d *daemon) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(requestTimeout))
	var req Request
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&req); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	response := Reply{PID: os.Getpid(), Options: d.opts}
	switch req.Action {
	case "info":
		response.LoadedModel = d.engine.Loaded()
	case "stop":
		response.LoadedModel = d.engine.Loaded()
		d.writeReply(conn, response)
		d.cancel()
		return
	case "stop-recording":
		response.Stopped = d.stopRecording()
		response.LoadedModel = d.engine.Loaded()
	case "recognize":
		model := req.Model
		if model == "" {
			model = d.opts.Model
		}
		input := d.opts.Input
		if req.Input != nil {
			input = *req.Input
		}
		language := d.opts.Language
		if req.Language != nil {
			language = *req.Language
		}
		d.beginUse()
		text, err := d.recognize(ctx, model, req.Wait, input, language)
		d.endUse()
		if err != nil {
			response.Error = err.Error()
		} else {
			response.Text = text
		}
		response.LoadedModel = d.engine.Loaded()
	default:
		response.Error = "unknown service command"
	}
	d.writeReply(conn, response)
}

func (d *daemon) writeReply(conn net.Conn, reply Reply) {
	_ = conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	_ = json.NewEncoder(conn).Encode(reply)
}

func (d *daemon) recognize(ctx context.Context, model string, wait int, input string, language string) (string, error) {
	d.recognizeMu.Lock()
	defer d.recognizeMu.Unlock()
	recCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	d.mu.Lock()
	d.activeCancel = cancel
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.activeCancel = nil
		d.mu.Unlock()
	}()
	return d.engine.Recognize(recCtx, model, wait, input, language)
}

func (d *daemon) stopRecording() bool {
	d.mu.Lock()
	cancel := d.activeCancel
	d.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel(stt.ErrStopRequested)
	return true
}

func (d *daemon) beginUse() {
	d.mu.Lock()
	d.busy = true
	d.lastUsed = time.Now()
	d.mu.Unlock()
	d.notifyTouch()
}

func (d *daemon) endUse() {
	d.mu.Lock()
	d.busy = false
	d.lastUsed = time.Now()
	d.mu.Unlock()
	d.notifyTouch()
}

func (d *daemon) notifyTouch() {
	select {
	case d.touch <- struct{}{}:
	default:
	}
}

func (d *daemon) idleLoop(ctx context.Context) {
	timer := time.NewTimer(d.opts.IdleTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.touch:
			resetTimer(timer, d.opts.IdleTimeout)
		case <-timer.C:
			d.unloadIfIdle()
			timer.Reset(d.opts.IdleTimeout)
		}
	}
}

func (d *daemon) unloadIfIdle() {
	d.mu.Lock()
	if d.busy || time.Since(d.lastUsed) < d.opts.IdleTimeout {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	model := d.engine.Loaded()
	if model == "" {
		return
	}
	d.engine.Unload()
	d.logger.Info("unloaded idle model", "model", model)
}

func resetTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}
