package command

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"sluhach/internal/service"
	"sluhach/internal/typing"
	"sluhach/pkg/models"
	"sluhach/pkg/stt"
	"sluhach/pkg/transcribe"
)

type fakeRecognizer struct {
	text     string
	stopText string
	err      error
	block    bool
	called   bool
	calledCh chan struct{}
	model    string
	wait     int
	backend  transcribe.Backend
	input    string
	language string
	// liveSegments, when not nil, is replayed through the sink by StartLive.
	liveSegments []string
	// liveErr is returned by StartLive together with the recognized segments.
	liveErr error
}

func (f *fakeRecognizer) Start(ctx context.Context, model string, wait int, backend transcribe.Backend, input string, language string) (string, error) {
	f.called = true
	f.model = model
	f.wait = wait
	f.backend = backend
	f.input = input
	f.language = language
	if f.calledCh != nil {
		select {
		case f.calledCh <- struct{}{}:
		default:
		}
	}
	if f.block {
		<-ctx.Done()
		if errors.Is(context.Cause(ctx), stt.ErrStopRequested) {
			return f.stopText, nil
		}
		return "", ctx.Err()
	}
	return f.text, f.err
}

func (f *fakeRecognizer) StartLive(ctx context.Context, model string, wait int, backend transcribe.Backend, input string, language string, sink stt.SegmentSink) (string, error) {
	f.called = true
	f.model = model
	f.wait = wait
	f.backend = backend
	f.input = input
	f.language = language
	if f.calledCh != nil {
		select {
		case f.calledCh <- struct{}{}:
		default:
		}
	}
	if len(f.liveSegments) == 0 {
		if f.block {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return f.text, f.err
	}
	for _, segment := range f.liveSegments {
		sink(segment)
	}
	return strings.Join(f.liveSegments, " "), f.liveErr
}

type fakeManager struct {
	list         []models.Model
	available    []models.Model
	listErr      error
	availableErr error
	loadErr      error
	removeErr    error
	clearErr     error
	loadName     string
	loadOut      io.Writer
	removed      string
	cleared      bool
}

func (f *fakeManager) Load(_ context.Context, model string, progress io.Writer) error {
	f.loadName = model
	f.loadOut = progress
	if progress != nil {
		_, _ = io.WriteString(progress, "download progress")
	}
	return f.loadErr
}

func (f *fakeManager) Available(context.Context) ([]models.Model, error) {
	return f.available, f.availableErr
}

func (f *fakeManager) Remove(_ context.Context, model string) error {
	f.removed = model
	return f.removeErr
}

func (f *fakeManager) Clear(context.Context) error {
	f.cleared = true
	return f.clearErr
}

func (f *fakeManager) List(context.Context) ([]models.Model, error) {
	return f.list, f.listErr
}

type fakeService struct {
	infoReply         service.Reply
	infoErr           error
	recognizeText     string
	recognizeErr      error
	recognizeBlock    bool
	recognizeStarted  chan struct{}
	stopCh            chan struct{}
	stopRecordingFn   func() (bool, error)
	recognizeModel    string
	recognizeWait     int
	recognizeInput    string
	recognizeLanguage string
	stopRecording     bool
	stopRecordingErr  error
	reply             service.Reply
	alreadyRunning    bool
	startErr          error
	stopErr           error
	restartReply      service.Reply
	restartErr        error
	startOpts         service.Options
	restartOpts       service.Options
	recognizeCalled   bool
	startCalled       bool
	stopCalled        bool
	restartCalled     bool
}

func (f *fakeService) Info(context.Context) (service.Reply, error) {
	return f.infoReply, f.infoErr
}

func (f *fakeService) Recognize(_ context.Context, model string, wait int, input string, language string) (string, error) {
	f.recognizeCalled = true
	f.recognizeModel = model
	f.recognizeWait = wait
	f.recognizeInput = input
	f.recognizeLanguage = language
	if f.recognizeBlock {
		if f.recognizeStarted != nil {
			close(f.recognizeStarted)
		}
		<-f.stopCh
	}
	return f.recognizeText, f.recognizeErr
}

func (f *fakeService) StopRecording(context.Context) (bool, error) {
	if f.stopRecordingFn != nil {
		return f.stopRecordingFn()
	}
	return f.stopRecording, f.stopRecordingErr
}

func (f *fakeService) Start(_ context.Context, opts service.Options) (service.Reply, bool, error) {
	f.startCalled = true
	f.startOpts = opts
	if err := opts.Validate(); err != nil {
		return service.Reply{}, false, err
	}
	return f.reply, f.alreadyRunning, f.startErr
}

func (f *fakeService) Stop(context.Context) error {
	f.stopCalled = true
	return f.stopErr
}

func (f *fakeService) Restart(_ context.Context, opts service.Options) (service.Reply, error) {
	f.restartCalled = true
	f.restartOpts = opts
	if err := opts.Validate(); err != nil {
		return service.Reply{}, err
	}
	return f.restartReply, f.restartErr
}

type testDeps struct {
	deps          Deps
	rec           *fakeRecognizer
	models        *fakeManager
	svc           *fakeService
	copied        []string
	prepared      []string
	restored      int
	prepareError  error
	restoreError  error
	tokenCleared  bool
	tokenClearErr error
}

func newTestDeps(t *testing.T) *testDeps {
	t.Helper()
	td := &testDeps{
		rec:    &fakeRecognizer{text: "local text"},
		models: &fakeManager{},
		svc:    &fakeService{infoErr: service.ErrNotRunning},
	}
	controlRoot, err := os.MkdirTemp("", "slh-ctl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(controlRoot) })
	td.deps = Deps{
		Recognizer:  td.rec,
		Models:      td.models,
		Service:     td.svc,
		ModelDir:    t.TempDir(),
		ControlRoot: controlRoot,
		ClipEnabled: true,
		PrepareInput: func(_ context.Context, input string) (func() error, error) {
			td.prepared = append(td.prepared, input)
			if td.prepareError != nil {
				return nil, td.prepareError
			}
			return func() error {
				td.restored++
				return td.restoreError
			}, nil
		},
		ListInputs: func() ([]stt.InputDevice, error) { return nil, nil },
		Copy: func(text string) error {
			td.copied = append(td.copied, text)
			return nil
		},
		ClearToken: func() error {
			td.tokenCleared = true
			return td.tokenClearErr
		},
	}
	return td
}

func execute(t *testing.T, deps Deps, args ...string) (string, error) {
	t.Helper()
	return executeContext(context.Background(), deps, args...)
}

func executeContext(ctx context.Context, deps Deps, args ...string) (string, error) {
	root := New(deps)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	return out.String(), err
}

func TestHelp(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "root",
			args: []string{"--help"},
			want: []string{"Simple speech-to-text tool", "recognize", "clear", "models", "service", "--cpu-only"},
		},
		{
			name: "clear",
			args: []string{"clear", "--help"},
			want: []string{"Remove all downloaded models and the cached portal token"},
		},
		{
			name: "recognize",
			args: []string{"recognize", "--help"},
			want: []string{"Recognize speech", "--model", "--wait", "--no-paste", "--cpu-only", "--input", "--list-inputs", "--language", models.DefaultModel},
		},
		{
			name: "models",
			args: []string{"models", "--help"},
			want: []string{"Manage models", "list", "load", "remove", "available"},
		},
		{
			name: "models list",
			args: []string{"models", "list", "--help"},
			want: []string{"List installed models"},
		},
		{
			name: "models load",
			args: []string{"models", "load", "--help"},
			want: []string{"load [name]", "Download a model"},
		},
		{
			name: "service",
			args: []string{"service", "--help"},
			want: []string{"Manage the background service", "--model", "--idle-timeout", "--input", "--language", "start", "stop", "restart"},
		},
		{
			name: "service start",
			args: []string{"service", "start", "--help"},
			want: []string{"Start the background service"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := execute(t, newTestDeps(t).deps, tt.args...)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Fatalf("help output missing %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestHelpHasNoVosk(t *testing.T) {
	commands := [][]string{
		{"--help"},
		{"recognize", "--help"},
		{"clear", "--help"},
		{"models", "--help"},
		{"models", "list", "--help"},
		{"models", "load", "--help"},
		{"models", "remove", "--help"},
		{"models", "available", "--help"},
		{"service", "--help"},
		{"service", "start", "--help"},
	}
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, err := execute(t, newTestDeps(t).deps, args...)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if strings.Contains(strings.ToLower(out), "vosk") {
				t.Fatalf("help output mentions Vosk:\n%s", out)
			}
		})
	}
}

func TestUnknownFlag(t *testing.T) {
	tests := [][]string{
		{"--nope"},
		{"recognize", "--nope"},
		{"clear", "--nope"},
		{"models", "load", "--nope"},
		{"service", "--nope"},
	}
	td := newTestDeps(t)
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := execute(t, td.deps, args...); err == nil {
				t.Fatalf("args %v: expected error", args)
			}
		})
	}
}

