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

	"sluhach/internal/config"
	"sluhach/internal/recordctl"
	"sluhach/internal/service"
	"sluhach/internal/typing"
	"sluhach/pkg/clipboard"
	"sluhach/pkg/models"
	"sluhach/pkg/stt"
	"sluhach/pkg/transcribe"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
)

const (
	recordStopped = "stopping recording"
	copiedToClip  = "text copied to clipboard"
	listen        = "listening"
	typingNotice  = "typing is not available; falling back to batch recognition"

	serviceStopRetryInterval = 25 * time.Millisecond
)

// Recognizer records audio and recognizes speech with the selected model.
type Recognizer interface {
	// Start loads model using backend and recognizes speech from input,
	// stopping after wait seconds of silence or when ctx is canceled. An empty
	// backend uses the default configured on the recognizer; an empty input
	// selects the default input device. Language is a speech language hint;
	// empty or "auto" selects automatic language handling.
	Start(ctx context.Context, model string, wait int, backend transcribe.Backend, input string, language string) (string, error)
	// StartLive is like Start but recognizes speech phrase by phrase and
	// sends each finished phrase to sink as soon as it becomes available.
	StartLive(ctx context.Context, model string, wait int, backend transcribe.Backend, input string, language string, sink stt.SegmentSink) (string, error)
}

// Typist sends recognized text to the window that currently has keyboard
// focus.
type Typist interface {
	// Start establishes the typing session before the first segment.
	Start(ctx context.Context) error
	// Type sends one recognized text segment.
	Type(text string) error
	// Close finishes the session and releases the typing helper.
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

// Service controls the background warm-model daemon.
type Service interface {
	// Info returns the current daemon status.
	Info(ctx context.Context) (service.Reply, error)
	// Recognize asks the daemon to recognize speech using model (or its
	// configured default when model is empty), input device (empty selects
	// the system default) and language hint (empty or "auto" selects
	// automatic language handling).
	Recognize(ctx context.Context, model string, wait int, input string, language string) (string, error)
	// StopRecording asks the daemon to stop the active recording early and
	// reports whether a recognition was active.
	StopRecording(ctx context.Context) (bool, error)
	// Start starts the daemon and reports whether it was already running.
	Start(ctx context.Context, opts service.Options) (service.Reply, bool, error)
	// Stop stops the daemon.
	Stop(ctx context.Context) error
	// Restart stops and starts the daemon with the given options.
	Restart(ctx context.Context, opts service.Options) (service.Reply, error)
}

// Deps holds the dependencies of the CLI command tree. A nil clipboard
// callback falls back to the system implementation.
type Deps struct {
	// Recognizer performs in-process recognition.
	Recognizer Recognizer
	// Models manages local and remote models.
	Models ModelManager
	// Service controls the background daemon; nil disables service usage.
	Service Service
	// ModelDir is the local models directory passed to the service.
	ModelDir string
	// ControlRoot is the directory for the in-process recording control
	// socket. An empty value uses the system temporary directory.
	ControlRoot string
	// Model is the default model name or path.
	Model string
	// Backend is the configured transcribe.cpp compute backend.
	Backend transcribe.Backend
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
	// IdleTimeout is the default service idle timeout. Zero uses
	// config.DefaultIdleTimeout.
	IdleTimeout time.Duration
	// Typing configures live dictation: typing recognized text into the
	// window that has keyboard focus.
	Typing typing.Config
	// ClipEnabled copies recognized text to the system clipboard. When false,
	// the clipboard is left untouched, including during live typing.
	ClipEnabled bool
	// Typist optionally replaces the default typing client. Nil uses the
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
	deps    Deps
	cpuOnly bool
}

type recognizeConfig struct {
	Model           string
	Wait            int
	NoPaste         bool
	Type            bool
	ModelChanged    bool
	Backend         transcribe.Backend
	Input           string
	InputChanged    bool
	Language        string
	LanguageChanged bool
}

// New builds the root sluhach command tree.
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
	if deps.Backend == "" {
		deps.Backend = transcribe.BackendAuto
	}
	if deps.Language == "" {
		deps.Language = config.DefaultLanguage
	} else {
		deps.Language = normalizeLanguage(deps.Language)
	}
	if deps.Wait == 0 {
		deps.Wait = config.DefaultWait
	}
	if deps.IdleTimeout <= 0 {
		deps.IdleTimeout = config.DefaultIdleTimeout
	}
	if deps.Sources == nil {
		deps.Sources = map[string]string{}
	}
	if deps.ListInputs == nil {
		deps.ListInputs = stt.Inputs
	}
	deps.Typing.PreserveClipboard = !deps.ClipEnabled
	cmd := &command{deps: deps}
	return cmd.rootCmd()
}

func (cmd *command) backend() transcribe.Backend {
	if cmd.cpuOnly {
		return transcribe.BackendCPU
	}
	if cmd.deps.Backend == "" {
		return transcribe.BackendAuto
	}
	return cmd.deps.Backend
}

