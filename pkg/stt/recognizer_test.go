package stt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"sluhach/pkg/models"
)

func TestInt16ToFloat32(t *testing.T) {
	tests := []struct {
		name string
		in   []int16
		want []float32
	}{
		{name: "empty", in: nil, want: []float32{}},
		{name: "zero", in: []int16{0}, want: []float32{0}},
		{name: "one", in: []int16{1}, want: []float32{float32(1) / 32768.0}},
		{name: "minus one", in: []int16{-1}, want: []float32{float32(-1) / 32768.0}},
		{name: "max", in: []int16{32767}, want: []float32{float32(32767) / 32768.0}},
		{name: "min", in: []int16{-32768}, want: []float32{-1}},
		{
			name: "multiple",
			in:   []int16{0, 16384, -16384, 32767, -32768},
			want: []float32{0, 0.5, -0.5, float32(32767) / 32768.0, -1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := int16ToFloat32(tt.in)
			if len(got) != len(tt.want) {
				t.Fatalf("len = %d, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if diff := got[i] - tt.want[i]; diff > 1e-7 || diff < -1e-7 {
					t.Fatalf("sample %d = %v, want %v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

type fakeCapture struct {
	mu        sync.Mutex
	input     string
	chunks    []audioChunk
	startErr  error
	stopErr   error
	startedCh chan struct{}
	started   bool
	stopped   bool
	stopCalls int
	emit      func(audioChunk)
}

func (f *fakeCapture) Start(emit func(audioChunk)) error {
	if f.startErr != nil {
		return f.startErr
	}
	f.mu.Lock()
	f.started = true
	f.emit = emit
	f.mu.Unlock()
	if f.startedCh != nil {
		close(f.startedCh)
	}
	for _, chunk := range f.chunks {
		emit(chunk)
	}
	return nil
}

func (f *fakeCapture) Stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	f.stopped = true
	return f.stopErr
}

func (f *fakeCapture) send(chunk audioChunk) {
	f.mu.Lock()
	emit := f.emit
	f.mu.Unlock()
	emit(chunk)
}

func (f *fakeCapture) state() (started, stopped bool, stopCalls int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started, f.stopped, f.stopCalls
}

type fakeEngine struct {
	mu        sync.Mutex
	langs     []string
	text      string
	err       error
	calls     [][]float32
	languages []string
	freed     bool
}

func (f *fakeEngine) Languages() []string {
	return f.langs
}

func (f *fakeEngine) Transcribe(language string, samples []float32) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]float32(nil), samples...))
	f.languages = append(f.languages, language)
	if f.err != nil {
		return "", f.err
	}
	return f.text, nil
}

func (f *fakeEngine) Free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

func (f *fakeEngine) callSizes() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	sizes := make([]int, len(f.calls))
	for i, call := range f.calls {
		sizes[i] = len(call)
	}
	return sizes
}

func (f *fakeEngine) callLanguages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.languages...)
}

type fakeLID struct {
	mu         sync.Mutex
	language   string
	err        error
	candidates []string
	freed      bool
}

func (f *fakeLID) Detect(_ []float32, candidates []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.candidates = append([]string(nil), candidates...)
	if f.err != nil {
		return "", f.err
	}
	return f.language, nil
}

func (f *fakeLID) Free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

func newTestRecognizer(
	t *testing.T,
	capture *fakeCapture,
	eng *fakeEngine,
	lid *fakeLID,
) (*Recognizer, string) {
	t.Helper()
	modelDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modelDir, models.DefaultModel+".tzf"), []byte("tzf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, models.LIDFile), []byte("lid"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(modelDir)
	s.setTestHooks(capture, eng, lid)
	return s, modelDir
}

func (s *Recognizer) setTestHooks(capture *fakeCapture, eng *fakeEngine, lid *fakeLID) {
	s.newCapture = func(input string) audioCapture {
		capture.input = input
		return capture
	}
	s.loadEngine = func(string, string) (engine, error) {
		return eng, nil
	}
	s.loadLID = func(string, string) (languageDetector, error) {
		if lid == nil {
			return nil, errors.New("unexpected LID load")
		}
		return lid, nil
	}
}