func TestExtraArgument(t *testing.T) {
	tests := [][]string{
		{"extra"},
		{"recognize", "extra"},
		{"clear", "extra"},
		{"models", "extra"},
		{"models", "list", "extra"},
		{"models", "available", "extra"},
		{"service", "extra"},
		{"service", "start", "extra"},
		{"service", "stop", "extra"},
		{"service", "restart", "extra"},
	}
	td := newTestDeps(t)
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if _, err := execute(t, td.deps, args...); err == nil {
				t.Fatalf("args %v: expected error", args)
			}
		})
	}
}

func TestRecognizeLocalFallback(t *testing.T) {
	td := newTestDeps(t)
	td.rec.text = "hello world"

	out, err := execute(t, td.deps, "recognize", "-m", "custom-model", "-w", "3")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.rec.called || td.rec.model != "custom-model" || td.rec.wait != 3 {
		t.Fatalf("recognizer call: called=%v model=%q wait=%d", td.rec.called, td.rec.model, td.rec.wait)
	}
	if td.rec.backend != transcribe.BackendAuto {
		t.Fatalf("recognizer backend = %q, want auto", td.rec.backend)
	}
	if td.svc.recognizeCalled {
		t.Fatal("service.Recognize called while service is not running")
	}
	if len(td.copied) != 1 || td.copied[0] != "hello world" {
		t.Fatalf("copied = %v", td.copied)
	}
	for _, want := range []string{listen, "hello world", copiedToClip} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestRecognizeDefaultModel(t *testing.T) {
	td := newTestDeps(t)
	if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.rec.called || td.rec.model != models.DefaultModel {
		t.Fatalf("recognizer model = %q, want %q", td.rec.model, models.DefaultModel)
	}
	if td.rec.language != "ru" {
		t.Fatalf("recognizer language = %q, want ru", td.rec.language)
	}
}

func TestRecognizeLanguageSelection(t *testing.T) {
	t.Run("local configured language", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Language = "en"
		if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.language != "en" {
			t.Fatalf("recognizer language = %q, want en", td.rec.language)
		}
	})

	t.Run("flag overrides configured language", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Language = "ru"
		if _, err := execute(t, td.deps, "recognize", "--language", "en", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.language != "en" {
			t.Fatalf("recognizer language = %q, want en", td.rec.language)
		}
	})

	t.Run("empty language selects auto", func(t *testing.T) {
		td := newTestDeps(t)
		if _, err := execute(t, td.deps, "recognize", "--language", "", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.language != "auto" {
			t.Fatalf("recognizer language = %q, want auto", td.rec.language)
		}
	})

	t.Run("service configured language default", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.infoReply = service.Reply{Options: service.Options{Language: "en"}}
		if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeLanguage != "en" {
			t.Fatalf("service language = %q, want en", td.svc.recognizeLanguage)
		}
	})

	t.Run("flag overrides service language", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.infoReply = service.Reply{Options: service.Options{Language: "ru"}}
		if _, err := execute(t, td.deps, "recognize", "--language", "en", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeLanguage != "en" {
			t.Fatalf("service language = %q, want en", td.svc.recognizeLanguage)
		}
	})
}