func (cmd *command) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:               "sluhach",
		Short:             "Simple speech-to-text tool",
		Args:              cobra.NoArgs,
		RunE:              func(c *cobra.Command, _ []string) error { return c.Help() },
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetHelpCommand(&cobra.Command{Hidden: true})
	root.PersistentFlags().BoolVar(&cmd.cpuOnly, "cpu-only", false, "force the CPU backend (overrides the configured backend)")
	root.AddCommand(cmd.recognizeCmd())
	root.AddCommand(cmd.clearCmd())
	root.AddCommand(cmd.modelsCmd())
	root.AddCommand(cmd.serviceCmd())
	return root
}

func (cmd *command) recognizeCmd() *cobra.Command {
	var (
		model      string
		wait       int
		noPaste    bool
		typeOn     bool
		input      string
		listInputs bool
		language   string
	)
	recognize := &cobra.Command{
		Use:   "recognize",
		Short: "Recognize speech",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if listInputs {
				return cmd.runListInputs(c.OutOrStdout())
			}
			return cmd.runRecognize(c.Context(), recognizeConfig{
				Model:           model,
				Wait:            wait,
				NoPaste:         noPaste,
				Type:            typeOn,
				ModelChanged:    c.Flags().Changed("model"),
				Backend:         cmd.backend(),
				Input:           input,
				InputChanged:    c.Flags().Changed("input"),
				Language:        language,
				LanguageChanged: c.Flags().Changed("language"),
			}, c.OutOrStdout())
		},
	}
	recognize.Flags().StringVarP(&model, "model", "m", cmd.deps.Model, "model name from the catalog or path to a .gguf file/directory")
	recognize.Flags().IntVarP(&wait, "wait", "w", cmd.deps.Wait, "Seconds of silence before stop")
	recognize.Flags().BoolVarP(&noPaste, "no-paste", "", !cmd.deps.ClipEnabled, "Do not copy recognized text to clipboard")
	recognize.Flags().BoolVarP(&typeOn, "type", "t", cmd.deps.Typing.Enabled, "type recognized text into the focused window (live dictation)")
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

	useService := false
	var serviceOptions service.Options
	// Live dictation does not use the background service: the daemon protocol
	// returns a single finished text and cannot stream recognized segments.
	if cmd.deps.Service != nil && !cfg.Type {
		if reply, err := cmd.deps.Service.Info(ctx); err == nil {
			useService = true
			serviceOptions = reply.Options
		} else if !errors.Is(err, service.ErrNotRunning) {
			return fmt.Errorf("contact service: %w", err)
		}
	}
	input := cfg.Input
	if useService && !cfg.InputChanged && input == "" {
		input = serviceOptions.Input
	}
	input = cmd.resolveInput(input)
	language := normalizeLanguage(cfg.Language)
	if useService && !cfg.LanguageChanged {
		language = normalizeLanguage(serviceOptions.Language)
	}

	// Recording and transcription outlive cancellation of the command context
	// so Ctrl+C can stop capture gracefully and still return the recognized
	// text. runCtx is canceled with stt.ErrStopRequested when local capture must
	// stop; the service request keeps runCtx alive while StopRecording asks the
	// daemon to finish capture.
	runCtx, cancelRun := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancelRun(context.Canceled)
	prepareCtx := context.WithoutCancel(ctx)
	recordCtx := runCtx

	var session *recordctl.Session
	defer func() {
		if session == nil {
			return
		}
		if closeErr := session.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close recording control: %w", closeErr))
		}
	}()
	startLocal := func() (bool, error) {
		s, stopped, beginErr := recordctl.Begin(runCtx, cmd.deps.ControlRoot)
		if beginErr != nil {
			return false, fmt.Errorf("coordinate recording: %w", beginErr)
		}
		if stopped {
			return true, nil
		}
		session = s
		recordCtx = s.Context()
		return false, nil
	}

	if useService {
		stopped, stopErr := cmd.deps.Service.StopRecording(ctx)
		switch {
		case errors.Is(stopErr, service.ErrNotRunning):
			useService = false
		case stopErr != nil:
			return fmt.Errorf("stop recording: %w", stopErr)
		case stopped:
			return cmd.writeRecordingStopped(output)
		}
	}
	if !useService {
		stopped, err := startLocal()
		if err != nil {
			return err
		}
		if stopped {
			return cmd.writeRecordingStopped(output)
		}
	}

	if _, err := fmt.Fprintln(output, listen, fmt.Sprintf("(waiting for %d seconds of silence to stop)", cfg.Wait)); err != nil {
		return fmt.Errorf("write output: %w", err)
	}

	var (
		out       string
		resultErr error
	)
	if useService {
		requested := ""
		if cfg.ModelChanged {
			requested = cfg.Model
		}
		recognizeDone := make(chan struct{})
		waitStop := cmd.watchServiceStop(ctx, recognizeDone)
		out, err = cmd.recognizePrepared(prepareCtx, input, func() (string, error) {
			return cmd.deps.Service.Recognize(runCtx, requested, cfg.Wait, input, language)
		})
		close(recognizeDone)
		waitStop()
		if errors.Is(err, service.ErrNotRunning) {
			useService = false
		} else if err != nil {
			if out == "" {
				return fmt.Errorf("recognize via service: %w", err)
			}
			resultErr = fmt.Errorf("recognize via service: %w", err)
		}
	}
	if !useService {
		if session == nil {
			stopped, beginErr := startLocal()
			if beginErr != nil {
				return beginErr
			}
			if stopped {
				return cmd.writeRecordingStopped(output)
			}
		}
		stopWatch := context.AfterFunc(ctx, func() {
			cancelRun(stt.ErrStopRequested)
		})
		var liveErr error
		if cfg.Type {
			out, liveErr = cmd.runRecognizeLive(recordCtx, cfg, input, language, output)
		} else {
			out, err = cmd.recognizePrepared(prepareCtx, input, func() (string, error) {
				return cmd.deps.Recognizer.Start(recordCtx, cfg.Model, cfg.Wait, cfg.Backend, input, language)
			})
		}
		stopWatch()
		err = errors.Join(err, liveErr)
		if err != nil {
			if out == "" {
				return fmt.Errorf("recognize: %w", err)
			}
			resultErr = fmt.Errorf("recognize: %w", err)
		}
	}

	if out == "" {
		return resultErr
	}
	if _, err := fmt.Fprintln(output, out); err != nil {
		return errors.Join(resultErr, fmt.Errorf("write output: %w", err))
	}
	if !cfg.NoPaste {
		if err := cmd.deps.Copy(out); err != nil {
			return errors.Join(resultErr, fmt.Errorf("copy to clipboard: %w", err))
		}
		if _, err := fmt.Fprintln(output, copiedToClip); err != nil {
			return errors.Join(resultErr, fmt.Errorf("write output: %w", err))
		}
	}
	return resultErr
}

