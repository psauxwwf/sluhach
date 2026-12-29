package command

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"tinyasr/pkg/models"
	"tinyasr/pkg/stt"
)

type fakeRecognizer struct {
	mu           sync.Mutex
	text         string
	stopText     string
	err          error
	block        bool
	called       bool
	calls        int
	streamCalled bool
	segments     []string
	calledCh     chan struct{}
	model        string
	wait         int
	input        string
	language     string
}

func (f *fakeRecognizer) Start(ctx context.Context, model string, wait int, input string, language string, ready func() error) (string, error) {
	f.mu.Lock()
	f.called = true
	f.calls++
	f.model = model
	f.wait = wait
	f.input = input
	f.language = language
	f.mu.Unlock()
	if ready != nil {
		if err := ready(); err != nil {
			return "", err
		}
	}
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

func (f *fakeRecognizer) StartStream(ctx context.Context, model string, wait int, input string, language string, sink stt.SegmentSink, ready func() error) (string, error) {
	f.mu.Lock()
	f.called = true
	f.calls++
	f.streamCalled = true
	f.model = model
	f.wait = wait
	f.input = input
	f.language = language
	segments := append([]string(nil), f.segments...)
	f.mu.Unlock()
	if ready != nil {
		if err := ready(); err != nil {
			return "", err
		}
	}
	if f.calledCh != nil {
		select {
		case f.calledCh <- struct{}{}:
		default:
		}
	}
	for _, segment := range segments {
		if err := sink(segment); err != nil {
			return "", err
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

func (f *fakeRecognizer) wasStreaming() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streamCalled
}

func (f *fakeRecognizer) args() (model string, wait int, input, language string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.model, f.wait, f.input, f.language
}

type fakeTypist struct {
	mu       sync.Mutex
	startErr error
	typeErr  error
	closeErr error
	started  bool
	closed   bool
	typed    []string
}

func (f *fakeTypist) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.started = true
	return nil
}

func (f *fakeTypist) Type(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.typeErr != nil {
		return f.typeErr
	}
	f.typed = append(f.typed, text)
	return nil
}

func (f *fakeTypist) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return f.closeErr
}

func (f *fakeTypist) snapshot() (started, closed bool, typed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started, f.closed, append([]string(nil), f.typed...)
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

type testDeps struct {
	rec           *fakeRecognizer
	mgr           *fakeManager
	typist        *fakeTypist
	deps          Deps
	copied        []string
	copyErr       error
	tokenCleared  bool
	tokenClearErr error
	prepare       func(ctx context.Context, input string) (func() error, error)
	inputs        []stt.InputDevice
	inputsErr     error
}

func newTestDeps(t *testing.T) *testDeps {
	t.Helper()
	td := &testDeps{
		rec:    &fakeRecognizer{text: "hello world"},
		mgr:    &fakeManager{},
		typist: &fakeTypist{},
	}
	td.deps = Deps{
		Recognizer:  td.rec,
		Models:      td.mgr,
		ControlRoot: t.TempDir(),
		Model:       "en-ru-uk",
		Input:       "default-mic",
		Sources:     map[string]string{"laptop": "Starship/Matisse"},
		Language:    "ru",
		Wait:        3,
		ClipEnabled: true,
		Typist:      td.typist,
		Copy: func(text string) error {
			td.copied = append(td.copied, text)
			return td.copyErr
		},
		ClearToken: func() error {
			td.tokenCleared = true
			return td.tokenClearErr
		},
		ListInputs: func() ([]stt.InputDevice, error) {
			return td.inputs, td.inputsErr
		},
	}
	td.deps.PrepareInput = func(ctx context.Context, input string) (func() error, error) {
		if td.prepare != nil {
			return td.prepare(ctx, input)
		}
		return func() error { return nil }, nil
	}
	return td
}

func execute(t *testing.T, ctx context.Context, deps Deps, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := New(deps)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return out.String(), err
}

func TestHelpAndArguments(t *testing.T) {
	td := newTestDeps(t)
	out, err := execute(t, context.Background(), td.deps, "--help")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"tinyasr", "reco", "clear", "models"} {
		if !strings.Contains(out, want) {
			t.Fatalf("help missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "service") {
		t.Fatalf("help still mentions service:\n%s", out)
	}

	if _, err := execute(t, context.Background(), td.deps, "reco", "extra"); err == nil {
		t.Fatal("expected error for extra argument")
	}
	if _, err := execute(t, context.Background(), td.deps, "--unknown"); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestRecognizeUsesDefaults(t *testing.T) {
	td := newTestDeps(t)
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "listening") || !strings.Contains(out, "hello world") || !strings.Contains(out, copiedToClip) {
		t.Fatalf("output = %q", out)
	}
	if len(td.copied) != 1 || td.copied[0] != "hello world" {
		t.Fatalf("copied = %v", td.copied)
	}
	model, wait, input, language := td.rec.args()
	if model != "en-ru-uk" || wait != 3 || input != "default-mic" || language != "ru" {
		t.Fatalf("args = (%q, %d, %q, %q)", model, wait, input, language)
	}
}

func TestRecognizeFlagsAndSourceAlias(t *testing.T) {
	td := newTestDeps(t)
	out, err := execute(t, context.Background(), td.deps,
		"reco", "-m", "fr-de", "-w", "8", "-i", "laptop", "-l", "AUTO", "--no-paste")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "hello world") {
		t.Fatalf("output = %q", out)
	}
	if strings.Contains(out, copiedToClip) || len(td.copied) != 0 {
		t.Fatalf("copied despite --no-paste: %v, output %q", td.copied, out)
	}
	model, wait, input, language := td.rec.args()
	if model != "fr-de" || wait != 8 || input != "Starship/Matisse" || language != "auto" {
		t.Fatalf("args = (%q, %d, %q, %q)", model, wait, input, language)
	}
}

func TestRecognizeClipDisabledByDefault(t *testing.T) {
	td := newTestDeps(t)
	td.deps.ClipEnabled = false
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(td.copied) != 0 || strings.Contains(out, copiedToClip) {
		t.Fatalf("copied with clip disabled: %v, %q", td.copied, out)
	}
	out, err = execute(t, context.Background(), td.deps, "reco", "--no-paste=false")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(td.copied) != 1 || !strings.Contains(out, copiedToClip) {
		t.Fatalf("not copied with --no-paste=false: %v, %q", td.copied, out)
	}
}

func TestRecognizePasteMode(t *testing.T) {
	td := newTestDeps(t)
	td.deps.Typing.Enabled = true
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(td.copied) != 1 || td.copied[0] != "hello world" {
		t.Fatalf("copied = %v, want [hello world]", td.copied)
	}
	started, closed, typed := td.typist.snapshot()
	if !started || !closed || len(typed) != 1 || typed[0] != "hello world" {
		t.Fatalf("typist started=%v closed=%v typed=%v", started, closed, typed)
	}
	if strings.Contains(out, pasteNotice) {
		t.Fatalf("unexpected paste notice:\n%s", out)
	}
}

func TestRecognizeStreamsOutput(t *testing.T) {
	td := newTestDeps(t)
	td.deps.StreamEnabled = true
	td.rec.segments = []string{"раз", "два"}
	td.rec.text = "раз два"
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.rec.wasStreaming() {
		t.Fatal("streaming recognizer was not used")
	}
	if !strings.Contains(out, "раз\nдва") {
		t.Fatalf("streamed segments missing or out of order:\n%s", out)
	}
	if strings.Contains(out, "\nраз два\n") {
		t.Fatalf("final text duplicated after streaming:\n%s", out)
	}
	if len(td.copied) != 1 || td.copied[0] != "раз два" {
		t.Fatalf("copied = %v, want [раз два]", td.copied)
	}
	if !strings.Contains(out, copiedToClip) {
		t.Fatalf("output missing clipboard notice:\n%s", out)
	}
}

func TestRecognizeStreamAndPaste(t *testing.T) {
	td := newTestDeps(t)
	td.deps.StreamEnabled = true
	td.deps.Typing.Enabled = true
	td.rec.segments = []string{"раз", "два"}
	td.rec.text = "раз два"
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "раз\nдва") {
		t.Fatalf("streamed segments missing:\n%s", out)
	}
	started, closed, typed := td.typist.snapshot()
	if !started || !closed || len(typed) != 1 || typed[0] != "раз два" {
		t.Fatalf("typist started=%v closed=%v typed=%v", started, closed, typed)
	}
	if len(td.copied) != 1 || td.copied[0] != "раз два" {
		t.Fatalf("copied = %v, want [раз два]", td.copied)
	}
}

func TestRecognizeStreamFlagEnablesStreaming(t *testing.T) {
	td := newTestDeps(t)
	td.rec.segments = []string{"раз", "два"}
	td.rec.text = "раз два"
	out, err := execute(t, context.Background(), td.deps, "reco", "--stream")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.rec.wasStreaming() {
		t.Fatal("--stream did not enable streaming")
	}
	if !strings.Contains(out, "раз\nдва") {
		t.Fatalf("streamed segments missing:\n%s", out)
	}
}

func TestRecognizeStreamFlagDisablesStreaming(t *testing.T) {
	td := newTestDeps(t)
	td.deps.StreamEnabled = true
	td.rec.segments = []string{"раз", "два"}
	td.rec.text = "раз два"
	out, err := execute(t, context.Background(), td.deps, "reco", "--stream=false")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if td.rec.wasStreaming() {
		t.Fatal("--stream=false still used streaming")
	}
	if strings.Contains(out, "\nраз\nдва\n") {
		t.Fatalf("segments appeared with streaming disabled:\n%s", out)
	}
	if !strings.Contains(out, "\nраз два\n") {
		t.Fatalf("final text missing with streaming disabled:\n%s", out)
	}
}

func TestRecognizeTypeFlagDisablesPaste(t *testing.T) {
	td := newTestDeps(t)
	td.deps.Typing.Enabled = true
	out, err := execute(t, context.Background(), td.deps, "reco", "--type=false")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	started, closed, typed := td.typist.snapshot()
	if started || closed || len(typed) != 0 {
		t.Fatalf("typist used with --type=false: started=%v closed=%v typed=%v", started, closed, typed)
	}
	if len(td.copied) != 1 || !strings.Contains(out, copiedToClip) {
		t.Fatalf("clipboard not used: %v, %q", td.copied, out)
	}
}

func TestRecognizeTypeFlagEnablesPaste(t *testing.T) {
	td := newTestDeps(t)
	_, err := execute(t, context.Background(), td.deps, "reco", "--type")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	started, closed, typed := td.typist.snapshot()
	if !started || !closed || len(typed) != 1 || typed[0] != "hello world" {
		t.Fatalf("typist started=%v closed=%v typed=%v", started, closed, typed)
	}
}

func TestRecognizePasteErrorIsReported(t *testing.T) {
	td := newTestDeps(t)
	td.deps.Typing.Enabled = true
	td.typist.typeErr = errors.New("no portal")
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, pasteNotice) || !strings.Contains(out, "no portal") {
		t.Fatalf("output missing paste warning:\n%s", out)
	}
	started, closed, typed := td.typist.snapshot()
	if !started || !closed || len(typed) != 0 {
		t.Fatalf("typist started=%v closed=%v typed=%v", started, closed, typed)
	}
	if len(td.copied) != 1 {
		t.Fatalf("copied = %v, want recognized text despite paste failure", td.copied)
	}
}

