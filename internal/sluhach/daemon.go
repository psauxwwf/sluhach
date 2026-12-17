package sluhach

import (
	"context"
	"os"

	"sluhach/internal/engine"
	"sluhach/internal/service"
)

// RunDaemon runs the background service daemon process.
func RunDaemon(ctx context.Context, data string, ready *os.File) error {
	return service.RunDaemon(ctx, data, ready, func(opts service.Options) (service.Engine, error) {
		return engine.New(opts.ModelDir, opts.Backend), nil
	})
}