// watchServiceStop asks the daemon to stop the active recording when ctx is
// canceled. It retries while the recognize request is still being prepared so
// a Ctrl+C before the daemon starts capture is not lost. The returned function
// waits for the watcher to finish; close done before calling it.
func (cmd *command) watchServiceStop(ctx context.Context, done <-chan struct{}) func() {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-ctx.Done():
		case <-done:
			return
		}
		stopCtx := context.WithoutCancel(ctx)
		for {
			stopped, err := cmd.deps.Service.StopRecording(stopCtx)
			if stopped || err != nil {
				return
			}
			select {
			case <-done:
				return
			case <-time.After(serviceStopRetryInterval):
			}
		}
	}()
	return func() { <-finished }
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

// runRecognizeLive records and recognizes speech in live mode: every finished
// phrase is printed to the terminal and typed into the window that has
// keyboard focus as soon as it is recognized. When typing is disabled or the
// typing session fails, the command falls back to batch recognition so the
// user still gets the text through the normal output path.
func (cmd *command) runRecognizeLive(ctx context.Context, cfg recognizeConfig, input, language string, output io.Writer) (string, error) {
	typist := cmd.deps.Typist
	if typist == nil {
		typist = typing.New(cmd.deps.Typing)
	}
	if err := typist.Start(ctx); err != nil {
		if _, werr := fmt.Fprintln(output, typingNotice); werr != nil {
			return "", fmt.Errorf("write output: %w", werr)
		}
		return cmd.recognizePrepared(ctx, input, func() (string, error) {
			return cmd.deps.Recognizer.Start(ctx, cfg.Model, cfg.Wait, cfg.Backend, input, language)
		})
	}

	var (
		texts  []string
		failed bool
	)
	sink := func(text string) {
		if text = strings.TrimSpace(text); text == "" {
			return
		}
		if _, err := fmt.Fprintln(output, text); err != nil {
			// A failed write must not abort the dictation session: the
			// remaining segments are still typed into the focused window.
			failed = true
		}
		texts = append(texts, text)
		if failed {
			return
		}
		if err := typist.Type(text); err != nil {
			failed = true
		}
	}

	out, err := cmd.deps.Recognizer.StartLive(ctx, cfg.Model, cfg.Wait, cfg.Backend, input, language, sink)
	if err != nil {
		failed = true
	}
	if closeErr := typist.Close(); closeErr != nil {
		failed = true
		err = errors.Join(err, closeErr)
	}
	if !failed {
		// Successful live typing: every phrase is already printed and in the
		// focused window, so skip the final print. Copy the full text to the
		// clipboard only when clipboard copying is enabled.
		if cfg.NoPaste || strings.TrimSpace(out) == "" {
			return "", nil
		}
		if err := cmd.deps.Copy(out); err != nil {
			return "", fmt.Errorf("copy to clipboard: %w", err)
		}
		if _, err := fmt.Fprintln(output, copiedToClip); err != nil {
			return "", fmt.Errorf("write output: %w", err)
		}
		return "", nil
	}
	if out == "" {
		return "", fmt.Errorf("recognize: %w", err)
	}
	// Typing broke mid-session: the recognized text is delivered through the
	// shared output tail (print + clipboard) below, without re-recording.
	return out, err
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
		rows = append(rows, []string{fmt.Sprint(i + 1), m.Language, m.Name, m.Size, m.Description})
	}
	return writeTable(output, []string{"#", "Language", "Name", "Size", "Description"}, rows)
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
