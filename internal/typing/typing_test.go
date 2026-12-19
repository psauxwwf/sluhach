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

// fakeGjs installs a fake gjs executable on PATH that behaves like the portal
// helper reading the "t <base64>" line protocol from stdin.
func fakeGjs(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, gjsCommand)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write fake gjs: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRestoreTokenPathAndClear(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	path, err := RestoreTokenPath()
	if err != nil {
		t.Fatalf("RestoreTokenPath: %v", err)
	}
	want := filepath.Join(cacheDir, portalCacheDir, portalTokenFile)
	if path != want {
		t.Fatalf("RestoreTokenPath = %q, want %q", path, want)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ClearRestoreToken(); err != nil {
		t.Fatalf("ClearRestoreToken: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("token still exists: %v", err)
	}
	if err := ClearRestoreToken(); err != nil {
		t.Fatalf("ClearRestoreToken without token: %v", err)
	}
}

func TestStartDisabled(t *testing.T) {
	client := New(Config{})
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

func TestStartWithoutGjs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	client := New(Config{Enabled: true})
	if err := client.Start(context.Background()); err == nil {
		t.Fatal("Start: expected error without gjs")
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
	fakeGjs(t, "while IFS= read -r line; do\n"+
		"\tprintf '%s\\n' \"$line\" >> "+strconv.Quote(received)+"\n"+
		"done\n")

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "plain", input: "привет мир", want: "привет мир"},
		{name: "trim", input: "  одна   фраза  \n", want: "одна   фраза"},
		{name: "latin", input: "hello", want: "hello"},
	}

	client := New(Config{Enabled: true})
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

func TestStartPassesPreserveClipboardArg(t *testing.T) {
	dir := t.TempDir()
	received := filepath.Join(dir, "args")
	body := "printf '%s\\n' \"$@\" > " + strconv.Quote(received) + "\n" +
		"while IFS= read -r line; do :; done\n"

	tests := []struct {
		name      string
		preserve  bool
		wantInArg bool
	}{
		{name: "preserve", preserve: true, wantInArg: true},
		{name: "leave recognized text", preserve: false, wantInArg: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeGjs(t, body)
			client := New(Config{Enabled: true, PreserveClipboard: tt.preserve})
			if err := client.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if err := client.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			data, err := os.ReadFile(received)
			if err != nil {
				t.Fatalf("read args: %v", err)
			}
			args := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			got := false
			for _, arg := range args {
				if arg == preserveClipboardArg {
					got = true
				}
			}
			if got != tt.wantInArg {
				t.Fatalf("args = %q, preserve arg present = %v, want %v", args, got, tt.wantInArg)
			}
		})
	}
}

func TestTypeHelperExitsEarly(t *testing.T) {
	fakeGjs(t, "exit 1\n")

	client := New(Config{Enabled: true})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// The helper exits on its own, so the next segment must fail without
	// hanging.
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
	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