func TestStartTranscribes(t *testing.T) {
	short := constantSamples(0.5, 800)
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: short,
		at:      time.Unix(0, 0).Add(50 * time.Millisecond),
	}}}
	eng := &fakeEngine{langs: []string{"ru", "en"}, text: "  hello world \n"}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	s.maxDuration = 50 * time.Millisecond

	text, err := s.Start(context.Background(), models.DefaultModel, 5, "Starship/Matisse", "ru")
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	if text != "hello world" {
		t.Fatalf("text = %q, want hello world", text)
	}
	if capture.input != "Starship/Matisse" {
		t.Fatalf("capture input = %q", capture.input)
	}
	sizes := eng.callSizes()
	if len(sizes) != 1 || sizes[0] != len(short) {
		t.Fatalf("engine call sizes = %v, want [%d]", sizes, len(short))
	}
	if got := eng.callLanguages(); len(got) != 1 || got[0] != "ru" {
		t.Fatalf("engine languages = %v, want [ru]", got)
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
	}
	started, stopped, stopCalls := capture.state()
	if !started || !stopped || stopCalls != 1 {
		t.Fatalf("capture state started=%v stopped=%v stopCalls=%d", started, stopped, stopCalls)
	}
}

func TestStartLanguageSelection(t *testing.T) {
	t.Run("explicit supported language", func(t *testing.T) {
		capture := &fakeCapture{chunks: []audioChunk{{
			samples: constantSamples(0.5, 800),
			at:      time.Unix(0, 0).Add(50 * time.Millisecond),
		}}}
		eng := &fakeEngine{langs: []string{"en", "ru"}, text: "ok"}
		s, _ := newTestRecognizer(t, capture, eng, nil)
		s.maxDuration = 50 * time.Millisecond
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", "RU"); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := eng.callLanguages(); len(got) != 1 || got[0] != "ru" {
			t.Fatalf("languages = %v, want [ru]", got)
		}
	})

	t.Run("unsupported language fails before recording", func(t *testing.T) {
		capture := &fakeCapture{}
		eng := &fakeEngine{langs: []string{"en"}}
		s, _ := newTestRecognizer(t, capture, eng, nil)
		_, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru")
		if err == nil || !contains(err.Error(), "does not support language") {
			t.Fatalf("err = %v", err)
		}
		if started, _, _ := capture.state(); started {
			t.Fatal("capture started despite language error")
		}
	})

	t.Run("auto uses LID", func(t *testing.T) {
		capture := &fakeCapture{chunks: []audioChunk{{
			samples: constantSamples(0.5, 800),
			at:      time.Unix(0, 0).Add(50 * time.Millisecond),
		}}}
		eng := &fakeEngine{langs: []string{"en", "ru"}, text: "ok"}
		lid := &fakeLID{language: "en"}
		s, _ := newTestRecognizer(t, capture, eng, lid)
		s.maxDuration = 50 * time.Millisecond
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", "auto"); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := eng.callLanguages(); len(got) != 1 || got[0] != "en" {
			t.Fatalf("languages = %v, want [en]", got)
		}
		if len(lid.candidates) != 2 || !lid.freed {
			t.Fatalf("LID candidates=%v freed=%v", lid.candidates, lid.freed)
		}
	})

	t.Run("auto single language skips LID", func(t *testing.T) {
		capture := &fakeCapture{chunks: []audioChunk{{
			samples: constantSamples(0.5, 800),
			at:      time.Unix(0, 0).Add(50 * time.Millisecond),
		}}}
		eng := &fakeEngine{langs: []string{"ru"}, text: "ok"}
		s, _ := newTestRecognizer(t, capture, eng, nil)
		s.maxDuration = 50 * time.Millisecond
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", ""); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := eng.callLanguages(); len(got) != 1 || got[0] != "ru" {
			t.Fatalf("languages = %v, want [ru]", got)
		}
	})
}

func TestStartSilenceReturnsEmptyWithoutTranscribing(t *testing.T) {
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: constantSamples(0.001, sampleRate/10),
		at:      time.Unix(0, 0).Add(100 * time.Millisecond),
	}}}
	eng := &fakeEngine{langs: []string{"ru"}, text: "hallucination"}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	s.maxDuration = 100 * time.Millisecond

	text, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru")
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	if text != "" {
		t.Fatalf("text = %q, want empty", text)
	}
	if len(eng.calls) != 0 {
		t.Fatalf("Transcribe calls = %d, want 0", len(eng.calls))
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
	}
}

