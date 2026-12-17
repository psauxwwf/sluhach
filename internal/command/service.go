package command

import (
	"fmt"
	"time"

	"sluhach/internal/service"

	"github.com/spf13/cobra"
)

const defaultIdleTimeout = 30 * time.Minute

func (cmd *Command) serviceCmd() *cobra.Command {
	var (
		model       string
		idleTimeout time.Duration
	)

	root := &cobra.Command{
		Use:   "service",
		Short: "Manage the background service",
		Long: `Manage the background service that keeps a model warm in memory.

The service preloads the selected model on start and unloads it after the
configured idle timeout. Recognitions run through the service while it is
running and fall back to in-process recognition otherwise.`,
		Example: `  sluhach service start
  sluhach service --model vosk-model-ru-0.42 start
  sluhach service --idle-timeout 30m restart
  sluhach service stop`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return c.Help()
		},
	}
	root.PersistentFlags().StringVarP(&model, "model", "m", defaultModel, "model to preload into memory")
	root.PersistentFlags().DurationVar(&idleTimeout, "idle-timeout", defaultIdleTimeout, "unload the model after this idle period")

	options := func() service.Options {
		return service.Options{
			ModelDir:    cmd.modelDir,
			Model:       model,
			IdleTimeout: idleTimeout,
		}
	}

	root.AddCommand(
		&cobra.Command{
			Use:   "start",
			Short: "Start the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				reply, alreadyRunning, err := cmd.service.Start(c.Context(), options())
				if err != nil {
					return err
				}
				if alreadyRunning {
					_, err = fmt.Fprintf(c.OutOrStdout(), "Service already running (pid %d, model %s)\n", reply.PID, reply.Options.Model)
					return err
				}
				_, err = fmt.Fprintf(c.OutOrStdout(), "Service started (pid %d, model %s)\n", reply.PID, reply.Options.Model)
				return err
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "Stop the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				if err := cmd.service.Stop(c.Context()); err != nil {
					return err
				}
				_, err := fmt.Fprintln(c.OutOrStdout(), "Service stopped")
				return err
			},
		},
		&cobra.Command{
			Use:   "restart",
			Short: "Restart the background service",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				changed := service.Changed{
					Model:       c.Flags().Changed("model"),
					IdleTimeout: c.Flags().Changed("idle-timeout"),
				}
				reply, err := cmd.service.Restart(c.Context(), options(), changed)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(c.OutOrStdout(), "Service restarted (pid %d, model %s)\n", reply.PID, reply.Options.Model)
				return err
			},
		},
	)
	return root
}
