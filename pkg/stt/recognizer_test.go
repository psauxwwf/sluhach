package stt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"sluhach/pkg/transcribe"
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
				if got[i] < -1 || got[i] >= 1 {
					t.Fatalf("sample %d = %v out of [-1, 1)", i, got[i])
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

type fakeSession struct {
	mu        sync.Mutex
	texts     []string
	err       error
	calls     [][]float32
	languages []string
	next      int
	freed     bool
}

func (f *fakeSession) TranscribeWithLanguage(samples []float32, language string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]float32(nil), samples...))
	f.languages = append(f.languages, language)
	if f.err != nil {
		return "", f.err
	}
	if len(f.texts) == 0 {
		return "", nil
	}
	idx := f.next
	if idx >= len(f.texts) {
		idx = len(f.texts) - 1
	}
	f.next++
	return f.texts[idx], nil
}

func (f *fakeSession) Free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.freed = true
}

func (f *fakeSession) callSizes() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	sizes := make([]int, len(f.calls))
	for i, call := range f.calls {
		sizes[i] = len(call)
	}
	return sizes
}

func (f *fakeSession) callLanguages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.languages...)
}

func newTestRecognizer(
	capture *fakeCapture,
	caps transcribe.Capabilities,
	session transcriptionSession,
) (*Recognizer, *int) {
	s := NewWithBackend("", "")
	s.newCapture = func(input string) audioCapture {
		capture.input = input
		return capture
	}
	s.capabilities = func(*transcribe.Model) (transcribe.Capabilities, error) {
		return caps, nil
	}
	created := new(int)
	s.newSession = func(*transcribe.Model) (transcriptionSession, error) {
		*created++
		if session == nil {
			return nil, errors.New("unexpected session creation")
		}
		return session, nil
	}
	return s, created
}

func TestRecognizeWithInputSelectsDevice(t *testing.T) {
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: constantSamples(0.5, 800),
		at:      time.Unix(0, 0).Add(50 * time.Millisecond),
	}}}
	s, _ := newTestRecognizer(capture, transcribe.Capabilities{}, &fakeSession{texts: []string{"hello"}})
	s.maxDuration = 50 * time.Millisecond

	text, err := s.RecognizeWithInput(context.Background(), &transcribe.Model{}, 5, "Starship/Matisse")
	if err != nil {
		t.Fatalf("RecognizeWithInput error = %v", err)
	}
	if text != "hello" {
		t.Fatalf("text = %q, want hello", text)
	}
	if capture.input != "Starship/Matisse" {
		t.Fatalf("capture input = %q, want Starship/Matisse", capture.input)
	}
}

func TestRecognizeLanguageSelection(t *testing.T) {
	tests := []struct {
		name     string
		caps     transcribe.Capabilities
		language string
		want     string
	}{
		{
			name:     "supported language passes hint",
			caps:     transcribe.Capabilities{Languages: []string{"en", "ru"}},
			language: "ru",
			want:     "ru",
		},
		{
			name:     "region hint uses supported base language",
			caps:     transcribe.Capabilities{Languages: []string{"en", "ru"}},
			language: "ru-RU",
			want:     "ru-ru",
		},
		{
			name:     "unsupported language falls back to auto",
			caps:     transcribe.Capabilities{Languages: []string{"en"}},
			language: "ru",
			want:     "",
		},
		{
			name:     "auto clears hint",
			caps:     transcribe.Capabilities{Languages: []string{"en", "ru"}},
			language: "auto",
			want:     "",
		},
		{
			name:     "empty clears hint",
			caps:     transcribe.Capabilities{Languages: []string{"en", "ru"}},
			language: "  ",
			want:     "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := &fakeCapture{chunks: []audioChunk{{
				samples: constantSamples(0.5, 800),
				at:      time.Unix(0, 0).Add(50 * time.Millisecond),
			}}}
			session := &fakeSession{texts: []string{"hello"}}
			s, _ := newTestRecognizer(capture, tt.caps, session)
			s.maxDuration = 50 * time.Millisecond

			if _, err := s.RecognizeWithOptions(context.Background(), &transcribe.Model{}, RecognizeOptions{
				Wait:     5,
				Language: tt.language,
			}); err != nil {
				t.Fatalf("RecognizeWithOptions error = %v", err)
			}
			got := session.callLanguages()
			if len(got) != 1 || got[0] != tt.want {
				t.Fatalf("transcription languages = %v, want [%q]", got, tt.want)
			}
		})
	}
}