func TestRecognizeEmptyResultSkipsClipboard(t *testing.T) {
	td := newTestDeps(t)
	td.rec.text = ""
	td.deps.Typing.Enabled = true
	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(td.copied) != 0 || strings.Contains(out, copiedToClip) {
		t.Fatalf("copied empty result: %v, %q", td.copied, out)
	}
	started, closed, typed := td.typist.snapshot()
	if started || closed || len(typed) != 0 {
		t.Fatalf("pasted empty result: started=%v closed=%v typed=%v", started, closed, typed)
	}
}

func TestRecognizeCopyError(t *testing.T) {
	td := newTestDeps(t)
	td.copyErr = errors.New("no clipboard")
	_, err := execute(t, context.Background(), td.deps, "reco")
	if err == nil || !strings.Contains(err.Error(), "copy to clipboard") {
		t.Fatalf("err = %v", err)
	}
}

func TestRecognizeRecognizerError(t *testing.T) {
	td := newTestDeps(t)
	td.rec.err = errors.New("boom")
	_, err := execute(t, context.Background(), td.deps, "reco")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestRecognizeValidation(t *testing.T) {
	td := newTestDeps(t)
	if _, err := execute(t, context.Background(), td.deps, "reco", "-m", ""); err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("empty model err = %v", err)
	}
	if _, err := execute(t, context.Background(), td.deps, "reco", "-w", "-1"); err == nil || !strings.Contains(err.Error(), "wait") {
		t.Fatalf("negative wait err = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := execute(t, ctx, td.deps, "reco"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled err = %v", err)
	}
}

