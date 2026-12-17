package command

import (
	"context"
	"fmt"
	"io"
	"time"

	"sluhach/internal/service"

	"github.com/spf13/cobra"
)

type serviceConfig struct {
	Options            service.Options
	ModelChanged       bool
	IdleTimeoutChanged bool
	BackendChanged     bool
	InputChanged       bool
	LanguageChanged    bool
}

func (cmd *command) serviceCmd() *cobra.Command {
	var (
		model       string
		idleTimeout time.Duration
		input       string
		language    string
	)

	root := &cobra.Command{
		Use:   "service",
		Short: "Manage the background service",
		Long: `Manage the background service that keeps a model warm in memory.

The service preloads the selected GGUF model using the configured transcribe.cpp
backend and unloads it after the configured idle timeout. Recognitions run
through the service while it is running and fall back to in-process recognition
otherwise. Defaults come from ~/.config/sluhach/sluhach.yaml; flags override
them for the service. The --input flag sets the default microphone input device
for recognition requests, and --language sets the default recognition language.`,
		Example: `  sluhach service start
  sluhach service --model gigaam-v3-e2e-rnnt start
  sluhach service --idle-timeout 30m restart
  sluhach service --input "Nothing Ear (3)" start
  sluhach service --language auto start
  sluhach service --cpu-only start
  sluhach service stop`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	root.PersistentFlags().StringVarP(&model, "model", "m", cmd.deps.Model, "model name from the catalog or path to a .gguf file/directory to preload")
	root.PersistentFlags().DurationVar(&idleTimeout, "idle-timeout", cmd.deps.IdleTimeout, "unload the model after this idle period")
	root.PersistentFlags().StringVarP(&input, "input", "i", cmd.deps.Input, "default microphone input device index, name or source alias (empty uses the default device)")
	root.PersistentFlags().StringVarP(&language, "language", "l", cmd.deps.Language, "default speech language code (\"auto\" autodetects)")

	options := func() service.Options {
		return service.Options{
			ModelDir:    cmd.deps.ModelDir,
			Model:       model,
			IdleTimeout: idleTimeout,
			Backend:     cmd.backend(),
			Input:       cmd.resolveInput(input),
			Language:    normalizeLanguage(language),
		}
	}

	root.AddCommand(
		&cobra.Command{
			Use:   "start",
			Short: "Start the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runServiceStart(c.Context(), serviceConfig{Options: options()}, c.OutOrStdout())
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "Stop the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runServiceStop(c.Context(), c.OutOrStdout())
			},
		},
		&cobra.Command{
			Use:   "restart",
			Short: "Restart the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runServiceRestart(c.Context(), serviceConfig{
					Options:            options(),
					ModelChanged:       c.Flags().Changed("model"),
					IdleTimeoutChanged: c.Flags().Changed("idle-timeout"),
					BackendChanged:     c.Flags().Changed("cpu-only"),
					InputChanged:       c.Flags().Changed("input"),
					LanguageChanged:    c.Flags().Changed("language"),
				}, c.OutOrStdout())
			},
		},
	)
	return root
}

func (cmd *command) runServiceStart(ctx context.Context, cfg serviceConfig, output io.Writer) error {
	reply, alreadyRunning, err := cmd.deps.Service.Start(ctx, cfg.Options)
	if err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	if alreadyRunning {
		_, err = fmt.Fprintf(output, "Service already running (pid %d, model %s)\n", reply.PID, reply.Options.Model)
	} else {
		_, err = fmt.Fprintf(output, "Service started (pid %d, model %s)\n", reply.PID, reply.Options.Model)
	}
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func (cmd *command) runServiceStop(ctx context.Context, output io.Writer) error {
	if err := cmd.deps.Service.Stop(ctx); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	if _, err := fmt.Fprintln(output, "Service stopped"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func (cmd *command) runServiceRestart(ctx context.Context, cfg serviceConfig, output io.Writer) error {
	reply, err := cmd.deps.Service.Restart(ctx, cfg.Options, service.OptionChanges{
		Model:       cfg.ModelChanged,
		IdleTimeout: cfg.IdleTimeoutChanged,
		Backend:     cfg.BackendChanged,
		Input:       cfg.InputChanged,
		Language:    cfg.LanguageChanged,
	})
	if err != nil {
		return fmt.Errorf("restart service: %w", err)
	}
	if _, err := fmt.Fprintf(output, "Service restarted (pid %d, model %s)\n", reply.PID, reply.Options.Model); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