func TestRecognizeShortAudioTranscribes(t *testing.T) {
	short := constantSamples(0.5, 800) // 50 ms of speech
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: short,
		at:      time.Unix(0, 0).Add(50 * time.Millisecond),
	}}}
	session := &fakeSession{texts: []string{"  hello world \n"}}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, session)
	s.maxDuration = 50 * time.Millisecond

	text, err := s.Recognize(context.Background(), &transcribe.Model{}, 5)
	if err != nil {
		t.Fatalf("Recognize error = %v", err)
	}
	if text != "hello world" {
		t.Fatalf("Recognize text = %q, want %q", text, "hello world")
	}
	if *created != 1 {
		t.Fatalf("sessions created = %d, want 1", *created)
	}
	sizes := session.callSizes()
	if len(sizes) != 1 || sizes[0] != len(short) {
		t.Fatalf("session call sizes = %v, want [%d]", sizes, len(short))
	}
	if !session.freed {
		t.Fatal("session was not freed")
	}
	started, stopped, stopCalls := capture.state()
	if !started || !stopped || stopCalls != 1 {
		t.Fatalf("capture state started=%v stopped=%v stopCalls=%d", started, stopped, stopCalls)
	}
}

func TestRecognizeWhisperTrimsLeadingAndTrailingSilence(t *testing.T) {
	speech := constantSamples(0.5, sampleRate/10) // 100 ms
	silence := constantSamples(0.001, sampleRate) // 1 s
	samples := append(append(append([]float32(nil), silence...), speech...), silence...)

	session := &fakeSession{texts: []string{"hello"}}
	s, _ := newTestRecognizer(&fakeCapture{}, transcribe.Capabilities{}, session)
	s.architecture = func(*transcribe.Model) string { return "whisper" }

	text, err := s.transcribe(context.Background(), &transcribe.Model{}, samples, transcribe.Capabilities{}, "")
	if err != nil {
		t.Fatalf("transcribe error = %v", err)
	}
	if text != "hello" {
		t.Fatalf("transcribe text = %q, want %q", text, "hello")
	}
	wantLen := len(speech) + 2*samplesForDuration(defaultPhraseMargin)
	sizes := session.callSizes()
	if len(sizes) != 1 || sizes[0] != wantLen {
		t.Fatalf("session call sizes = %v, want [%d]", sizes, wantLen)
	}
}

func TestRecognizeSilenceReturnsEmptyWithoutTranscribing(t *testing.T) {
	silence := constantSamples(0.001, sampleRate/10) // 100 ms
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: silence,
		at:      time.Unix(0, 0).Add(100 * time.Millisecond),
	}}}
	session := &fakeSession{texts: []string{"hallucination"}}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, session)
	s.maxDuration = 100 * time.Millisecond

	text, err := s.Recognize(context.Background(), &transcribe.Model{}, 5)
	if err != nil {
		t.Fatalf("Recognize error = %v", err)
	}
	if text != "" {
		t.Fatalf("Recognize text = %q, want empty", text)
	}
	if *created != 0 {
		t.Fatalf("sessions created = %d, want 0", *created)
	}
	if len(session.calls) != 0 {
		t.Fatalf("Transcribe calls = %d, want 0", len(session.calls))
	}
}