func TestRecognizePrepareInput(t *testing.T) {
	td := newTestDeps(t)
	var prepared, restored bool
	td.deps.PrepareInput = func(_ context.Context, input string) (func() error, error) {
		if input != "default-mic" {
			t.Fatalf("PrepareInput input = %q", input)
		}
		prepared = true
		return func() error { restored = true; return nil }, nil
	}
	if _, err := execute(t, context.Background(), td.deps, "reco"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !prepared || !restored {
		t.Fatalf("prepared=%v restored=%v", prepared, restored)
	}

	td.rec.mu.Lock()
	td.rec.called = false
	td.rec.mu.Unlock()
	td.deps.PrepareInput = func(context.Context, string) (func() error, error) {
		return nil, errors.New("pactl failed")
	}
	if _, err := execute(t, context.Background(), td.deps, "reco"); err == nil || !strings.Contains(err.Error(), "pactl failed") {
		t.Fatalf("prepare err = %v", err)
	}
	td.rec.mu.Lock()
	called := td.rec.called
	td.rec.mu.Unlock()
	if called {
		t.Fatal("recognizer ran despite prepare failure")
	}

	td.deps.PrepareInput = func(context.Context, string) (func() error, error) {
		return func() error { return errors.New("restore failed") }, nil
	}
	if _, err := execute(t, context.Background(), td.deps, "reco"); err == nil || !strings.Contains(err.Error(), "restore failed") {
		t.Fatalf("restore err = %v", err)
	}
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
	first := make(chan result, 1)
	go func() {
		out, err := execute(t, context.Background(), td.deps, "reco")
		first <- result{out, err}
	}()
	select {
	case <-td.rec.calledCh:
	case <-time.After(5 * time.Second):
		t.Fatal("recognizer did not start")
	}

	out, err := execute(t, context.Background(), td.deps, "reco")
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if !strings.Contains(out, recordStopped) {
		t.Fatalf("second output = %q", out)
	}
	td.rec.mu.Lock()
	calls := td.rec.calls
	td.rec.mu.Unlock()
	if calls != 1 {
		t.Fatalf("recognizer calls = %d, want 1", calls)
	}
	select {
	case res := <-first:
		if res.err != nil {
			t.Fatalf("first err = %v", res.err)
		}
		if !strings.Contains(res.out, "stopped early") {
			t.Fatalf("first output = %q", res.out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first invocation did not finish")
	}
}

func TestRecognizeCtrlCStopsAndTranscribes(t *testing.T) {
	td := newTestDeps(t)
	td.rec.block = true
	td.rec.stopText = "stopped early"
	td.rec.calledCh = make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := execute(t, ctx, td.deps, "reco")
		done <- result{out, err}
	}()
	select {
	case <-td.rec.calledCh:
	case <-time.After(5 * time.Second):
		t.Fatal("recognizer did not start")
	}
	cancel()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("err = %v", res.err)
		}
		if !strings.Contains(res.out, "stopped early") {
			t.Fatalf("output = %q", res.out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recognize did not finish")
	}
}

func TestRecognizeListInputs(t *testing.T) {
	td := newTestDeps(t)
	td.inputs = []stt.InputDevice{
		{Index: 8, Name: "default", HostAPI: "ALSA", Default: true},
		{Index: 11, Name: "Starship/Matisse HD Audio Controller Analog Stereo", HostAPI: "JACK"},
	}
	out, err := execute(t, context.Background(), td.deps, "reco", "--list-inputs")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"Host API", "ALSA", "JACK", "default", "Starship/Matisse", "*"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if td.rec.called {
		t.Fatal("recognize ran despite --list-inputs")
	}

	td.inputsErr = errors.New("no portaudio")
	if _, err := execute(t, context.Background(), td.deps, "reco", "--list-inputs"); err == nil || !strings.Contains(err.Error(), "list inputs") {
		t.Fatalf("list inputs err = %v", err)
	}
}

func TestClear(t *testing.T) {
	td := newTestDeps(t)
	if _, err := execute(t, context.Background(), td.deps, "clear"); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !td.mgr.cleared {
		t.Fatal("Clear not called")
	}
	if !td.tokenCleared {
		t.Fatal("portal token not cleared")
	}
	td.mgr.clearErr = errors.New("disk full")
	if _, err := execute(t, context.Background(), td.deps, "clear"); err == nil || !strings.Contains(err.Error(), "clear models") {
		t.Fatalf("clear err = %v", err)
	}
	td.mgr.clearErr = nil
	td.tokenClearErr = errors.New("permission denied")
	if _, err := execute(t, context.Background(), td.deps, "clear"); err == nil || !strings.Contains(err.Error(), "clear portal token") {
		t.Fatalf("clear token err = %v", err)
	}
}

func TestModels(t *testing.T) {
	td := newTestDeps(t)
	td.mgr.available = []models.Model{
		{Name: "en-ru-uk", Languages: []string{"en", "ru", "uk"}, Size: "31.9 MiB", SizeBytes: 33400935},
	}
	out, err := execute(t, context.Background(), td.deps, "models", "available")
	if err != nil {
		t.Fatalf("available: %v", err)
	}
	for _, want := range []string{"Languages", "en, ru, uk", "en-ru-uk", "31.9 MiB"} {
		if !strings.Contains(out, want) {
			t.Fatalf("available output missing %q:\n%s", want, out)
		}
	}

	out, err = execute(t, context.Background(), td.deps, "models", "load", "en-ru-uk")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if td.mgr.loadName != "en-ru-uk" || !strings.Contains(out, "download progress") {
		t.Fatalf("load name=%q output=%q", td.mgr.loadName, out)
	}

	td.mgr.list = []models.Model{{Name: "en-ru-uk", Path: "/models/en-ru-uk.tzf"}}
	out, err = execute(t, context.Background(), td.deps, "models", "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, want := range []string{"Name", "Path", "en-ru-uk", "/models/en-ru-uk.tzf"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output missing %q:\n%s", want, out)
		}
	}

	if _, err := execute(t, context.Background(), td.deps, "models", "remove", "en-ru-uk"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if td.mgr.removed != "en-ru-uk" {
		t.Fatalf("removed = %q", td.mgr.removed)
	}

	td.mgr.loadErr = errors.New("load failed")
	if _, err := execute(t, context.Background(), td.deps, "models", "load", "x"); err == nil || !strings.Contains(err.Error(), "load model") {
		t.Fatalf("load err = %v", err)
	}
	if _, err := execute(t, context.Background(), td.deps, "models", "load"); err == nil {
		t.Fatal("expected error for missing model argument")
	}
}
