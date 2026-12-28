package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"sluhach/internal/config"

	"github.com/spf13/cobra"
)

func testCommand(t *testing.T, out io.Writer) *cobra.Command {
	t.Helper()
	cfg := &config.Config{
		ModelDir: t.TempDir(),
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
	for _, want := range []string{"sluhach", "recognize", "clear", "models"} {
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
