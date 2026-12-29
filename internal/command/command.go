// Package command implements the tinyasr command-line interface.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"tinyasr/internal/config"
	"tinyasr/internal/recordctl"
	"tinyasr/internal/typing"
	"tinyasr/pkg/clipboard"
	"tinyasr/pkg/models"
	"tinyasr/pkg/stt"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
)

const (
	recordStopped = "stopping recording"
	copiedToClip  = "text copied to clipboard"
	pasteNotice   = "paste is not available"
	listen        = "listening"
)

// Recognizer records audio and recognizes speech with the selected model.
type Recognizer interface {
	// Start loads model and recognizes speech from input, stopping after wait
	// seconds of silence or when ctx is canceled with stt.ErrStopRequested. An
	// empty input selects the default input device. Language is a speech
	// language hint; empty or "auto" selects automatic language handling.
	// ready is called once audio capture has started.
	Start(ctx context.Context, model string, wait int, input string, language string, ready func() error) (string, error)
	// StartStream is like Start but prints recognized segments through sink as
	// they become available while recording.
	StartStream(ctx context.Context, model string, wait int, input string, language string, sink stt.SegmentSink, ready func() error) (string, error)
}

// Typist pastes recognized text into the window that currently has keyboard
// focus.
type Typist interface {
	// Start establishes the paste session.
	Start(ctx context.Context) error
	// Type sends recognized text to be pasted.
	Type(text string) error
	// Close finishes the session and releases the helper.
	Close() error
}

// ModelManager manages local and remote speech recognition models.
type ModelManager interface {
	// Load downloads and installs model, writing download progress to progress
	// when it is non-nil.
	Load(ctx context.Context, model string, progress io.Writer) error
	// Available lists models available for download.
	Available(ctx context.Context) ([]models.Model, error)
	// Remove deletes the locally installed model.
	Remove(ctx context.Context, model string) error
	// Clear removes all locally installed models.
	Clear(ctx context.Context) error
	// List returns locally installed models.
	List(ctx context.Context) ([]models.Model, error)
}

// Deps holds the dependencies of the CLI command tree. A nil clipboard
// callback falls back to the system implementation.
type Deps struct {
	// Recognizer performs in-process recognition.
	Recognizer Recognizer
	// Models manages local and remote models.
	Models ModelManager
	// ControlRoot is the directory for the recording control socket. An empty
	// value uses the system temporary directory.
	ControlRoot string
	// Model is the default model name or path.
	Model string
	// Input is the default microphone input device index, name or source
	// alias. Empty selects the system default input device.
	Input string
	// Sources maps short source names to PortAudio device indices or names.
	Sources map[string]string
	// Language is the default speech recognition language hint. Empty
	// defaults to config.DefaultLanguage; "auto" autodetects the language.
	Language string
	// Wait is the default number of seconds of silence before recording
	// stops.
	Wait int
	// StreamEnabled prints recognized segments to the terminal as they become
	// available while recording.
	StreamEnabled bool
	// Typing configures pasting recognized text into the focused window.
	Typing typing.Config
	// ClipEnabled copies recognized text to the system clipboard. When false,
	// the clipboard is left untouched unless --no-paste=false is passed.
	ClipEnabled bool
	// Typist optionally replaces the default paste client. Nil uses the
	// client built from Typing.
	Typist Typist
	// PrepareInput optionally prepares the selected input before recording
	// (for example, switching a Bluetooth card to a profile with a
	// microphone) and returns a cleanup that restores the previous state.
	PrepareInput func(ctx context.Context, input string) (func() error, error)
	// ListInputs lists available microphone input devices. Nil uses the
	// PortAudio enumeration.
	ListInputs func() ([]stt.InputDevice, error)
	// Copy writes recognized text to the clipboard.
	Copy func(text string) error
	// ClearToken removes the cached xdg-desktop-portal restore token. Nil uses
	// the system cache path.
	ClearToken func() error
}

type command struct {
	deps Deps
}

type recognizeConfig struct {
	Model    string
	Wait     int
	NoPaste  bool
	Type     bool
	Stream   bool
	Input    string
	Language string
}

// New builds the root tinyasr command tree.
func New(deps Deps) *cobra.Command {
	if deps.Copy == nil {
		deps.Copy = clipboard.Copy
	}
	if deps.ClearToken == nil {
		deps.ClearToken = typing.ClearRestoreToken
	}
	if deps.Model == "" {
		deps.Model = models.DefaultModel
	}
	if deps.Language == "" {
		deps.Language = config.DefaultLanguage
	} else {
		deps.Language = normalizeLanguage(deps.Language)
	}
	if deps.Wait == 0 {
		deps.Wait = config.DefaultWait
	}
	if deps.Sources == nil {
		deps.Sources = map[string]string{}
	}
	if deps.ListInputs == nil {
		deps.ListInputs = stt.Inputs
	}
	cmd := &command{deps: deps}
	return cmd.rootCmd()
}

