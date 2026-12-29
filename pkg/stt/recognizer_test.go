package stt

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tinyasr/pkg/models"
	"tinyasr/pkg/tinyasr"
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
	mu            sync.Mutex
	langs         []string
	text          string
	err           error
	calls         [][]float32
	languages     []string
	streamFactory func(language string) (tinyasr.SegmentStream, error)
	streamErr     error
	streamLangs   []string
	vad           tinyasr.VADDetector
	freed         bool
}

type fakeVAD struct {
	mu        sync.Mutex
	threshold float32
	push      func([]float32) bool
	frames    int
	freed     bool
}

func (v *fakeVAD) Push(frame []float32) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.frames++
	if v.push != nil {
		return v.push(frame)
	}
	var sum float64
	for _, sample := range frame {
		x := float64(sample)
		sum += x * x
	}
	rms := float32(math.Sqrt(sum / float64(len(frame))))
	return rms >= v.threshold
}

func (v *fakeVAD) Free() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.freed = true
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

func (f *fakeEngine) NewStream(language string) (tinyasr.SegmentStream, error) {
	f.mu.Lock()
	f.streamLangs = append(f.streamLangs, language)
	factory := f.streamFactory
	err := f.streamErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if factory != nil {
		return factory(language)
	}
	return &fakeStream{lang: language}, nil
}

func (f *fakeEngine) NewVAD() tinyasr.VADDetector {
	f.mu.Lock()
	vad := f.vad
	f.mu.Unlock()
	if vad != nil {
		return vad
	}
	return &fakeVAD{threshold: 0.02}
}

func (f *fakeEngine) Free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

func (f *fakeEngine) streamLanguages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.streamLangs...)
}

type fakeStream struct {
	mu          sync.Mutex
	lang        string
	pushes      [][]float32
	pushBatches [][][]tinyasr.Segment
	batches     [][]tinyasr.Segment
	finished    bool
	freed       bool
	nextErr     error
}

func (f *fakeStream) Push(samples []float32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := len(f.pushes)
	f.pushes = append(f.pushes, append([]float32(nil), samples...))
	if idx < len(f.pushBatches) {
		for _, batch := range f.pushBatches[idx] {
			f.batches = append(f.batches, batch)
		}
	}
}

func (f *fakeStream) Finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished = true
}

func (f *fakeStream) Next() ([]tinyasr.Segment, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nextErr != nil {
		return nil, false, f.nextErr
	}
	if len(f.batches) == 0 {
		return nil, false, nil
	}
	batch := f.batches[0]
	f.batches = f.batches[1:]
	return batch, true, nil
}

func (f *fakeStream) Free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

func (f *fakeStream) pushSizes() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	sizes := make([]int, len(f.pushes))
	for i, push := range f.pushes {
		sizes[i] = len(push)
	}
	return sizes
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

	text, err := s.Start(context.Background(), models.DefaultModel, 5, "Starship/Matisse", "ru", nil)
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

func TestStartCallsReadyAfterCaptureStarts(t *testing.T) {
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: constantSamples(0.5, 800),
		at:      time.Unix(0, 0).Add(50 * time.Millisecond),
	}}}
	eng := &fakeEngine{langs: []string{"ru"}, text: "ok"}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	s.maxDuration = 50 * time.Millisecond

	readyCalled := false
	text, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru", func() error {
		started, stopped, _ := capture.state()
		if !started || stopped {
			t.Fatalf("ready called with capture started=%v stopped=%v", started, stopped)
		}
		readyCalled = true
		return nil
	})
	if err != nil || text != "ok" {
		t.Fatalf("Start = (%q, %v), want ok nil", text, err)
	}
	if !readyCalled {
		t.Fatal("ready was not called")
	}
}