func TestFinishEmptyRecordingReturnsEmptyWithoutTranscribing(t *testing.T) {
	session := &fakeSession{texts: []string{"hallucination"}}
	s, created := newTestRecognizer(&fakeCapture{}, transcribe.Capabilities{}, session)

	text, err := s.finish(context.Background(), &transcribe.Model{}, recording{speech: true}, transcribe.Capabilities{}, "")
	if err != nil {
		t.Fatalf("finish error = %v", err)
	}
	if text != "" {
		t.Fatalf("finish text = %q, want empty", text)
	}
	if *created != 0 {
		t.Fatalf("sessions created = %d, want 0", *created)
	}
}

func TestRecognizeStopsAfterWaitSilence(t *testing.T) {
	speech := constantSamples(0.5, 800)      // 50 ms
	silence := constantSamples(0.001, 16000) // 1 s
	capture := &fakeCapture{chunks: []audioChunk{
		{samples: speech, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
		{samples: silence, at: time.Unix(0, 0).Add(1050 * time.Millisecond)},
	}}
	session := &fakeSession{texts: []string{"done"}}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, session)

	text, err := s.Recognize(context.Background(), &transcribe.Model{}, 1)
	if err != nil {
		t.Fatalf("Recognize error = %v", err)
	}
	if text != "done" {
		t.Fatalf("Recognize text = %q, want %q", text, "done")
	}
	if *created != 1 {
		t.Fatalf("sessions created = %d, want 1", *created)
	}
	sizes := session.callSizes()
	if len(sizes) != 1 || sizes[0] != len(speech)+len(silence) {
		t.Fatalf("session call sizes = %v, want [%d]", sizes, len(speech)+len(silence))
	}
}

func TestRecognizeChunking(t *testing.T) {
	samples := constantSamples(0.1, 40000) // 2.5 s
	capture := &fakeCapture{chunks: []audioChunk{{
		samples: samples,
		at:      time.Unix(0, 0).Add(2500 * time.Millisecond),
	}}}
	session := &fakeSession{texts: []string{"  one ", "two", " three\n"}}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{MaxAudioMillis: 1000}, session)
	s.maxDuration = 2500 * time.Millisecond

	text, err := s.Recognize(context.Background(), &transcribe.Model{}, 5)
	if err != nil {
		t.Fatalf("Recognize error = %v", err)
	}
	if text != "one two three" {
		t.Fatalf("Recognize text = %q, want %q", text, "one two three")
	}
	if *created != 1 {
		t.Fatalf("sessions created = %d, want 1", *created)
	}
	sizes := session.callSizes()
	wantSizes := []int{16000, 16000, 8000}
	if len(sizes) != len(wantSizes) {
		t.Fatalf("session call sizes = %v, want %v", sizes, wantSizes)
	}
	for i := range wantSizes {
		if sizes[i] != wantSizes[i] {
			t.Fatalf("session call sizes = %v, want %v", sizes, wantSizes)
		}
	}
	if !session.freed {
		t.Fatal("session was not freed")
	}
}

func TestSplitAudio(t *testing.T) {
	samples := make([]float32, 40)
	for i := range samples {
		samples[i] = float32(i)
	}
	multiple := make([]float32, 32)
	for i := range multiple {
		multiple[i] = float32(i)
	}
	tests := []struct {
		name       string
		samples    []float32
		maxAudioMS int64
		wantSizes  []int
	}{
		{name: "empty", samples: nil, maxAudioMS: 1000, wantSizes: nil},
		{name: "no limit", samples: samples, maxAudioMS: 0, wantSizes: []int{40}},
		{name: "negative limit", samples: samples, maxAudioMS: -1, wantSizes: []int{40}},
		{name: "fits one chunk", samples: samples, maxAudioMS: 3, wantSizes: []int{40}},
		{name: "exact multiple", samples: multiple, maxAudioMS: 1, wantSizes: []int{16, 16}},
		{name: "remainder", samples: samples, maxAudioMS: 1, wantSizes: []int{16, 16, 8}},
		{name: "fractional limit", samples: samples, maxAudioMS: 2, wantSizes: []int{32, 8}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts := splitAudio(tt.samples, tt.maxAudioMS)
			if len(parts) != len(tt.wantSizes) {
				t.Fatalf("got %d parts, want %d", len(parts), len(tt.wantSizes))
			}
			total := 0
			for i, part := range parts {
				if len(part) != tt.wantSizes[i] {
					t.Fatalf("part %d size = %d, want %d", i, len(part), tt.wantSizes[i])
				}
				for j, sample := range part {
					if sample != tt.samples[total+j] {
						t.Fatalf("part %d sample %d = %v, want %v", i, j, sample, tt.samples[total+j])
					}
				}
				total += len(part)
			}
			if total != len(tt.samples) {
				t.Fatalf("total samples = %d, want %d", total, len(tt.samples))
			}
		})
	}
}