func TestRecognizeInputSelection(t *testing.T) {
	t.Run("local configured input", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Input = "configured-mic"
		if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.input != "configured-mic" {
			t.Fatalf("recognizer input = %q, want configured-mic", td.rec.input)
		}
		if len(td.prepared) != 1 || td.prepared[0] != "configured-mic" {
			t.Fatalf("prepared = %v, want [configured-mic]", td.prepared)
		}
		if td.restored != 1 {
			t.Fatalf("restored = %d, want 1", td.restored)
		}
	})

	t.Run("flag overrides configured input", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Input = "configured-mic"
		if _, err := execute(t, td.deps, "recognize", "--input", "flag-mic", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.input != "flag-mic" {
			t.Fatalf("recognizer input = %q, want flag-mic", td.rec.input)
		}
	})

	t.Run("service configured input default", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.infoReply = service.Reply{Options: service.Options{Input: "service-mic"}}
		if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeInput != "service-mic" {
			t.Fatalf("service input = %q, want service-mic", td.svc.recognizeInput)
		}
		if len(td.prepared) != 1 || td.prepared[0] != "service-mic" {
			t.Fatalf("prepared = %v, want [service-mic]", td.prepared)
		}
	})

	t.Run("flag overrides service input", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.infoReply = service.Reply{Options: service.Options{Input: "service-mic"}}
		if _, err := execute(t, td.deps, "recognize", "--input", "flag-mic", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeInput != "flag-mic" {
			t.Fatalf("service input = %q, want flag-mic", td.svc.recognizeInput)
		}
	})

	t.Run("explicit empty flag resets service input", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.infoReply = service.Reply{Options: service.Options{Input: "service-mic"}}
		if _, err := execute(t, td.deps, "recognize", "--input", "", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeInput != "" {
			t.Fatalf("service input = %q, want empty", td.svc.recognizeInput)
		}
	})

	t.Run("source alias resolves to configured input", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Sources = map[string]string{"headset": "Nothing Ear (3)"}
		if _, err := execute(t, td.deps, "recognize", "--input", "headset", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.input != "Nothing Ear (3)" {
			t.Fatalf("recognizer input = %q, want Nothing Ear (3)", td.rec.input)
		}
		if len(td.prepared) != 1 || td.prepared[0] != "Nothing Ear (3)" {
			t.Fatalf("prepared = %v, want [Nothing Ear (3)]", td.prepared)
		}
	})

	t.Run("configured input alias resolves", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Sources = map[string]string{"laptop": "Starship Analog"}
		td.deps.Input = "laptop"
		if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.input != "Starship Analog" {
			t.Fatalf("recognizer input = %q, want Starship Analog", td.rec.input)
		}
	})
}

// fakeTypist records the live dictation calls made through Deps.Typist.
type fakeTypist struct {
	startErr error
	typeErr  error
	closeErr error
	started  bool
	typed    []string
	closed   bool
}

func (f *fakeTypist) Start(context.Context) error {
	if f.startErr != nil {
		return f.startErr
	}
	f.started = true
	return nil
}

func (f *fakeTypist) Type(text string) error {
	if f.typeErr != nil {
		return f.typeErr
	}
	f.typed = append(f.typed, text)
	return nil
}

func (f *fakeTypist) Close() error {
	f.closed = true
	return f.closeErr
}