func TestStartReadyErrorStopsCapture(t *testing.T) {
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: constantSamples(0.5, 800),
		at:      time.Unix(0, 0).Add(50 * time.Millisecond),
	}}}
	eng := &fakeEngine{langs: []string{"ru"}, text: "ok"}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	s.maxDuration = 50 * time.Millisecond

	_, err := s.StartStream(context.Background(), models.DefaultModel, 1, "", "ru", func(string) error {
		return nil
	}, func() error {
		return errors.New("write output failed")
	})
	if err == nil || !strings.Contains(err.Error(), "write output failed") {
		t.Fatalf("err = %v, want write output failed", err)
	}
	started, stopped, stopCalls := capture.state()
	if !started || !stopped || stopCalls != 1 {
		t.Fatalf("capture state started=%v stopped=%v stopCalls=%d", started, stopped, stopCalls)
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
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
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", "RU", nil); err != nil {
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
		_, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru", nil)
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
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", "auto", nil); err != nil {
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
		if _, err := s.Start(context.Background(), models.DefaultModel, 5, "", "", nil); err != nil {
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

	text, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru", nil)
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
	speech := constantSamples(0.5, 15*vadFrameSamples) // 480 ms
	silence := constantSamples(0.001, 16000)           // 1 s
	capture := &fakeCapture{chunks: []audioChunk{
		{samples: speech, at: time.Unix(0, 0).Add(480 * time.Millisecond)},
		{samples: silence, at: time.Unix(0, 0).Add(1480 * time.Millisecond)},
	}}
	eng := &fakeEngine{langs: []string{"ru"}, text: "done"}
	s, _ := newTestRecognizer(t, capture, eng, nil)

	text, err := s.Start(context.Background(), models.DefaultModel, 1, "", "ru", nil)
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
		text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru", nil)
		resultCh <- result{text: text, err: err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not start")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.1, vadFrameSamples),
		at:      time.Unix(0, 0).Add(32 * time.Millisecond),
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
		text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru", nil)
		resultCh <- result{text: text, err: err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not start")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.006, vadFrameSamples),
		at:      time.Unix(0, 0).Add(32 * time.Millisecond),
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
	_, err := s.Start(context.Background(), models.DefaultModel, 5, "", "ru", nil)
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
	if _, err := s.Start(context.Background(), "missing", 5, "", "ru", nil); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("missing model err = %v", err)
	}
	if _, err := s.Start(context.Background(), models.DefaultModel, -1, "", "ru", nil); err == nil || !contains(err.Error(), "wait") {
		t.Fatalf("negative wait err = %v", err)
	}
}

func TestStartPreCanceledContext(t *testing.T) {
	capture := &fakeCapture{}
	eng := &fakeEngine{langs: []string{"ru"}}
	s, _ := newTestRecognizer(t, capture, eng, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Start(ctx, models.DefaultModel, 5, "", "ru", nil); !errors.Is(err, context.Canceled) {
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
	text, err := s.Start(ctx, models.DefaultModel, 5, "", "ru", nil)
	if err != nil || text != "" {
		t.Fatalf("Start = (%q, %v), want empty nil", text, err)
	}
}

func TestStartStreamEmitsSegmentsWhileRecording(t *testing.T) {
	started := make(chan struct{})
	capture := &fakeCapture{startedCh: started}
	stream := &fakeStream{
		lang: "ru",
		pushBatches: [][][]tinyasr.Segment{
			[][]tinyasr.Segment{[]tinyasr.Segment{{Text: " раз "}, {Text: "два"}}},
			[][]tinyasr.Segment{[]tinyasr.Segment{{Text: "три"}}},
		},
	}
	eng := &fakeEngine{langs: []string{"ru"}, text: "unused"}
	eng.streamFactory = func(string) (tinyasr.SegmentStream, error) { return stream, nil }
	s, _ := newTestRecognizer(t, capture, eng, nil)

	sinkCh := make(chan string, 4)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		text, err := s.StartStream(ctx, models.DefaultModel, 1, "", "ru", func(text string) error {
			sinkCh <- text
			return nil
		}, nil)
		resultCh <- result{text, err}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not start")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.5, 4*vadFrameSamples), // 128 ms
		at:      time.Unix(0, 0).Add(128 * time.Millisecond),
	})
	select {
	case text := <-sinkCh:
		if text != "раз два" {
			t.Fatalf("first streamed segment = %q, want раз два", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first segment was not streamed while recording")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.5, 4*vadFrameSamples), // 128 ms
		at:      time.Unix(0, 0).Add(256 * time.Millisecond),
	})
	select {
	case text := <-sinkCh:
		if text != "три" {
			t.Fatalf("second streamed segment = %q, want три", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second segment was not streamed while recording")
	}
	capture.send(audioChunk{
		samples: constantSamples(0.001, 16000), // 1 s
		at:      time.Unix(0, 0).Add(1256 * time.Millisecond),
	})

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("StartStream error = %v", res.err)
		}
		if res.text != "раз два три" {
			t.Fatalf("StartStream text = %q, want раз два три", res.text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StartStream did not finish")
	}
	if got := eng.streamLanguages(); len(got) != 1 || got[0] != "ru" {
		t.Fatalf("stream languages = %v, want [ru]", got)
	}
	stream.mu.Lock()
	finished, freed := stream.finished, stream.freed
	stream.mu.Unlock()
	if !finished || !freed {
		t.Fatalf("stream finished=%v freed=%v", finished, freed)
	}
	if !eng.freed {
		t.Fatal("engine was not freed")
	}
	startedState, stopped, stopCalls := capture.state()
	if !startedState || !stopped || stopCalls != 1 {
		t.Fatalf("capture started=%v stopped=%v stopCalls=%d", startedState, stopped, stopCalls)
	}
}

func TestStartStreamAutoDetectsLanguage(t *testing.T) {
	capture := &fakeCapture{startedCh: make(chan struct{})}
	stream := &fakeStream{
		pushBatches: [][][]tinyasr.Segment{
			[][]tinyasr.Segment{[]tinyasr.Segment{{Text: "hello"}}},
		},
	}
	eng := &fakeEngine{langs: []string{"ru", "en"}}
	eng.streamFactory = func(string) (tinyasr.SegmentStream, error) { return stream, nil }
	lid := &fakeLID{language: "en"}
	s, _ := newTestRecognizer(t, capture, eng, lid)
	s.maxDuration = 3 * time.Second

	var segments []string
	var mu sync.Mutex
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	go func() {
		<-capture.startedCh
		capture.send(audioChunk{
			samples: constantSamples(0.5, sampleRate),
			at:      time.Unix(0, 0).Add(time.Second),
		})
		capture.send(audioChunk{
			samples: constantSamples(0.5, sampleRate),
			at:      time.Unix(0, 0).Add(2 * time.Second),
		})
		capture.send(audioChunk{
			samples: constantSamples(0.001, sampleRate),
			at:      time.Unix(0, 0).Add(3 * time.Second),
		})
	}()

	text, err := s.StartStream(ctx, models.DefaultModel, 1, "", "auto", func(text string) error {
		mu.Lock()
		defer mu.Unlock()
		segments = append(segments, text)
		return nil
	}, nil)
	if err != nil {
		t.Fatalf("StartStream error = %v", err)
	}
	if text != "hello" {
		t.Fatalf("StartStream text = %q, want hello", text)
	}
	mu.Lock()
	gotSegments := append([]string(nil), segments...)
	mu.Unlock()
	if len(gotSegments) != 1 || gotSegments[0] != "hello" {
		t.Fatalf("streamed segments = %v, want [hello]", gotSegments)
	}
	if got := eng.streamLanguages(); len(got) != 1 || got[0] != "en" {
		t.Fatalf("stream languages = %v, want [en]", got)
	}
	if len(lid.candidates) != 2 || !lid.freed {
		t.Fatalf("LID candidates=%v freed=%v", lid.candidates, lid.freed)
	}
	sizes := stream.pushSizes()
	if len(sizes) < 2 || sizes[0] != 2*sampleRate {
		t.Fatalf("stream push sizes = %v, want first push of 2 s audio", sizes)
	}
}

func TestStartStreamErrors(t *testing.T) {
	t.Run("sink error", func(t *testing.T) {
		capture := &fakeCapture{chunks: []audioChunk{{
			samples: constantSamples(0.5, 800),
			at:      time.Unix(0, 0).Add(50 * time.Millisecond),
		}}}
		stream := &fakeStream{pushBatches: [][][]tinyasr.Segment{[][]tinyasr.Segment{[]tinyasr.Segment{{Text: "boom"}}}}}
		eng := &fakeEngine{langs: []string{"ru"}}
		eng.streamFactory = func(string) (tinyasr.SegmentStream, error) { return stream, nil }
		s, _ := newTestRecognizer(t, capture, eng, nil)
		s.maxDuration = 50 * time.Millisecond
		_, err := s.StartStream(context.Background(), models.DefaultModel, 1, "", "ru", func(string) error {
			return errors.New("write failed")
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "write failed") {
			t.Fatalf("err = %v, want write failed", err)
		}
		if !eng.freed {
			t.Fatal("engine was not freed")
		}
	})

	t.Run("stream next error", func(t *testing.T) {
		capture := &fakeCapture{chunks: []audioChunk{{
			samples: constantSamples(0.5, 800),
			at:      time.Unix(0, 0).Add(50 * time.Millisecond),
		}}}
		stream := &fakeStream{nextErr: errors.New("decode failed")}
		eng := &fakeEngine{langs: []string{"ru"}}
		eng.streamFactory = func(string) (tinyasr.SegmentStream, error) { return stream, nil }
		s, _ := newTestRecognizer(t, capture, eng, nil)
		s.maxDuration = 50 * time.Millisecond
		_, err := s.StartStream(context.Background(), models.DefaultModel, 1, "", "ru", func(string) error { return nil }, nil)
		if err == nil || !strings.Contains(err.Error(), "decode failed") {
			t.Fatalf("err = %v, want decode failed", err)
		}
		if !eng.freed {
			t.Fatal("engine was not freed")
		}
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