func TestRecognizeContextCanceledDuringRecording(t *testing.T) {
	started := make(chan struct{})
	capture := &fakeCapture{startedCh: started}
	session := &fakeSession{texts: []string{"unused"}}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, session)

	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		text, err := s.Recognize(ctx, &transcribe.Model{}, 5)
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
		t.Fatalf("Recognize error = %v, want context.Canceled", res.err)
	}
	if res.text != "" {
		t.Fatalf("Recognize text = %q, want empty on cancellation", res.text)
	}
	if *created != 0 {
		t.Fatalf("sessions created = %d, want 0", *created)
	}
	_, stopped, stopCalls := capture.state()
	if !stopped || stopCalls != 1 {
		t.Fatalf("capture stopped=%v stopCalls=%d, want stopped with 1 stop call", stopped, stopCalls)
	}
}

func TestRecognizeStopRequestedDuringRecordingTranscribes(t *testing.T) {
	tests := []struct {
		name      string
		amplitude float32
	}{
		{name: "speech above threshold", amplitude: 0.1},
		{name: "quiet speech below threshold", amplitude: 0.006},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{})
			capture := &fakeCapture{startedCh: started}
			session := &fakeSession{texts: []string{"stopped early"}}
			s, created := newTestRecognizer(capture, transcribe.Capabilities{}, session)

			ctx, cancel := context.WithCancelCause(context.Background())
			type result struct {
				text string
				err  error
			}
			resultCh := make(chan result, 1)
			go func() {
				text, err := s.Recognize(ctx, &transcribe.Model{}, 5)
				resultCh <- result{text: text, err: err}
			}()

			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("capture did not start")
			}
			capture.send(audioChunk{
				samples: constantSamples(tt.amplitude, silenceWindowSamples),
				at:      time.Unix(0, 0).Add(20 * time.Millisecond),
			})
			cancel(ErrStopRequested)

			res := <-resultCh
			if res.err != nil {
				t.Fatalf("Recognize error = %v", res.err)
			}
			if res.text != "stopped early" {
				t.Fatalf("Recognize text = %q, want %q", res.text, "stopped early")
			}
			if *created != 1 {
				t.Fatalf("sessions created = %d, want 1", *created)
			}
			_, stopped, stopCalls := capture.state()
			if !stopped || stopCalls != 1 {
				t.Fatalf("capture stopped=%v stopCalls=%d, want stopped with 1 stop call", stopped, stopCalls)
			}
		})
	}
}

func TestRecognizeStopRequestedBeforeRecording(t *testing.T) {
	capture := &fakeCapture{}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, &fakeSession{})
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrStopRequested)

	text, err := s.Recognize(ctx, &transcribe.Model{}, 5)
	if err != nil {
		t.Fatalf("Recognize error = %v", err)
	}
	if text != "" {
		t.Fatalf("Recognize text = %q, want empty", text)
	}
	started, stopped, _ := capture.state()
	if started || stopped {
		t.Fatalf("capture started=%v stopped=%v, want untouched", started, stopped)
	}
	if *created != 0 {
		t.Fatalf("sessions created = %d, want 0", *created)
	}
}