func (cmd *command) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:               "tinyasr",
		Short:             "Simple speech-to-text tool",
		Args:              cobra.NoArgs,
		RunE:              func(c *cobra.Command, _ []string) error { return c.Help() },
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetHelpCommand(&cobra.Command{Hidden: true})
	root.AddCommand(cmd.recognizeCmd())
	root.AddCommand(cmd.clearCmd())
	root.AddCommand(cmd.modelsCmd())
	return root
}

func (cmd *command) recognizeCmd() *cobra.Command {
	var (
		model      string
		wait       int
		noPaste    bool
		typeOn     bool
		streamOn   bool
		input      string
		listInputs bool
		language   string
	)
	recognize := &cobra.Command{
		Use:   "reco",
		Short: "Recognize speech",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if listInputs {
				return cmd.runListInputs(c.OutOrStdout())
			}
			return cmd.runRecognize(c.Context(), recognizeConfig{
				Model:    model,
				Wait:     wait,
				NoPaste:  noPaste,
				Type:     typeOn,
				Stream:   streamOn,
				Input:    input,
				Language: language,
			}, c.OutOrStdout())
		},
	}
	recognize.Flags().StringVarP(&model, "model", "m", cmd.deps.Model, "model name from the catalog or path to a .tzf file")
	recognize.Flags().IntVarP(&wait, "wait", "w", cmd.deps.Wait, "Seconds of silence before stop")
	recognize.Flags().BoolVarP(&noPaste, "no-paste", "", !cmd.deps.ClipEnabled, "Do not copy recognized text to clipboard")
	recognize.Flags().BoolVarP(&typeOn, "type", "t", cmd.deps.Typing.Enabled, "paste recognized text into the focused window after recognition")
	recognize.Flags().BoolVarP(&streamOn, "stream", "", cmd.deps.StreamEnabled, "print recognized segments as they become available while recording")
	recognize.Flags().StringVarP(&input, "input", "i", cmd.deps.Input, "microphone input device index, name or source alias (empty uses the default device)")
	recognize.Flags().StringVarP(&language, "language", "l", cmd.deps.Language, "speech language code (\"auto\" autodetects)")
	recognize.Flags().BoolVar(&listInputs, "list-inputs", false, "list available input devices and exit")
	return recognize
}

