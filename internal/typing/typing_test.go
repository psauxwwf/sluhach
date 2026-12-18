package typing

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// writeHelper writes a POSIX shell helper program into a temporary directory
// and returns its path. The helper receives text segments on stdin using the
// "t <base64>" line protocol.
func writeHelper(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	script := "#!/bin/sh\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write helper %s: %v", name, err)
	}
	return path
}

func TestNewDefaultsToPortal(t *testing.T) {
	client := New(Config{})
	if client.cfg.Backend != BackendPortal {
		t.Fatalf("default backend = %q, want %q", client.cfg.Backend, BackendPortal)
	}
}

func TestStartDisabled(t *testing.T) {
	client := New(Config{Enabled: false, Backend: BackendCommand})
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("Start: expected error with typing disabled")
	}
	if err := client.Type("текст"); err == nil {
		t.Fatal("Type: expected error without an active session")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close without Start: %v", err)
	}
}

func TestStartUnknownBackend(t *testing.T) {
	client := New(Config{Enabled: true, Backend: "unknown"})
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("Start: expected error for unknown backend")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close after failed Start: %v", err)
	}
}

func TestStartCommandBackendEmptyCommand(t *testing.T) {
	client := New(Config{Enabled: true, Backend: BackendCommand})
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("Start: expected error for empty command")
	}
}

func TestTypeWithoutStart(t *testing.T) {
	client := New(Config{Enabled: true})
	if err := client.Type("текст"); err == nil {
		t.Fatal("Type: expected error without Start")
	}
}

func TestTypeEmptyText(t *testing.T) {
	client := New(Config{Enabled: true})
	if err := client.Type("   "); err != nil {
		t.Fatalf("Type with empty text: %v", err)
	}
}

func TestTypeProtocol(t *testing.T) {
	dir := t.TempDir()
	received := filepath.Join(dir, "received")
	script := filepath.Join(dir, "helper.sh")
	body := "while IFS= read -r line; do\n" +
		"\tprintf '%s\\n' \"$line\" >> " + strconv.Quote(received) + "\n" +
		"done\n" +
		"exit 0\n"
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write helper: %v", err)
	}

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain", input: "привет мир", want: "привет мир"},
		{name: "trim", input: "  одна   фраза  \n", want: "одна   фраза"},
		{name: "latin", input: "hello", want: "hello"},
	}

	client := New(Config{Enabled: true, Backend: BackendCommand, Command: script})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := client.Type(tt.input); err != nil {
				t.Fatalf("Type: %v", err)
			}
		})
	}

	if client.Failed() {
		t.Fatal("Failed after successful typing")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	data, err := os.ReadFile(received)
	if err != nil {
		t.Fatalf("read received: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != len(tests) {
		t.Fatalf("received %d lines, want %d: %q", len(lines), len(tests), string(data))
	}
	for i, tt := range tests {
		want := linePrefix + base64.StdEncoding.EncodeToString([]byte(tt.want))
		if lines[i] != want {
			t.Fatalf("line %d = %q, want %q", i+1, lines[i], want)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(lines[i], linePrefix))
		if err != nil {
			t.Fatalf("line %d: decode payload: %v", i+1, err)
		}
		if string(decoded) != tt.want {
			t.Fatalf("line %d decoded = %q, want %q", i+1, string(decoded), tt.want)
		}
	}
}

func TestTypeHelperExitsEarly(t *testing.T) {
	script := writeHelper(t, "helper.sh", "exit 1\n")

	client := New(Config{Enabled: true, Backend: BackendCommand, Command: script})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// The helper exits on its own, so the next segment must fail without
	// hanging and the session must be reported as broken.
	errCh := make(chan error, 1)
	go func() {
		errCh <- client.Type("текст")
	}()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("Type: expected error after helper exited early")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Type: blocked after helper exited early")
	}

	if !client.Failed() {
		t.Fatal("Failed = false after helper exited early")
	}
	_ = client.Close()
}