func TestRecognizeTypeLive(t *testing.T) {
	t.Run("config default enables live mode", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Typing = typing.Config{Enabled: true}
		td.deps.Typist = &fakeTypist{}
		td.rec.liveSegments = []string{"раз", "два"}

		out, err := execute(t, td.deps, "recognize")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.rec.called {
			t.Fatal("recognizer not called")
		}
		if strings.Contains(out, typingNotice) {
			t.Fatalf("unexpected typing notice:\n%s", out)
		}
		for _, segment := range td.rec.liveSegments {
			if !strings.Contains(out, segment) {
				t.Fatalf("output missing segment %q:\n%s", segment, out)
			}
		}
		if len(td.copied) != 1 || td.copied[0] != "раз два" {
			t.Fatalf("copied = %v, want [раз два] with clipboard enabled", td.copied)
		}
		if !strings.Contains(out, copiedToClip) {
			t.Fatalf("output missing clipboard confirmation:\n%s", out)
		}
	})

	t.Run("clipboard disabled keeps clipboard untouched during live typing", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.ClipEnabled = false
		td.deps.Typing = typing.Config{Enabled: true}
		typist := &fakeTypist{}
		td.deps.Typist = typist
		td.rec.liveSegments = []string{"раз", "два"}

		out, err := execute(t, td.deps, "recognize")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !typist.started || len(typist.typed) != 2 || !typist.closed {
			t.Fatalf("typist calls: started=%v typed=%v closed=%v", typist.started, typist.typed, typist.closed)
		}
		if len(td.copied) != 0 {
			t.Fatalf("copied = %v, want empty when clip.enabled is false", td.copied)
		}
		if strings.Contains(out, copiedToClip) {
			t.Fatalf("unexpected clipboard confirmation:\n%s", out)
		}
	})

	t.Run("flag enables live mode", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Typing = typing.Config{Enabled: true}
		td.deps.Typist = &fakeTypist{}
		td.rec.liveSegments = []string{"первая фраза", "вторая фраза"}
		td.svc.infoErr = nil
		td.svc.recognizeText = "service text"

		out, err := execute(t, td.deps, "recognize", "--type")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeCalled {
			t.Fatal("service.Recognize called while typing")
		}
		for _, segment := range td.rec.liveSegments {
			if !strings.Contains(out, segment) {
				t.Fatalf("output missing segment %q:\n%s", segment, out)
			}
		}
		if strings.Contains(out, "service text") {
			t.Fatalf("output must not contain batch text:\n%s", out)
		}
		if len(td.copied) != 1 || td.copied[0] != "первая фраза вторая фраза" {
			t.Fatalf("copied = %v, want full text with clipboard enabled", td.copied)
		}
	})

	t.Run("clipboard disabled skips batch copy", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.ClipEnabled = false
		td.deps.Typing = typing.Config{Enabled: false}
		td.rec.text = "batch text"

		out, err := execute(t, td.deps, "recognize")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(out, "batch text") {
			t.Fatalf("output missing batch text:\n%s", out)
		}
		if len(td.copied) != 0 {
			t.Fatalf("copied = %v, want empty when clip.enabled is false", td.copied)
		}
		if strings.Contains(out, copiedToClip) {
			t.Fatalf("unexpected clipboard confirmation:\n%s", out)
		}
	})

	t.Run("explicit false disables live mode", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Typing = typing.Config{Enabled: true}
		td.deps.Typist = &fakeTypist{}
		td.rec.text = "batch text"
		td.svc.infoErr = nil
		td.svc.recognizeText = "service text"

		out, err := execute(t, td.deps, "recognize", "--type=false")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.svc.recognizeCalled {
			t.Fatal("service.Recognize not called with --type=false")
		}
		if !strings.Contains(out, "service text") {
			t.Fatalf("output missing batch text:\n%s", out)
		}
		if strings.Contains(out, typingNotice) {
			t.Fatalf("unexpected typing notice:\n%s", out)
		}
	})

	t.Run("fallback when typing is unavailable", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Typing = typing.Config{Enabled: true}
		td.deps.Typist = &fakeTypist{startErr: errors.New("portal is not available")}
		td.rec.text = "batch text"

		out, err := execute(t, td.deps, "recognize", "--type")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(out, typingNotice) {
			t.Fatalf("output missing typing notice:\n%s", out)
		}
		if !strings.Contains(out, "batch text") {
			t.Fatalf("output missing batch text:\n%s", out)
		}
		if len(td.copied) != 1 || td.copied[0] != "batch text" {
			t.Fatalf("copied = %v, want [batch text]", td.copied)
		}
	})

	t.Run("fallback when typing breaks mid-session", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Typing = typing.Config{Enabled: true}
		td.deps.Typist = &fakeTypist{typeErr: errors.New("keyboard is gone")}
		td.rec.liveSegments = []string{"первая фраза"}

		out, err := execute(t, td.deps, "recognize", "--type")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(out, "первая фраза") {
			t.Fatalf("output missing segment:\n%s", out)
		}
		if len(td.copied) != 1 || td.copied[0] != "первая фраза" {
			t.Fatalf("copied = %v, want [первая фраза]", td.copied)
		}
	})
}

