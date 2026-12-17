// Command sluhach records speech from the microphone and recognizes it with
// local transcribe.cpp GGUF models.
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
	"sluhach/internal/service"
	"sluhach/internal/sluhach"
)

var (
	version = "dev"
	commit  = "none"
)

const serviceRoot = "/tmp"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if isDaemon(os.Args) {
		if err := sluhach.RunDaemon(ctx, os.Args[2], os.NewFile(3, "ready")); err != nil {
			fmt.Fprintln(os.Stderr, "daemon:", err)
			os.Exit(1)
		}
		return
	}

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
	return sluhach.NewCommand(cfg, serviceRoot, output)
}

func isDaemon(args []string) bool {
	return len(args) == 3 && args[1] == service.DaemonArg
}