func (cmd *command) runRecognize(ctx context.Context, cfg recognizeConfig, output io.Writer) (err error) {
	if cfg.Model == "" {
		return errors.New("model must not be empty")
	}
	if cfg.Wait < 0 {
		return fmt.Errorf("wait must not be negative: %d", cfg.Wait)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	input := cmd.resolveInput(cfg.Input)
	language := normalizeLanguage(cfg.Language)

	// Recording and transcription outlive cancellation of the command context
	// so Ctrl+C can stop capture gracefully and still return the recognized
	// text. runCtx is canceled with stt.ErrStopRequested when capture must
	// stop early.
	runCtx, cancelRun := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelRun(context.Canceled)
	prepareCtx := context.WithoutCancel(ctx)

	session, stopped, beginErr := recordctl.Begin(runCtx, cmd.deps.ControlRoot)
	if beginErr != nil {
		return fmt.Errorf("coordinate recording: %w", beginErr)
	}
	if stopped {
		return cmd.writeRecordingStopped(output)
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close recording control: %w", closeErr))
		}
	}()
	recordCtx := session.Context()

	stopWatch := context.AfterFunc(ctx, func() {
		cancelRun(stt.ErrStopRequested)
	})
	ready := func() error {
		if _, err := fmt.Fprintln(output, listen, fmt.Sprintf("(waiting for %d seconds of silence to stop)", cfg.Wait)); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
		return nil
	}
	streamed := false
	recognize := func() (string, error) {
		return cmd.deps.Recognizer.Start(recordCtx, cfg.Model, cfg.Wait, input, language, ready)
	}
	if cfg.Stream {
		recognize = func() (string, error) {
			return cmd.deps.Recognizer.StartStream(recordCtx, cfg.Model, cfg.Wait, input, language, func(text string) error {
				text = strings.TrimSpace(text)
				if text == "" {
					return nil
				}
				if _, err := fmt.Fprintln(output, text); err != nil {
					return fmt.Errorf("write output: %w", err)
				}
				streamed = true
				return nil
			}, ready)
		}
	}
	out, err := cmd.recognizePrepared(prepareCtx, input, recognize)
	stopWatch()
	if err != nil {
		return fmt.Errorf("reco: %w", err)
	}
	if out == "" {
		return nil
	}
	if !streamed {
		if _, err := fmt.Fprintln(output, out); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if !cfg.NoPaste {
		if err := cmd.deps.Copy(out); err != nil {
			return fmt.Errorf("copy to clipboard: %w", err)
		}
		if _, err := fmt.Fprintln(output, copiedToClip); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if cfg.Type {
		if err := cmd.paste(ctx, out, cfg.NoPaste); err != nil {
			if _, werr := fmt.Fprintf(output, "%s: %v\n", pasteNotice, err); werr != nil {
				return fmt.Errorf("write output: %w", werr)
			}
		}
	}
	return nil
}

// paste pastes text into the currently focused window. When preserveClipboard
// is true, the previous clipboard contents are restored after pasting.
func (cmd *command) paste(ctx context.Context, text string, preserveClipboard bool) error {
	typist := cmd.deps.Typist
	if typist == nil {
		cfg := cmd.deps.Typing
		cfg.Enabled = true
		cfg.PreserveClipboard = preserveClipboard
		typist = typing.New(cfg)
	}
	if err := typist.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	typeErr := typist.Type(text)
	closeErr := typist.Close()
	return errors.Join(typeErr, closeErr)
}

func (cmd *command) recognizePrepared(
	ctx context.Context,
	input string,
	recognize func() (string, error),
) (out string, err error) {
	cleanup := func() error { return nil }
	if cmd.deps.PrepareInput != nil {
		cleanup, err = cmd.deps.PrepareInput(ctx, input)
		if err != nil {
			return "", fmt.Errorf("prepare audio input: %w", err)
		}
		if cleanup == nil {
			cleanup = func() error { return nil }
		}
	}
	defer func() {
		if restoreErr := cleanup(); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore audio input: %w", restoreErr))
		}
	}()
	return recognize()
}

func (cmd *command) runListInputs(output io.Writer) error {
	inputs, err := cmd.deps.ListInputs()
	if err != nil {
		return fmt.Errorf("list inputs: %w", err)
	}
	rows := make([][]string, 0, len(inputs))
	for _, input := range inputs {
		def := ""
		if input.Default {
			def = "*"
		}
		rows = append(rows, []string{fmt.Sprint(input.Index), def, input.HostAPI, input.Name})
	}
	return writeTable(output, []string{"#", "Default", "Host API", "Name"}, rows)
}

func (cmd *command) writeRecordingStopped(output io.Writer) error {
	if _, err := fmt.Fprintln(output, recordStopped); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// resolveInput expands a configured source alias into its PortAudio device
// index or name. Unknown values are returned unchanged.
func (cmd *command) resolveInput(input string) string {
	input = strings.TrimSpace(input)
	if source, ok := cmd.deps.Sources[input]; ok {
		return source
	}
	return input
}

// normalizeLanguage trims and normalizes a language hint. Empty selects "auto".
func normalizeLanguage(language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if language == "" {
		return "auto"
	}
	return language
}

func (cmd *command) clearCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "clear",
		Short: "Remove all downloaded models and the cached portal token",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return cmd.runClear(c.Context())
		},
	}
}

func (cmd *command) runClear(ctx context.Context) error {
	if err := cmd.deps.Models.Clear(ctx); err != nil {
		return fmt.Errorf("clear models: %w", err)
	}
	if err := cmd.deps.ClearToken(); err != nil {
		return fmt.Errorf("clear portal token: %w", err)
	}
	return nil
}

func (cmd *command) modelsCmd() *cobra.Command {
	models := &cobra.Command{
		Use:   "models",
		Short: "Manage models",
		Args:  cobra.NoArgs,
		RunE:  func(c *cobra.Command, _ []string) error { return c.Help() },
	}

	models.AddCommand([]*cobra.Command{
		{
			Use:   "list",
			Short: "List installed models",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runList(c.Context(), c.OutOrStdout())
			},
		},
		{
			Use:   "load [name]",
			Short: "Download a model",
			Args:  cobra.ExactArgs(1),
			RunE: func(c *cobra.Command, args []string) error {
				return cmd.runLoad(c.Context(), args[0], c.OutOrStdout())
			},
		},
		{
			Use:   "remove [name]",
			Short: "Remove a model",
			Args:  cobra.ExactArgs(1),
			RunE: func(c *cobra.Command, args []string) error {
				return cmd.runRemove(c.Context(), args[0])
			},
		},
		{
			Use:   "available",
			Short: "List models available for download",
			Args:  cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.runAvailable(c.Context(), c.OutOrStdout())
			},
		},
	}...)
	return models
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

func (cmd *command) runAvailable(ctx context.Context, output io.Writer) error {
	list, err := cmd.deps.Models.Available(ctx)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for i, m := range list {
		rows = append(rows, []string{fmt.Sprint(i + 1), strings.Join(m.Languages, ", "), m.Name, m.Size})
	}
	return writeTable(output, []string{"#", "Languages", "Name", "Size"}, rows)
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