func TestRecognizePrepareInputError(t *testing.T) {
	td := newTestDeps(t)
	td.prepareError = errors.New("switch failed")
	_, err := execute(t, td.deps, "recognize", "--no-paste")
	if err == nil || !strings.Contains(err.Error(), "prepare audio input") {
		t.Fatalf("err = %v, want prepare error", err)
	}
	if td.rec.called {
		t.Fatal("recognizer ran after input preparation failed")
	}
	if td.restored != 0 {
		t.Fatalf("restored = %d, want 0", td.restored)
	}
}

func TestRecognizePrepareInputRestoreError(t *testing.T) {
	td := newTestDeps(t)
	td.restoreError = errors.New("restore failed")
	out, err := execute(t, td.deps, "recognize", "--no-paste")
	if err == nil || !strings.Contains(err.Error(), "restore audio input") {
		t.Fatalf("err = %v, want restore error", err)
	}
	if !strings.Contains(out, "local text") {
		t.Fatalf("output = %q, want recognized text", out)
	}
}

func TestRecognizeListInputs(t *testing.T) {
	td := newTestDeps(t)
	td.deps.ListInputs = func() ([]stt.InputDevice, error) {
		return []stt.InputDevice{
			{Index: 8, Name: "default", HostAPI: "ALSA", Default: true},
			{Index: 11, Name: "Starship/Matisse HD Audio Controller Analog Stereo", HostAPI: "JACK"},
		}, nil
	}
	out, err := execute(t, td.deps, "recognize", "--list-inputs")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"Host API", "ALSA", "JACK", "default", "Starship/Matisse", "*"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if td.rec.called || td.svc.recognizeCalled {
		t.Fatal("recognize ran despite --list-inputs")
	}
	if len(td.prepared) != 0 {
		t.Fatalf("prepared = %v", td.prepared)
	}
}

func TestRecognizeBackendSelection(t *testing.T) {
	tests := []struct {
		name string
		deps transcribe.Backend
		args []string
		want transcribe.Backend
	}{
		{name: "configured backend", deps: transcribe.BackendVulkan, args: []string{"recognize", "--no-paste"}, want: transcribe.BackendVulkan},
		{name: "cpu-only override", deps: transcribe.BackendVulkan, args: []string{"recognize", "--cpu-only", "--no-paste"}, want: transcribe.BackendCPU},
		{name: "global cpu-only override", deps: transcribe.BackendVulkan, args: []string{"--cpu-only", "recognize", "--no-paste"}, want: transcribe.BackendCPU},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newTestDeps(t)
			td.deps.Backend = tt.deps
			if _, err := execute(t, td.deps, tt.args...); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if !td.rec.called || td.rec.backend != tt.want {
				t.Fatalf("recognizer backend = %q (called=%v), want %q", td.rec.backend, td.rec.called, tt.want)
			}
		})
	}
}

func TestRecognizeUsesRunningService(t *testing.T) {
	t.Run("explicit model", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.recognizeText = "via service"

		out, err := execute(t, td.deps, "recognize", "-m", "custom-model", "-w", "4", "--no-paste")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.rec.called {
			t.Fatal("local recognizer called while service is running")
		}
		if !td.svc.recognizeCalled || td.svc.recognizeModel != "custom-model" || td.svc.recognizeWait != 4 {
			t.Fatalf("service.Recognize: called=%v model=%q wait=%d", td.svc.recognizeCalled, td.svc.recognizeModel, td.svc.recognizeWait)
		}
		if len(td.copied) != 0 {
			t.Fatalf("copied with --no-paste: %v", td.copied)
		}
		if !strings.Contains(out, "via service") {
			t.Fatalf("output = %q", out)
		}
	})

	t.Run("default model", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.infoErr = nil
		td.svc.recognizeText = "via service"

		if _, err := execute(t, td.deps, "recognize"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.recognizeModel != "" {
			t.Fatalf("service model = %q, want empty for default", td.svc.recognizeModel)
		}
		if len(td.copied) != 1 {
			t.Fatalf("copied = %v", td.copied)
		}
	})
}

func TestRecognizeSecondInvocationStopsRecording(t *testing.T) {
	td := newTestDeps(t)
	td.rec.block = true
	td.rec.stopText = "stopped early"
	td.rec.calledCh = make(chan struct{}, 1)

	type result struct {
		out string
		err error
	}
	firstCh := make(chan result, 1)
	go func() {
		out, err := execute(t, td.deps, "recognize", "--no-paste")
		firstCh <- result{out, err}
	}()

	select {
	case <-td.rec.calledCh:
	case <-time.After(5 * time.Second):
		t.Fatal("first recognize did not call recognizer")
	}
	if len(td.prepared) != 1 {
		t.Fatalf("prepared after first start = %v, want one entry", td.prepared)
	}
	secondOut, err := execute(t, td.deps, "recognize", "--no-paste")
	if err != nil {
		t.Fatalf("second recognize: %v", err)
	}
	if !strings.Contains(secondOut, recordStopped) {
		t.Fatalf("second output = %q, want stopping message", secondOut)
	}
	if len(td.prepared) != 1 {
		t.Fatalf("prepared after stop request = %v, want one entry", td.prepared)
	}
	first := <-firstCh
	if first.err != nil {
		t.Fatalf("first recognize: %v", first.err)
	}
	if !strings.Contains(first.out, "stopped early") {
		t.Fatalf("first output = %q", first.out)
	}
}

