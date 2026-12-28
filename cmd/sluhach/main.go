// Command sluhach records speech from the microphone and recognizes it with
// local TinyASR models.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"sluhach/internal/config"
	"sluhach/internal/sluhach"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.New()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	cmd := rootCmd(cfg, os.Stdout)
	err = fang.Execute(ctx, cmd,
		fang.WithVersion(version),
		fang.WithCommit(commit),
	)
	if err != nil {
		os.Exit(1)
	}
}

func rootCmd(cfg *config.Config, output io.Writer) *cobra.Command {
	return sluhach.NewCommand(cfg, output)
}
