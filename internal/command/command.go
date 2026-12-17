// Package command implements the sluhach command-line interface.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"sluhach/internal/service"
	"sluhach/pkg/clip"
	"sluhach/pkg/models"
	"sluhach/pkg/notify"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
)

const (
	defaultModel = "vosk-model-small-ru-0.22"

	recordStarted  = "▶️ recording started"
	recordFinished = "⏹️ recording finished"
	copiedToClip   = "📋 text copied to clipboard"
	listen         = "🎤 listening"

	defaultIdleTimeout = 30 * time.Minute
)

// Recognizer records audio and recognizes speech with the selected model.
type Recognizer interface {
	// Start loads model and recognizes speech, stopping after wait seconds of
	// silence or when ctx is canceled.
	Start(ctx context.Context, model string, wait int) (string, error)
}

// ModelManager manages local and remote speech recognition models.
type ModelManager interface {
	// Load downloads and unpacks model, writing download progress to progress
	// when it is non-nil.
	Load(ctx context.Context, model string, progress io.Writer) error
	// Avail lists models available for download.
	Avail(ctx context.Context) ([]models.Model, error)
	// Remove deletes the locally installed model.
	Remove(ctx context.Context, model string) error
	// List returns locally installed models.
	List(ctx context.Context) ([]models.Model, error)
}

// Service controls the background warm-model daemon.
type Service interface {
	// Info returns the current daemon status.
	Info(ctx context.Context) (service.Reply, error)
	// Recognize asks the daemon to recognize speech using model (or its
	// configured default when model is empty).
	Recognize(ctx context.Context, model string, wait int) (string, error)
	// Start starts the daemon and reports whether it was already running.
	Start(ctx context.Context, opts service.Options) (service.Reply, bool, error)
	// Stop stops the daemon.
	Stop(ctx context.Context) error
	// Restart stops and starts the daemon, applying changed options.
	Restart(ctx context.Context, opts service.Options, changed service.Changed) (service.Reply, error)
}

// Deps holds the dependencies of the CLI command tree. Nil callbacks for
// notifications and clipboard access fall back to the system implementations.
type Deps struct {
	// Recognizer performs in-process recognition.
	Recognizer Recognizer
	// Models manages local and remote models.
	Models ModelManager
	// Service controls the background daemon; nil disables service usage.
	Service Service
	// ModelDir is the local models directory passed to the service.
	ModelDir string
	// Notify shows desktop notifications.
	Notify func(title, body string) error
	// Copy writes recognized text to the clipboard.
	Copy func(text string) error
}

type command struct {
	deps Deps
}

type recoConfig struct {
	Model        string
	Wait         int
	NoPaste      bool
	ModelChanged bool
}

// New builds the root sluhach command tree.
func New(deps Deps) *cobra.Command {
	if deps.Notify == nil {
		deps.Notify = func(title, body string) error { return notify.Notify(title, body) }
	}
	if deps.Copy == nil {
		deps.Copy = clip.Clip
	}
	cmd := &command{deps: deps}
	return cmd.rootCmd()
}

func (cmd *command) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "sluhach",
		Short: "Simple speech-to-text tool",
		Long: `sluhach is a simple speech-to-text CLI tool based on Vosk.

It can:
  - record audio from the default microphone
  - recognize speech using locally installed Vosk models
  - copy recognized text to the clipboard
  - show desktop notifications about recording status

Main commands:
  sluhach reco
      Record from microphone and recognize speech.

  sluhach model ...
      Manage speech recognition models (list, load, remove, avail).

  sluhach service ...
      Manage the background warm-model service.`,
		Example: `  sluhach reco
  sluhach reco -m vosk-model-small-ru-0.22
  sluhach model list
  sluhach model avail`,
		Args:              cobra.NoArgs,
		RunE:              func(c *cobra.Command, _ []string) error { return c.Help() },
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.AddCommand(cmd.recoCmd())
	root.AddCommand(cmd.modelCmd())
	root.AddCommand(cmd.serviceCmd())
	return root
}

