// Package typing pastes recognized text into the window that currently has
// keyboard focus. It runs an embedded gjs helper that sends a paste shortcut
// through the xdg-desktop-portal RemoteDesktop interface and remembers the
// portal restore token so the permission dialog is shown only once.
package typing

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// gjsCommand is the interpreter used by the portal helper. It is part of
	// the standard GNOME stack and must be discoverable on PATH.
	gjsCommand = "gjs"

	// linePrefix marks a text segment in the stdin protocol.
	linePrefix = "t "
	// livenessWindow is a short pause before the first write that lets a
	// helper which exits immediately surface its failure through done.
	livenessWindow = 50 * time.Millisecond
	// segmentTimeout bounds a single segment write to the helper.
	segmentTimeout = 2 * time.Second
	// helperCloseTimeout bounds the wait for the helper to drain stdin.
	helperCloseTimeout = 3 * time.Second

	// portalCacheDir and portalTokenFile must match TOKEN_PATH in portal.js.
	portalCacheDir  = "tinyasr"
	portalTokenFile = "portal-restore-token"
	// preserveClipboardArg tells portal.js to restore the previous clipboard
	// after each pasted segment.
	preserveClipboardArg = "preserve-clipboard"
)

//go:embed portal.js
var portalScript string

// Config configures pasting recognized text into the focused window.
type Config struct {
	// Enabled turns pasting into the focused window on or off.
	Enabled bool
	// PreserveClipboard restores the previous clipboard contents after the
	// pasted text instead of leaving recognized text there.
	PreserveClipboard bool
}

// Typist sends recognized text to the focused window.
type Typist interface {
	// Start establishes the paste session before the first segment.
	Start(ctx context.Context) error
	// Type sends one recognized text segment.
	Type(text string) error
	// Close finishes the session and releases the helper process.
	Close() error
}

// Client is the default Typist implementation backed by an external helper
// process. The zero value is not usable; call New.
type Client struct {
	cfg Config

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *lockedBuffer
	done   chan struct{}

	mu     sync.Mutex
	broken bool
}

// New returns a Typist for cfg.
func New(cfg Config) *Client {
	return &Client{cfg: cfg}
}

// RestoreTokenPath returns the path of the cached xdg-desktop-portal
// RemoteDesktop restore token.
func RestoreTokenPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache directory: %w", err)
	}
	return filepath.Join(dir, portalCacheDir, portalTokenFile), nil
}

// ClearRestoreToken removes the cached portal restore token. A missing token is
// not an error.
func ClearRestoreToken() error {
	path, err := RestoreTokenPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove portal restore token: %w", err)
	}
	return nil
}

// Start launches the helper and creates the portal session. A failure to
// start is not fatal: callers can still deliver recognized text through the
// terminal and clipboard.
func (c *Client) Start(ctx context.Context) error {
	if !c.cfg.Enabled {
		return errors.New("typing is disabled")
	}

	if _, err := exec.LookPath(gjsCommand); err != nil {
		return fmt.Errorf("typing: gjs is not installed: %w", err)
	}
	args := []string{"-c", portalScript}
	if c.cfg.PreserveClipboard {
		args = append(args, preserveClipboardArg)
	}
	cmd := exec.Command(gjsCommand, args...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("typing: create stdin pipe: %w", err)
	}
	stderr := newLockedBuffer()

	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("typing: start helper: %w", err)
	}

	c.mu.Lock()
	c.cmd = cmd
	c.stdin = stdin
	c.stderr = stderr
	c.done = make(chan struct{})
	c.broken = false
	c.mu.Unlock()

	go func() {
		_ = cmd.Wait()
		close(c.done)
	}()

	if err := ctx.Err(); err != nil {
		return errors.Join(errors.New("typing: context canceled before typing"), err)
	}
	return nil
}

// Type sends one recognized text segment to the helper. Empty texts are
// skipped without error.
func (c *Client) Type(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}

	c.mu.Lock()
	stdin, done := c.stdin, c.done
	broken := c.broken
	c.mu.Unlock()

	if broken || stdin == nil || done == nil {
		return errors.New("typing: session is not active")
	}

	// A dead helper can still accept the write into the kernel pipe buffer,
	// so give it a short window to report an early exit first.
	liveness := time.NewTimer(livenessWindow)
	defer liveness.Stop()
	select {
	case <-done:
		c.markBroken()
		return fmt.Errorf("typing: helper exited early: %s", c.stderrText())
	case <-liveness.C:
	}

	// Keep writes fast: a blocked write must not delay recognition of the
	// following segments, so cap it with a short deadline.
	writeCtx, cancel := context.WithTimeout(context.Background(), segmentTimeout)
	defer cancel()
	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(stdin, linePrefix+encodeSegment(text)+"\n")
		written <- err
	}()

	select {
	case err := <-written:
		if err == nil {
			// The write can also succeed into the buffer of an already dead
			// helper: check again that the helper is still alive.
			select {
			case <-done:
				c.markBroken()
				return fmt.Errorf("typing: helper exited early: %s", c.stderrText())
			default:
				return nil
			}
		}
		c.markBroken()
		return fmt.Errorf("typing: send segment: %w (%s)", err, c.stderrText())
	case <-done:
		c.markBroken()
		return fmt.Errorf("typing: helper exited early: %s", c.stderrText())
	case <-writeCtx.Done():
		c.markBroken()
		return fmt.Errorf("typing: send segment timed out")
	}
}

// Close closes the helper stdin, waits for it to drain pending segments and
// terminates the helper if it does not exit in time.
func (c *Client) Close() error {
	c.mu.Lock()
	cmd, stdin, done := c.cmd, c.stdin, c.done
	c.mu.Unlock()

	if cmd == nil {
		return nil
	}

	var errs []error
	if stdin != nil {
		// The helper may have exited early, in which case cmd.Wait has already
		// closed the pipe and its stdin pipe reports os.ErrClosed.
		if err := stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, fmt.Errorf("close helper stdin: %w", err))
		}
	}

	select {
	case <-done:
	case <-time.After(helperCloseTimeout):
		_ = cmd.Process.Kill()
		<-done
		errs = append(errs, fmt.Errorf("typing: helper did not exit in %s", helperCloseTimeout))
	}
	return errors.Join(errs...)
}

func (c *Client) markBroken() {
	c.mu.Lock()
	c.broken = true
	c.mu.Unlock()
}

func (c *Client) stderrText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stderr == nil {
		return "no helper output"
	}
	return c.stderr.String()
}

// encodeSegment encodes one text segment for the stdin protocol.
func encodeSegment(text string) string {
	return base64.StdEncoding.EncodeToString([]byte(text))
}

// lockedBuffer is a bounded, concurrency-safe stderr sink.
type lockedBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func newLockedBuffer() *lockedBuffer {
	return &lockedBuffer{}
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 4 * 1024
	if b.sb.Len()+len(p) > limit {
		return len(p), nil
	}
	return b.sb.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.TrimSpace(b.sb.String())
	if text == "" {
		text = "no helper output"
	}
	return text
}
