package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"sluhach/internal/config"
	"sluhach/internal/service"

	"github.com/spf13/cobra"
)

func testCommand(t *testing.T, out io.Writer) *cobra.Command {
	t.Helper()
	cfg := &config.Config{
		ModelDir: t.TempDir(),
		Service: config.Service{
			RuntimeDir: t.TempDir(),
		},
	}
	return rootCmd(cfg, out)
}

func TestRootCmdHelp(t *testing.T) {
	var out bytes.Buffer
	cmd := testCommand(t, &out)
	cmd.SetArgs([]string{"--help"})
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"sluhach", "recognize", "clear", "models", "service"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help missing %q:\n%s", want, out.String())
		}
	}
}

func TestRootCmdUnknownFlag(t *testing.T) {
	var out bytes.Buffer
	cmd := testCommand(t, &out)
	cmd.SetArgs([]string{"--unknown"})
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestRootCmdExtraArgument(t *testing.T) {
	var out bytes.Buffer
	cmd := testCommand(t, &out)
	cmd.SetArgs([]string{"recognize", "extra"})
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for extra argument")
	}
}

func TestIsDaemon(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "daemon", args: []string{"sluhach", service.DaemonArg, "{}"}, want: true},
		{name: "too few", args: []string{"sluhach", service.DaemonArg}},
		{name: "wrong arg", args: []string{"sluhach", "--help", "{}"}},
		{name: "too many", args: []string{"sluhach", service.DaemonArg, "{}", "extra"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDaemon(tt.args); got != tt.want {
				t.Fatalf("isDaemon(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}