func (cmd *command) recoCmd() *cobra.Command {
	var (
		model   string
		wait    int
		noPaste bool
	)
	reco := &cobra.Command{
		Use:     "reco (alias:r)",
		Aliases: []string{"r"},
		Short:   "Recognize speech",
		Long: `Records speech from the microphone and recognizes it using the selected model.

By default:
  - uses the "vosk-model-small-ru-0.22" model
  - stops recording after several seconds of silence (see the --wait flag)
  - prints the recognized text to the terminal and copies it to the clipboard

Examples:
  sluhach reco
      Record from microphone, recognize and copy the text.

  sluhach reco -m vosk-model-en-us-0.22
      Use the English model.

  sluhach reco -w 8
      Wait up to 8 seconds of silence before stopping recording.

  sluhach reco --no-paste
      Do not copy the result to the clipboard, only print it to the terminal.`,
		Example: `  sluhach reco
  sluhach reco -m vosk-model-small-ru-0.22
  sluhach reco -m vosk-model-en-us-0.22 -w 8
  sluhach reco --no-paste`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return cmd.runReco(c.Context(), recoConfig{
				Model:        model,
				Wait:         wait,
				NoPaste:      noPaste,
				ModelChanged: c.Flags().Changed("model"),
			}, c.OutOrStdout())
		},
	}
	reco.Flags().StringVarP(&model, "model", "m", defaultModel, "Model name")
	reco.Flags().IntVarP(&wait, "wait", "w", 5, "Seconds of silence before stop")
	reco.Flags().BoolVarP(&noPaste, "no-paste", "", false, "Do not copy recognized text to clipboard")
	return reco
}

func (cmd *command) runReco(ctx context.Context, cfg recoConfig, output io.Writer) error {
	if cfg.Model == "" {
		return errors.New("model must not be empty")
	}
	if cfg.Wait < 0 {
		return fmt.Errorf("wait must not be negative: %d", cfg.Wait)
	}

	useService := false
	if cmd.deps.Service != nil {
		if _, err := cmd.deps.Service.Info(ctx); err == nil {
			useService = true
		} else if !errors.Is(err, service.ErrNotRunning) {
			return fmt.Errorf("contact service: %w", err)
		}
	}

	if _, err := fmt.Fprintln(output, listen, fmt.Sprintf("(waiting for %d seconds of silence to stop)", cfg.Wait)); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if err := cmd.deps.Notify(recordStarted, listen); err != nil {
		return fmt.Errorf("notify recording start: %w", err)
	}

	var (
		out string
		err error
	)
	if useService {
		requested := ""
		if cfg.ModelChanged {
			requested = cfg.Model
		}
		out, err = cmd.deps.Service.Recognize(ctx, requested, cfg.Wait)
		if errors.Is(err, service.ErrNotRunning) {
			useService = false
		} else if err != nil {
			return fmt.Errorf("recognize via service: %w", err)
		}
	}
	if !useService {
		out, err = cmd.deps.Recognizer.Start(ctx, cfg.Model, cfg.Wait)
		if err != nil {
			return fmt.Errorf("recognize: %w", err)
		}
	}

	if out == "" {
		return nil
	}
	if _, err := fmt.Fprintln(output, out); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if !cfg.NoPaste {
		if err := cmd.deps.Copy(out); err != nil {
			return fmt.Errorf("copy to clipboard: %w", err)
		}
		if _, err := fmt.Fprintln(output, copiedToClip); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if err := cmd.deps.Notify(recordFinished, out); err != nil {
		return fmt.Errorf("notify recording finish: %w", err)
	}
	return nil
}

func (cmd *command) modelCmd() *cobra.Command {
	model := &cobra.Command{
		Use:     "model (alias:m)",
		Aliases: []string{"m"},
		Short:   "Manage models",
		Long: `Manage Vosk speech recognition models.

  sluhach model list
      Show models that are already downloaded and available locally.

  sluhach model load [name]
      Download and unpack a model with the given name into the models directory.

  sluhach model remove [name]
      Remove a previously downloaded model from the models directory.

  sluhach model avail
      Show models that are available for download from the remote repository.`,
		Example: `  sluhach model list
  sluhach model load vosk-model-small-ru-0.22
  sluhach model remove vosk-model-small-ru-0.22
  sluhach model avail`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}

	model.AddCommand([]*cobra.Command{
		{
			Use:   "list",
			Short: "List installed models",
			Long: `List models that are already downloaded and available locally.

This command inspects the models directory and prints all models that can be
used for recognition without additional downloads.`,
			Example: "  sluhach model list",
			Args:    cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runList(c.Context(), c.OutOrStdout())
			},
		},
		{
			Use:   "load [name]",
			Short: "Download a model",
			Long: `Download and unpack a Vosk model by name.

The model archive is fetched from the configured base URL and extracted into
the local models directory. If the model is already present, the command
returns an error.`,
			Args: cobra.ExactArgs(1),
			Example: `  sluhach model load vosk-model-small-ru-0.22
  sluhach model load vosk-model-en-us-0.22`,
			RunE: func(c *cobra.Command, args []string) error {
				return cmd.runLoad(c.Context(), args[0], c.OutOrStdout())
			},
		},
		{
			Use:   "remove [name]",
			Short: "Remove a model",
			Long: `Remove a previously downloaded model from the local models directory.

This does not affect any remote resources, only local files are deleted.`,
			Args:    cobra.ExactArgs(1),
			Example: "  sluhach model remove vosk-model-small-ru-0.22",
			RunE: func(c *cobra.Command, args []string) error {
				return cmd.runRemove(c.Context(), args[0])
			},
		},
		{
			Use:   "avail",
			Short: "List models available for download",
			Long: `Show models that are available for download from the remote repository.

The list is fetched from the remote server and includes language, name, size
and a short description for each model.`,
			Example: "  sluhach model avail",
			Args:    cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runAvail(c.Context(), c.OutOrStdout())
			},
		},
	}...)
	return model
}