func TestStartStopsAfterWaitSilence(t *testing.T) {
	speech := constantSamples(0.5, 800)
	silence := constantSamples(0.001, 16000)
	capture := &fakeCapture{chunks: []audioChunk{
		{samples: speech, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
		{samples: silence, at: time.Unix(0, 0).Add(1050 * time.Millisecond)},
	}}
	eng := &fakeEngine{langs: []string{"ru"}, text: "done"}
	s, _ := newTestRecognizer(t, capture, eng, nil)

	text, err := s.Start(context.Background(), models.DefaultModel, 1, "", "ru")
	if err != nil {
		t.Fatalf("Start error = %v", err)
	}
	if text != "done" {
		t.Fatalf("text = %q, want done", text)
	}
	sizes := eng.callSizes()
	if len(sizes) != 1 || sizes[0] != len(speech)+len(silence) {
		t.Fatalf("engine call sizes = %v", sizes)
	}
}

func TestStartContextCanceledDuringRecording(t *testing.T) {
	started := make(chan struct{})
	capture := &fakeCapture{startedCh: started}
	eng := &fakeEngine{langs: []string{"ru"}, text: "unused"}
	s, _ := newTestRecognizer(t, capture, eng, nil)

	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru")
		resultCh <- result{text: text, err: err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not start")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.1, silenceWindowSamples),
		at:      time.Unix(0, 0).Add(20 * time.Millisecond),
	})
	cancel()

	res := <-resultCh
	if !errors.Is(res.err, context.Canceled) {
		t.Fatalf("Start error = %v, want context.Canceled", res.err)
	}
	if res.text != "" {
		t.Fatalf("Start text = %q, want empty", res.text)
	}
	if len(eng.calls) != 0 {
		t.Fatalf("Transcribe calls = %d, want 0", len(eng.calls))
	}
	_, stopped, stopCalls := capture.state()
	if !stopped || stopCalls != 1 {
		t.Fatalf("capture stopped=%v stopCalls=%d", stopped, stopCalls)
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
	}
}

func TestStartStopRequestedTranscribes(t *testing.T) {
	started := make(chan struct{})
	capture := &fakeCapture{startedCh: started}
	eng := &fakeEngine{langs: []string{"ru"}, text: "stopped early"}
	s, _ := newTestRecognizer(t, capture, eng, nil)

	ctx, cancel := context.WithCancelCause(context.Background())
	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru")
		resultCh <- result{text: text, err: err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not start")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.006, silenceWindowSamples),
		at:      time.Unix(0, 0).Add(20 * time.Millisecond),
	})
	cancel(ErrStopRequested)

	res := <-resultCh
	if res.err != nil {
		t.Fatalf("Start error = %v", res.err)
	}
	if res.text != "stopped early" {
		t.Fatalf("Start text = %q, want stopped early", res.text)
	}
	_, stopped, stopCalls := capture.state()
	if !stopped || stopCalls != 1 {
		t.Fatalf("capture stopped=%v stopCalls=%d", stopped, stopCalls)
	}
}

func TestStartCaptureStartError(t *testing.T) {
	capture := &fakeCapture{startErr: errors.New("no microphone")}
	eng := &fakeEngine{langs: []string{"ru"}}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	_, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru")
	if err == nil || !contains(err.Error(), "start audio capture") || !contains(err.Error(), "no microphone") {
		t.Fatalf("Start error = %v", err)
	}
	_, stopped, stopCalls := capture.state()
	if !stopped || stopCalls != 1 {
		t.Fatalf("capture stopped=%v stopCalls=%d", stopped, stopCalls)
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
	}
}

func TestStartMissingModelAndNegativeWait(t *testing.T) {
	capture := &fakeCapture{}
	eng := &fakeEngine{langs: []string{"ru"}}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	if _, err := s.Start(context.Background(), "missing", 5, "", "ru"); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("missing model err = %v", err)
	}
	if _, err := s.Start(context.Background(), models.DefaultModel, -1, "", "ru"); err == nil || !contains(err.Error(), "wait") {
		t.Fatalf("negative wait err = %v", err)
	}
}

func TestStartPreCanceledContext(t *testing.T) {
	capture := &fakeCapture{}
	eng := &fakeEngine{langs: []string{"ru"}}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Start(ctx, models.DefaultModel, 5, "", "ru"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start err = %v, want context.Canceled", err)
	}
	if started, stopped, _ := capture.state(); started || stopped {
		t.Fatalf("capture started=%v stopped=%v", started, stopped)
	}
}

func TestStartStopRequestedBeforeContext(t *testing.T) {
	capture := &fakeCapture{}
	eng := &fakeEngine{langs: []string{"ru"}}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrStopRequested)
	text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru")
	if err != nil || text != "" {
		t.Fatalf("Start = (%q, %v), want empty nil", text, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
