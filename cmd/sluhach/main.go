package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"sluhach/internal/service"
	"sluhach/internal/sluhach"
)

var serviceRoot = "/tmp"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) == 3 && os.Args[1] == service.DaemonArg {
		if err := sluhach.RunDaemon(ctx, os.Args[2], os.NewFile(3, "ready")); err != nil {
			os.Exit(1)
		}
		return
	}
	app, err := sluhach.New(serviceRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := app.Start(ctx); err != nil {
		os.Exit(2)
	}
}