func (cmd *command) runLoad(ctx context.Context, name string, output io.Writer) error {
	if err := cmd.deps.Models.Load(ctx, name, output); err != nil {
		return fmt.Errorf("load model %q: %w", name, err)
	}
	return nil
}

func (cmd *command) runRemove(ctx context.Context, name string) error {
	if err := cmd.deps.Models.Remove(ctx, name); err != nil {
		return fmt.Errorf("remove model %q: %w", name, err)
	}
	return nil
}

func (cmd *command) runList(ctx context.Context, output io.Writer) error {
	list, err := cmd.deps.Models.List(ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for i, m := range list {
		rows = append(rows, []string{fmt.Sprint(i + 1), m.Name, m.Path})
	}
	return writeTable(output, []string{"#", "Name", "Path"}, rows)
}

func (cmd *command) runAvail(ctx context.Context, output io.Writer) error {
	list, err := cmd.deps.Models.Avail(ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for i, m := range list {
		rows = append(rows, []string{fmt.Sprint(i + 1), m.Lang, m.Name, m.Size, m.Desc})
	}
	return writeTable(output, []string{"#", "Lang", "Name", "Size", "Desc"}, rows)
}

func writeTable(output io.Writer, header []string, rows [][]string) error {
	var sb strings.Builder
	w := tabwriter.NewWriter(&sb, 1, 1, 1, ' ', 0)
	if _, err := fmt.Fprintln(w, strings.Join(header, "\t")); err != nil {
		return fmt.Errorf("format table: %w", err)
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(w, strings.Join(row, "\t")); err != nil {
			return fmt.Errorf("format table: %w", err)
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("format table: %w", err)
	}
	if _, err := fmt.Fprintln(output, lipgloss.NewStyle().Padding(0, 1).Render(sb.String())); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