func TestRecognizeStopsServiceRecording(t *testing.T) {
	td := newTestDeps(t)
	td.svc.infoErr = nil
	td.svc.stopRecording = true

	out, err := execute(t, td.deps, "recognize", "--no-paste")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, recordStopped) {
		t.Fatalf("output = %q, want stopping message", out)
	}
	if td.svc.recognizeCalled {
		t.Fatal("service.Recognize called while stopping recording")
	}
	if td.rec.called {
		t.Fatal("local recognizer called while stopping service recording")
	}
}

func TestRecognizeFallsBackWhenServiceStops(t *testing.T) {
	td := newTestDeps(t)
	td.svc.infoErr = nil
	td.svc.recognizeErr = service.ErrNotRunning
	td.rec.text = "fallback"

	out, err := execute(t, td.deps, "recognize", "--no-paste")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.rec.called {
		t.Fatal("local recognizer not called after service stopped")
	}
	if !strings.Contains(out, "fallback") {
		t.Fatalf("output = %q", out)
	}
}

func TestRecognizeCtrlCStopsAndTranscribes(t *testing.T) {
	td := newTestDeps(t)
	td.rec.block = true
	td.rec.stopText = "dictated text"
	td.rec.calledCh = make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out string
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		out, err := executeContext(ctx, td.deps, "recognize")
		resultCh <- result{out, err}
	}()

	select {
	case <-td.rec.calledCh:
	case <-time.After(5 * time.Second):
		t.Fatal("recognize did not start")
	}
	cancel()

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("recognize after Ctrl+C: %v", res.err)
		}
		if !strings.Contains(res.out, "dictated text") {
			t.Fatalf("output = %q, want recognized text", res.out)
		}
		if len(td.copied) != 1 || td.copied[0] != "dictated text" {
			t.Fatalf("copied = %v, want dictated text", td.copied)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recognize did not finish after Ctrl+C")
	}
	if td.restored != 1 {
		t.Fatalf("restored = %d, want 1", td.restored)
	}
}

func TestRecognizeCtrlCStopsServiceAndTranscribes(t *testing.T) {
	td := newTestDeps(t)
	td.svc.infoErr = nil
	td.svc.recognizeText = "dictated via service"
	td.svc.recognizeBlock = true
	started := make(chan struct{})
	stopCh := make(chan struct{})
	td.svc.recognizeStarted = started
	td.svc.stopCh = stopCh
	var stopOnce sync.Once
	var activeStopCalls int
	td.svc.stopRecordingFn = func() (bool, error) {
		select {
		case <-started:
		default:
			return false, nil
		}
		activeStopCalls++
		if activeStopCalls < 2 {
			return false, nil
		}
		stopOnce.Do(func() { close(stopCh) })
		return true, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out string
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		out, err := executeContext(ctx, td.deps, "recognize")
		resultCh <- result{out, err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("service recognize did not start")
	}
	cancel()

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("recognize after Ctrl+C: %v", res.err)
		}
		if !strings.Contains(res.out, "dictated via service") {
			t.Fatalf("output = %q, want recognized text", res.out)
		}
		if len(td.copied) != 1 || td.copied[0] != "dictated via service" {
			t.Fatalf("copied = %v, want dictated via service", td.copied)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("service recognize did not finish after Ctrl+C")
	}
	if td.restored != 1 {
		t.Fatalf("restored = %d, want 1", td.restored)
	}
}

func TestRecognizeContextCanceled(t *testing.T) {
	td := newTestDeps(t)
	td.rec.block = true

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executeContext(ctx, td.deps, "recognize")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(td.copied) != 0 {
		t.Fatalf("copied after cancellation: %v", td.copied)
	}
}

func TestRecognizeFlagValidation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "negative wait", args: []string{"recognize", "-w", "-1"}, wantErr: "wait must not be negative"},
		{name: "empty model", args: []string{"recognize", "-m", ""}, wantErr: "model must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newTestDeps(t)
			_, err := execute(t, td.deps, tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
			}
			if td.rec.called {
				t.Fatal("recognizer called despite validation error")
			}
		})
	}
}

