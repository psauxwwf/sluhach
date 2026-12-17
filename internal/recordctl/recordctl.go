// Package recordctl coordinates the active in-process recording between
// sluhach processes so a second `sluhach recognize` invocation can stop it.
package recordctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"sluhach/pkg/stt"
)

const (
	socketName     = "record.sock"
	dialTimeout    = time.Second
	requestTimeout = 2 * time.Second
	stopRequest    = "stop\n"
	stopReply      = "ok\n"
)

// Session owns the active recording control socket. Its Context is canceled
// with stt.ErrStopRequested when another invocation asks recording to stop.
type Session struct {
	ctx    context.Context
	cancel context.CancelCauseFunc

	dir      *os.File
	listener *net.UnixListener
	socket   string

	stopOnce  sync.Once
	closeOnce sync.Once
	closeErr  error
}

// Begin registers a new active in-process recording under root. If another
// recording is already active, it is asked to stop and Begin returns
// (nil, true, nil). Otherwise Begin returns a Session whose Context must be
// used for recognition, and stopped is false. Call Close when done.
func Begin(parent context.Context, root string) (*Session, bool, error) {
	dirPath, err := controlDir(root)
	if err != nil {
		return nil, false, err
	}
	dir, err := os.Open(dirPath)
	if err != nil {
		return nil, false, fmt.Errorf("open recording control directory: %w", err)
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = dir.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			socket := filepath.Join(dirPath, socketName)
			if err := requestStop(parent, socket); err != nil {
				return nil, false, err
			}
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("lock recording control directory: %w", err)
	}

	socket := filepath.Join(dirPath, socketName)
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			_ = unlock(dir)
			return nil, false, fmt.Errorf("%s is not a socket", socket)
		}
		if err := os.Remove(socket); err != nil {
			_ = unlock(dir)
			return nil, false, fmt.Errorf("remove stale recording socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = unlock(dir)
		return nil, false, err
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		_ = unlock(dir)
		return nil, false, fmt.Errorf("listen recording socket: %w", err)
	}
	// The socket is removed explicitly while the directory lock is still held.
	listener.SetUnlinkOnClose(false)
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(socket)
		_ = unlock(dir)
		return nil, false, fmt.Errorf("set recording socket permissions: %w", err)
	}

	ctx, cancel := context.WithCancelCause(parent)
	s := &Session{
		ctx:      ctx,
		cancel:   cancel,
		dir:      dir,
		listener: listener,
		socket:   socket,
	}
	go s.accept()
	return s, false, nil
}

// Context returns the context that is canceled with stt.ErrStopRequested when
// a stop request arrives, or when the parent context is canceled.
func (s *Session) Context() context.Context {
	return s.ctx
}

// Close stops accepting stop requests, removes the control socket and releases
// the active-recording lock. Close is idempotent.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		var errs []error
		if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, fmt.Errorf("close recording socket: %w", err))
		}
		if err := os.Remove(s.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove recording socket: %w", err))
		}
		if err := unlock(s.dir); err != nil {
			errs = append(errs, err)
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *Session) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Session) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return
	}
	if line != stopRequest {
		return
	}
	s.stopOnce.Do(func() {
		s.cancel(stt.ErrStopRequested)
	})
	_, _ = io.WriteString(conn, stopReply)
}

func requestStop(ctx context.Context, socket string) error {
	deadline := time.Now().Add(requestTimeout)
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		conn, err := net.DialTimeout("unix", socket, dialTimeout)
		if err == nil {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(requestTimeout))
			if _, err := io.WriteString(conn, stopRequest); err != nil {
				return fmt.Errorf("send stop recording request: %w", err)
			}
			reply, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				return fmt.Errorf("read stop recording reply: %w", err)
			}
			if reply != stopReply {
				return fmt.Errorf("unexpected stop recording reply %q", reply)
			}
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("stop recording: %w", lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func controlDir(root string) (string, error) {
	if root == "" {
		root = os.TempDir()
	}
	dir := filepath.Join(root, fmt.Sprintf("sluhach-%d-record", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create recording control directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("recording control directory %s must be owned by the current user and private (0700)", dir)
	}
	return dir, nil
}

func unlock(dir *os.File) error {
	var errs []error
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_UN); err != nil {
		errs = append(errs, fmt.Errorf("unlock recording control directory: %w", err))
	}
	if err := dir.Close(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