func TestRecognizePreCanceledContext(t *testing.T) {
	capture := &fakeCapture{}
	s, _ := newTestRecognizer(capture, transcribe.Capabilities{}, &fakeSession{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.Recognize(ctx, &transcribe.Model{}, 5)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Recognize error = %v, want context.Canceled", err)
	}
	started, stopped, _ := capture.state()
	if started || stopped {
		t.Fatalf("capture started=%v stopped=%v, want untouched", started, stopped)
	}
}

func TestRecognizeCaptureStartError(t *testing.T) {
	capture := &fakeCapture{startErr: errors.New("no microphone")}
	s, created := newTestRecognizer(capture, transcribe.Capabilities{}, &fakeSession{})

	_, err := s.Recognize(context.Background(), &transcribe.Model{}, 5)
	if err == nil || !contains(err.Error(), "start audio capture") || !contains(err.Error(), "no microphone") {
		t.Fatalf("Recognize error = %v, want start audio capture context", err)
	}
	if *created != 0 {
		t.Fatalf("sessions created = %d, want 0", *created)
	}
	_, stopped, stopCalls := capture.state()
	if !stopped || stopCalls != 1 {
		t.Fatalf("capture stopped=%v stopCalls=%d, want cleanup stop", stopped, stopCalls)
	}
}

func TestNewWithBackendDefaultsToAuto(t *testing.T) {
	s := NewWithBackend("", "")
	if s.backend != transcribe.BackendAuto {
		t.Fatalf("backend = %q, want auto", s.backend)
	}
}

func TestLoadModelInitializesBackend(t *testing.T) {
	modelDir := t.TempDir()
	modelPath := filepath.Join(modelDir, "custom.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewWithBackend(modelDir, transcribe.BackendVulkan)
	var (
		initBackend transcribe.Backend
		loadedPath  string
	)
	s.initBackend = func(b transcribe.Backend) error {
		initBackend = b
		return nil
	}
	s.loadNativeModel = func(path string) (*transcribe.Model, error) {
		loadedPath = path
		return &transcribe.Model{}, nil
	}
	model, err := s.LoadModel("custom")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	if model == nil {
		t.Fatal("LoadModel returned nil model")
	}
	if initBackend != transcribe.BackendVulkan {
		t.Fatalf("initBackend = %q, want vulkan", initBackend)
	}
	if loadedPath != modelPath {
		t.Fatalf("loadedPath = %q, want %q", loadedPath, modelPath)
	}
}

func TestLoadModelInitBackendError(t *testing.T) {
	modelDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modelDir, "custom.gguf"), []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewWithBackend(modelDir, transcribe.BackendCPU)
	s.initBackend = func(transcribe.Backend) error {
		return errors.New("backend already initialized as \"cpu\"")
	}
	loaded := false
	s.loadNativeModel = func(string) (*transcribe.Model, error) {
		loaded = true
		return &transcribe.Model{}, nil
	}
	if _, err := s.LoadModel("custom"); err == nil || !contains(err.Error(), "init transcribe backend") {
		t.Fatalf("LoadModel error = %v, want init transcribe backend context", err)
	}
	if loaded {
		t.Fatal("native model loaded despite backend init failure")
	}
}

func TestLoadModelBackendOverride(t *testing.T) {
	modelDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modelDir, "custom.gguf"), []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewWithBackend(modelDir, transcribe.BackendCPU)
	var initBackend transcribe.Backend
	s.initBackend = func(b transcribe.Backend) error {
		initBackend = b
		return nil
	}
	s.loadNativeModel = func(string) (*transcribe.Model, error) {
		return &transcribe.Model{}, nil
	}
	if _, err := s.loadModel("custom", transcribe.BackendVulkan); err != nil {
		t.Fatalf("loadModel: %v", err)
	}
	if initBackend != transcribe.BackendVulkan {
		t.Fatalf("initBackend = %q, want vulkan", initBackend)
	}
}