func TestRecognizeErrors(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(td *testDeps)
		wantErr string
	}{
		{
			name: "service info",
			setup: func(td *testDeps) {
				td.svc.infoErr = errors.New("boom")
			},
			wantErr: "contact service",
		},
		{
			name: "stop service recording",
			setup: func(td *testDeps) {
				td.svc.infoErr = nil
				td.svc.stopRecordingErr = errors.New("stop failed")
			},
			wantErr: "stop recording",
		},
		{
			name: "recognize",
			setup: func(td *testDeps) {
				td.rec.err = errors.New("recognition failed")
			},
			wantErr: "recognition failed",
		},
		{
			name: "copy",
			setup: func(td *testDeps) {
				td.deps.Copy = func(string) error { return errors.New("copy failed") }
			},
			wantErr: "copy failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newTestDeps(t)
			tt.setup(td)
			_, err := execute(t, td.deps, "recognize")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestClearCommand(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		td := newTestDeps(t)
		if _, err := execute(t, td.deps, "clear"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.models.cleared {
			t.Fatal("models.Clear not called")
		}
		if !td.tokenCleared {
			t.Fatal("ClearToken not called")
		}
	})

	t.Run("models error", func(t *testing.T) {
		td := newTestDeps(t)
		td.models.clearErr = errors.New("clear failed")
		_, err := execute(t, td.deps, "clear")
		if err == nil || !strings.Contains(err.Error(), "clear models: clear failed") {
			t.Fatalf("err = %v", err)
		}
		if td.tokenCleared {
			t.Fatal("ClearToken called after models.Clear failed")
		}
	})

	t.Run("token error", func(t *testing.T) {
		td := newTestDeps(t)
		td.tokenClearErr = errors.New("token failed")
		_, err := execute(t, td.deps, "clear")
		if err == nil || !strings.Contains(err.Error(), "clear portal token: token failed") {
			t.Fatalf("err = %v", err)
		}
		if !td.models.cleared {
			t.Fatal("models.Clear not called before token error")
		}
	})
}

func TestModelCommands(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		td := newTestDeps(t)
		td.models.list = []models.Model{{Name: "model-a", Path: "/models/model-a"}}
		out, err := execute(t, td.deps, "models", "list")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for _, want := range []string{"#", "Name", "Path", "model-a", "/models/model-a"} {
			if !strings.Contains(out, want) {
				t.Fatalf("output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("available", func(t *testing.T) {
		td := newTestDeps(t)
		td.models.available = []models.Model{{Language: "en", Name: "model-a", Size: "40M", Description: "desc"}}
		out, err := execute(t, td.deps, "models", "available")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		for _, want := range []string{"Language", "Name", "Size", "Description", "en", "model-a", "40M", "desc"} {
			if !strings.Contains(out, want) {
				t.Fatalf("output missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("load", func(t *testing.T) {
		td := newTestDeps(t)
		out, err := execute(t, td.deps, "models", "load", "model-a")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.models.loadName != "model-a" {
			t.Fatalf("loaded %q", td.models.loadName)
		}
		if td.models.loadOut == nil || !strings.Contains(out, "download progress") {
			t.Fatalf("progress not written to command output: %q", out)
		}
	})

	t.Run("remove", func(t *testing.T) {
		td := newTestDeps(t)
		if _, err := execute(t, td.deps, "models", "remove", "model-a"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.models.removed != "model-a" {
			t.Fatalf("removed %q", td.models.removed)
		}
	})

	t.Run("errors wrapped", func(t *testing.T) {
		td := newTestDeps(t)
		td.models.listErr = errors.New("list failed")
		td.models.availableErr = errors.New("available failed")
		td.models.loadErr = errors.New("load failed")
		td.models.removeErr = errors.New("remove failed")
		cases := []struct {
			args []string
			want string
		}{
			{[]string{"models", "list"}, "list failed"},
			{[]string{"models", "available"}, "available failed"},
			{[]string{"models", "load", "m"}, "load failed"},
			{[]string{"models", "remove", "m"}, "remove failed"},
		}
		for _, c := range cases {
			_, err := execute(t, td.deps, c.args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("args %v: err = %v, want %q", c.args, err, c.want)
			}
		}
	})
}

func TestConfiguredDefaults(t *testing.T) {
	td := newTestDeps(t)
	td.deps.Model = "configured-model"
	td.deps.Wait = 9
	td.deps.IdleTimeout = 3 * time.Minute
	td.deps.Input = "headset"
	td.deps.Sources = map[string]string{"headset": "Nothing Ear (3)"}

	if _, err := execute(t, td.deps, "recognize", "--no-paste"); err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if td.rec.model != "configured-model" || td.rec.wait != 9 || td.rec.input != "Nothing Ear (3)" {
		t.Fatalf("recognizer model=%q wait=%d input=%q", td.rec.model, td.rec.wait, td.rec.input)
	}

	td = newTestDeps(t)
	td.deps.Model = "configured-model"
	td.deps.IdleTimeout = 3 * time.Minute
	td.deps.Input = "headset"
	td.deps.Sources = map[string]string{"headset": "Nothing Ear (3)"}
	td.svc.reply = service.Reply{PID: 1, Options: service.Options{Model: "configured-model"}}
	if _, err := execute(t, td.deps, "service", "start"); err != nil {
		t.Fatalf("service start: %v", err)
	}
	if td.svc.startOpts.Model != "configured-model" ||
		td.svc.startOpts.IdleTimeout != 3*time.Minute ||
		td.svc.startOpts.Input != "Nothing Ear (3)" ||
		td.svc.startOpts.Language != "ru" {
		t.Fatalf("start opts = %+v", td.svc.startOpts)
	}
}

func TestServiceCommands(t *testing.T) {
	reply := service.Reply{PID: 123, Options: service.Options{Model: "model-a"}}

	t.Run("start", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.reply = reply
		out, err := execute(t, td.deps, "service", "--model", "model-a", "--idle-timeout", "2m", "start")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.svc.startCalled {
			t.Fatal("Start not called")
		}
		if td.svc.startOpts.ModelDir != td.deps.ModelDir ||
			td.svc.startOpts.Model != "model-a" ||
			td.svc.startOpts.IdleTimeout != 2*time.Minute ||
			td.svc.startOpts.Backend != transcribe.BackendAuto ||
			td.svc.startOpts.Language != "ru" {
			t.Fatalf("start opts = %+v", td.svc.startOpts)
		}
		if !strings.Contains(out, "Service started (pid 123, model model-a)") {
			t.Fatalf("output = %q", out)
		}
	})

	t.Run("already running", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.reply = reply
		td.svc.alreadyRunning = true
		out, err := execute(t, td.deps, "service", "start")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(out, "Service already running (pid 123, model model-a)") {
			t.Fatalf("output = %q", out)
		}
	})

	t.Run("stop", func(t *testing.T) {
		td := newTestDeps(t)
		out, err := execute(t, td.deps, "service", "stop")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.svc.stopCalled || !strings.Contains(out, "Service stopped") {
			t.Fatalf("stopCalled=%v output=%q", td.svc.stopCalled, out)
		}
	})

	t.Run("restart", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.restartReply = reply
		out, err := execute(t, td.deps, "service", "--model", "model-a", "restart")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !td.svc.restartCalled {
			t.Fatal("Restart not called")
		}
		if td.svc.restartOpts.Model != "model-a" {
			t.Fatalf("restart model = %q, want model-a", td.svc.restartOpts.Model)
		}
		if !strings.Contains(out, "Service restarted (pid 123, model model-a)") {
			t.Fatalf("output = %q", out)
		}
	})

	t.Run("input selection", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "--input", "service-mic", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Input != "service-mic" {
			t.Fatalf("start input = %q, want service-mic", td.svc.startOpts.Input)
		}

		td = newTestDeps(t)
		td.deps.Input = "configured-mic"
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Input != "configured-mic" {
			t.Fatalf("restart configured input = %q, want configured-mic", td.svc.restartOpts.Input)
		}

		td = newTestDeps(t)
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "--input", "new-mic", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Input != "new-mic" {
			t.Fatalf("restart opts input = %q, want new-mic", td.svc.restartOpts.Input)
		}

		td = newTestDeps(t)
		td.deps.Sources = map[string]string{"headset": "Nothing Ear (3)"}
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "--input", "headset", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Input != "Nothing Ear (3)" {
			t.Fatalf("alias input = %q, want Nothing Ear (3)", td.svc.startOpts.Input)
		}
	})

	t.Run("language selection", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "--language", "en-US", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Language != "en-us" {
			t.Fatalf("start language = %q, want en-us", td.svc.startOpts.Language)
		}

		td = newTestDeps(t)
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Language != "ru" {
			t.Fatalf("default start language = %q, want ru", td.svc.startOpts.Language)
		}

		td = newTestDeps(t)
		td.deps.Language = "en"
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Language != "en" {
			t.Fatalf("restart configured language = %q, want en", td.svc.restartOpts.Language)
		}

		td = newTestDeps(t)
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "--language", "auto", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Language != "auto" {
			t.Fatalf("restart opts language = %q, want auto", td.svc.restartOpts.Language)
		}
	})

	t.Run("backend selection", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Backend = transcribe.BackendVulkan
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Backend != transcribe.BackendVulkan {
			t.Fatalf("start backend = %q, want vulkan", td.svc.startOpts.Backend)
		}

		td = newTestDeps(t)
		td.deps.Backend = transcribe.BackendVulkan
		td.svc.reply = reply
		if _, err := execute(t, td.deps, "service", "--cpu-only", "start"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.startOpts.Backend != transcribe.BackendCPU {
			t.Fatalf("start cpu-only backend = %q, want cpu", td.svc.startOpts.Backend)
		}
	})

	t.Run("restart backend", func(t *testing.T) {
		td := newTestDeps(t)
		td.deps.Backend = transcribe.BackendVulkan
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Backend != transcribe.BackendVulkan {
			t.Fatalf("restart backend = %q, want vulkan", td.svc.restartOpts.Backend)
		}

		td = newTestDeps(t)
		td.deps.Backend = transcribe.BackendVulkan
		td.svc.restartReply = reply
		if _, err := execute(t, td.deps, "service", "--cpu-only", "restart"); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if td.svc.restartOpts.Backend != transcribe.BackendCPU {
			t.Fatalf("restart cpu-only backend = %q, want cpu", td.svc.restartOpts.Backend)
		}
	})

	t.Run("invalid timeout", func(t *testing.T) {
		td := newTestDeps(t)
		_, err := execute(t, td.deps, "service", "--idle-timeout", "0s", "start")
		if err == nil || !strings.Contains(err.Error(), "idle timeout") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("errors wrapped", func(t *testing.T) {
		td := newTestDeps(t)
		td.svc.startErr = errors.New("start failed")
		td.svc.stopErr = errors.New("stop failed")
		td.svc.restartErr = errors.New("restart failed")
		cases := []struct {
			args []string
			want string
		}{
			{[]string{"service", "start"}, "start failed"},
			{[]string{"service", "stop"}, "stop failed"},
			{[]string{"service", "restart"}, "restart failed"},
		}
		for _, c := range cases {
			_, err := execute(t, td.deps, c.args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("args %v: err = %v, want %q", c.args, err, c.want)
			}
		}
	})
}

var _ Recognizer = (*fakeRecognizer)(nil)
var _ ModelManager = (*fakeManager)(nil)
var _ Service = (*fakeService)(nil)
