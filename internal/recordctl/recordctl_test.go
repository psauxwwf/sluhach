package recordctl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sluhach/pkg/stt"
)

func TestSecondBeginStopsActiveRecording(t *testing.T) {
	root := t.TempDir()

	first, stopped, err := Begin(context.Background(), root)
	if err != nil {
		t.Fatalf("first Begin: %v", err)
	}
	if stopped {
		t.Fatal("first Begin reported stopped")
	}
	firstCtx := first.Context()

	second, stopped, err := Begin(context.Background(), root)
	if err != nil {
		t.Fatalf("second Begin: %v", err)
	}
	if second != nil {
		t.Fatal("second Begin returned a session")
	}
	if !stopped {
		t.Fatal("second Begin did not report stopping active recording")
	}
	if !errors.Is(context.Cause(firstCtx), stt.ErrStopRequested) {
		t.Fatalf("first context cause = %v, want stt.ErrStopRequested", context.Cause(firstCtx))
	}

	// While the first session is still alive, repeated presses keep acting
	// as stop requests instead of starting a second recording.
	third, stopped, err := Begin(context.Background(), root)
	if err != nil {
		t.Fatalf("third Begin: %v", err)
	}
	if third != nil || !stopped {
		t.Fatalf("third Begin = (%v, %v), want (nil, true)", third, stopped)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	socket := filepath.Join(root, fmt.Sprintf("sluhach-%d-record", os.Getuid()), socketName)
	if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket still exists after Close: %v", err)
	}

	next, stopped, err := Begin(context.Background(), root)
	if err != nil {
		t.Fatalf("Begin after Close: %v", err)
	}
	if stopped {
		t.Fatal("Begin after Close reported stopped")
	}
	if err := next.Close(); err != nil {
		t.Fatalf("next Close: %v", err)
	}
}

func TestBeginReplacesStaleSocket(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, fmt.Sprintf("sluhach-%d-record", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, socketName)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socket); err != nil {
		t.Fatalf("stale socket missing: %v", err)
	}

	session, stopped, err := Begin(context.Background(), root)
	if err != nil {
		t.Fatalf("Begin with stale socket: %v", err)
	}
	if stopped {
		t.Fatal("Begin with stale socket reported stopped")
	}
	ctx := session.Context()
	other, stopped, err := Begin(context.Background(), root)
	if err != nil || other != nil || !stopped {
		t.Fatalf("second Begin after stale cleanup = (%v, %v, %v)", other, stopped, err)
	}
	if !errors.Is(context.Cause(ctx), stt.ErrStopRequested) {
		t.Fatalf("context cause = %v, want stt.ErrStopRequested", context.Cause(ctx))
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestControlDirectoryMustBePrivate(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, fmt.Sprintf("sluhach-%d-record", os.Getuid()))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Begin(context.Background(), root); err == nil || !strings.Contains(err.Error(), "private") {
		t.Fatalf("Begin with non-private directory: %v", err)
	}
}

func TestBeginRespectsParentCancellation(t *testing.T) {
	root := t.TempDir()
	parent, cancel := context.WithCancel(context.Background())
	session, stopped, err := Begin(parent, root)
	if err != nil || stopped {
		t.Fatalf("Begin = (%v, %v, %v)", session, stopped, err)
	}
	cancel()
	if !errors.Is(session.Context().Err(), context.Canceled) {
		t.Fatalf("session context error = %v, want context.Canceled", session.Context().Err())
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
