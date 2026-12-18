// Package typing sends recognized text to the window that currently has
// keyboard focus. The default backend runs a gjs helper that delivers text
// through the xdg-desktop-portal RemoteDesktop interface, without installing
// third-party packages. A custom command backend is provided as a fallback.
package typing

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// BackendPortal uses the embedded gjs helper and xdg-desktop-portal.
	// It is the default and requires no third-party packages.
	BackendPortal = "portal"
	// BackendCommand runs a custom command that reads the same line protocol
	// on stdin and types the decoded text itself.
	BackendCommand = "command"

	// gjsCommand is the interpreter used for the portal backend. It is part of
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
)

//go:embed portal.js
var portalScript string

// Config configures live dictation typing. A zero value is valid and uses
// the portal backend.
type Config struct {
	// Enabled turns live typing into the focused window on or off.
	Enabled bool
	// Backend is "portal" (default) or "command".
	Backend string
	// Command is the helper program for the command backend. Empty selects
	// the embedded portal helper.
	Command string
}

// Typist sends recognized text to the focused window.
type Typist interface {
	// Start establishes the typing session before the first segment.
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

// New returns a Typist for cfg. A zero Config uses the portal backend.
func New(cfg Config) *Client {
	if cfg.Backend == "" {
		cfg.Backend = BackendPortal
	}
	return &Client{cfg: cfg}
}

// Start launches the helper and creates the portal session. A failure to
// start is not fatal: callers can fall back to clipboard delivery.
func (c *Client) Start(ctx context.Context) error {
	if !c.cfg.Enabled {
		return errors.New("typing is disabled")
	}

	var cmd *exec.Cmd
	switch c.cfg.Backend {
	case BackendPortal:
		if _, err := exec.LookPath(gjsCommand); err != nil {
			return fmt.Errorf("typing: gjs is not installed: %w", err)
		}
		cmd = exec.Command(gjsCommand, "-c", portalScript)
	case BackendCommand:
		if strings.TrimSpace(c.cfg.Command) == "" {
			return errors.New("typing: command must not be empty for the command backend")
		}
		cmd = exec.Command(c.cfg.Command)
	default:
		return fmt.Errorf("typing: unknown backend %q", c.cfg.Backend)
	}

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
		if err := stdin.Close(); err != nil {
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

// Failed reports whether the typing session is no longer usable.
func (c *Client) Failed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.broken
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
	mu  sync.Mutex
	sb  strings.Builder
	err error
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
