// Package stt records microphone audio and recognizes speech with
// transcribe.cpp models.
package stt

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"sluhach/pkg/transcribe"
)

const (
	// defaultMaxDuration caps one recording so leading silence (or a stuck
	// microphone) cannot record forever.
	defaultMaxDuration = 5 * time.Minute
)

// ErrStopRequested is a context cancellation cause that asks Recognize to stop
// recording early and transcribe the audio captured so far. Unlike ordinary
// context cancellation, it is not an error.
var ErrStopRequested = errors.New("stop recording requested")

// transcriptionSession is the subset of *transcribe.Session used for
// recognition; tests replace it with a fake.
type transcriptionSession interface {
	TranscribeWithLanguage(samples []float32, language string) (string, error)
	Free()
}

// RecognizeOptions configures one recognition run.
type RecognizeOptions struct {
	// Wait is the number of seconds of silence after speech before recording
	// stops.
	Wait int
	// Input is the PortAudio input device index or name. Empty selects the
	// default input device.
	Input string
	// Language is the source language hint such as "ru". Empty or "auto"
	// lets the model detect or use its default language. A hint that the
	// model does not support falls back to automatic handling.
	Language string
}

// Recognizer recognizes speech using transcribe.cpp models from a local
// model directory.
type Recognizer struct {
	modelDir string
	backend  transcribe.Backend

	initBackend     func(transcribe.Backend) error
	loadNativeModel func(string) (*transcribe.Model, error)
	newCapture      func(input string) audioCapture
	newSession      func(*transcribe.Model) (transcriptionSession, error)
	capabilities    func(*transcribe.Model) (transcribe.Capabilities, error)
	architecture    func(*transcribe.Model) string

	maxDuration      time.Duration
	silenceThreshold float32
}

// recording is the audio collected during one recording session.
type recording struct {
	samples []float32
	speech  bool
}

// New returns a Recognizer that loads models from modelDir using the default
// auto backend.
//
// PortAudio development headers are required:
// sudo apt-get install portaudio19-dev
// sudo dnf install portaudio-devel
func New(modelDir string) *Recognizer {
	return NewWithBackend(modelDir, transcribe.BackendAuto)
}

// NewWithBackend returns a Recognizer that loads models from modelDir using
// the selected transcribe.cpp backend. An empty backend selects auto.
func NewWithBackend(modelDir string, backend transcribe.Backend) *Recognizer {
	if backend == "" {
		backend = transcribe.BackendAuto
	}
	return &Recognizer{
		modelDir: modelDir,
		backend:  backend,
		initBackend: func(b transcribe.Backend) error {
			return transcribe.Init(b)
		},
		loadNativeModel: transcribe.LoadModel,
		newCapture: func(input string) audioCapture {
			return &portaudioCapture{input: input}
		},
		newSession: func(model *transcribe.Model) (transcriptionSession, error) {
			session, err := transcribe.NewSession(model)
			if err != nil {
				return nil, err
			}
			return session, nil
		},
		capabilities: func(model *transcribe.Model) (transcribe.Capabilities, error) {
			return model.Capabilities()
		},
		architecture: func(model *transcribe.Model) string {
			return model.Architecture()
		},
		maxDuration:      defaultMaxDuration,
		silenceThreshold: defaultSilenceThreshold,
	}
}

// LoadModel loads the GGUF model named name from the model directory. name
// may be a model name (directory or flat .gguf file under ModelDir) or a path
// to a .gguf file or directory.
func (s *Recognizer) LoadModel(name string) (*transcribe.Model, error) {
	return s.loadModel(name, s.backend)
}

func (s *Recognizer) loadModel(name string, backend transcribe.Backend) (*transcribe.Model, error) {
	if backend == "" {
		backend = s.backend
	}
	if backend == "" {
		backend = transcribe.BackendAuto
	}
	path, err := resolveModelPath(s.modelDir, name)
	if err != nil {
		return nil, err
	}
	if err := s.initBackend(backend); err != nil {
		return nil, fmt.Errorf("init transcribe backend %q: %w", backend, err)
	}
	model, err := s.loadNativeModel(path)
	if err != nil {
		return nil, fmt.Errorf("load model %q: %w", name, err)
	}
	return model, nil
}

// Recognize records audio from the default microphone and recognizes speech
// with model. Recording stops after wait seconds of silence following detected
// speech, after the maximum recording duration, or when ctx is canceled.
// Canceling ctx with ErrStopRequested as the cause stops recording immediately
// and still transcribes the audio captured so far.
// Leading silence never triggers the silence timer. If no speech is detected
// (or the buffer is empty), Recognize returns an empty string without invoking
// the transcription engine.
func (s *Recognizer) Recognize(ctx context.Context, model *transcribe.Model, wait int) (string, error) {
	return s.RecognizeWithOptions(ctx, model, RecognizeOptions{Wait: wait})
}

// RecognizeWithInput is like Recognize but captures audio from input, which is
// a PortAudio input device index or name. An empty input selects the default
// input device.
func (s *Recognizer) RecognizeWithInput(ctx context.Context, model *transcribe.Model, wait int, input string) (string, error) {
	return s.RecognizeWithOptions(ctx, model, RecognizeOptions{Wait: wait, Input: input})
}

// RecognizeWithOptions records audio and recognizes speech using the given
// options. An empty input selects the default input device and an empty or
// "auto" language lets the model detect or use its default language.
func (s *Recognizer) RecognizeWithOptions(ctx context.Context, model *transcribe.Model, opts RecognizeOptions) (string, error) {
	if model == nil {
		return "", errors.New("model is nil")
	}
	if opts.Wait < 0 {
		return "", fmt.Errorf("wait must not be negative: %d", opts.Wait)
	}
	if err := ctx.Err(); err != nil {
		if stopRequested(ctx) {
			return "", nil
		}
		return "", err
	}
	caps, err := s.capabilities(model)
	if err != nil {
		return "", fmt.Errorf("get model capabilities: %w", err)
	}
	rec, err := s.record(ctx, opts.Wait, opts.Input)
	if err != nil {
		return "", err
	}
	return s.finish(ctx, model, rec, caps, opts.Language)
}

func (s *Recognizer) finish(
	ctx context.Context,
	model *transcribe.Model,
	rec recording,
	caps transcribe.Capabilities,
	language string,
) (string, error) {
	// Whisper hallucinates on silence, so skip the engine when nothing was
	// recorded or no speech was detected. When recording is stopped
	// explicitly (for example with Ctrl+C), still transcribe captured audio:
	// quiet microphones may fall below the speech detector threshold.
	if len(rec.samples) == 0 {
		return "", nil
	}
	if !rec.speech && !stopRequested(ctx) {
		return "", nil
	}
	return s.transcribe(ctx, model, rec.samples, caps, language)
}

func (s *Recognizer) record(ctx context.Context, wait int, input string) (recording, error) {
	capture := s.newCapture(input)
	chunks := make(chan audioChunk, captureQueueSize)
	done := make(chan struct{})

	emit := func(chunk audioChunk) {
		select {
		case chunks <- chunk:
		case <-done:
		}
	}

	if err := capture.Start(emit); err != nil {
		close(done)
		_ = capture.Stop()
		return recording{}, fmt.Errorf("start audio capture: %w", err)
	}

	var stopOnce sync.Once
	stop := func() error {
		var err error
		stopOnce.Do(func() {
			close(done)
			err = capture.Stop()
		})
		return err
	}
	defer func() { _ = stop() }()

	detector := newSilenceDetector(s.silenceThreshold, time.Duration(wait)*time.Second)
	maxSamples := samplesForDuration(s.maxDuration)
	var buffer []float32

	// accept appends a chunk and reports whether recording should stop.
	accept := func(chunk audioChunk) bool {
		accepted := chunk.samples
		limitReached := false
		if maxSamples > 0 && len(buffer)+len(accepted) >= maxSamples {
			remaining := max(maxSamples-len(buffer), 0)
			if remaining < len(accepted) {
				accepted = accepted[:remaining]
			}
			limitReached = true
		}
		if len(accepted) > 0 {
			buffer = append(buffer, accepted...)
			acceptedEnd := chunk.at.Add(-samplesDuration(len(chunk.samples) - len(accepted)))
			if detector.feed(accepted, acceptedEnd) {
				return true
			}
		}
		return limitReached
	}
	// Keep audio already delivered by the capture callback when another
	// invocation requests an early stop.
	drain := func() {
		for {
			select {
			case chunk := <-chunks:
				if accept(chunk) {
					return
				}
			default:
				return
			}
		}
	}

loop:
	for {
		if err := ctx.Err(); err != nil {
			if stopRequested(ctx) {
				drain()
				break loop
			}
			return recording{}, err
		}
		select {
		case <-ctx.Done():
			if stopRequested(ctx) {
				drain()
				break loop
			}
			return recording{}, ctx.Err()
		case chunk := <-chunks:
			if accept(chunk) {
				break loop
			}
		}
	}

	if err := stop(); err != nil {
		return recording{}, fmt.Errorf("stop audio capture: %w", err)
	}
	return recording{samples: buffer, speech: detector.hasSpeech}, nil
}

func (s *Recognizer) transcribe(
	ctx context.Context,
	model *transcribe.Model,
	samples []float32,
	caps transcribe.Capabilities,
	language string,
) (string, error) {
	if err := ctx.Err(); err != nil && !stopRequested(ctx) {
		return "", err
	}
	// Whisper tends to hallucinate subtitle credits on long silence, so cut
	// leading and trailing silence around the speech before decoding.
	if s.architecture != nil && s.architecture(model) == "whisper" {
		samples = trimSilence(samples, defaultLiveSilenceThreshold, 0.05, samplesForDuration(defaultPhraseMargin))
		if len(samples) == 0 {
			return "", nil
		}
	}
	parts := splitAudio(samples, caps.MaxAudioMillis)
	session, err := s.newSession(model)
	if err != nil {
		return "", fmt.Errorf("create transcription session: %w", err)
	}
	defer session.Free()

	language = supportedLanguage(caps, language)
	texts := make([]string, 0, len(parts))
	for i, part := range parts {
		if err := ctx.Err(); err != nil && !stopRequested(ctx) {
			return "", err
		}
		text, err := session.TranscribeWithLanguage(part, language)
		if err != nil {
			return "", fmt.Errorf("transcribe audio chunk %d/%d: %w", i+1, len(parts), err)
		}
		if text = strings.TrimSpace(text); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " "), nil
}

// supportedLanguage normalizes language and clears the hint when the model
// advertises languages it does not support. Empty and "auto" mean automatic
// handling.
func supportedLanguage(caps transcribe.Capabilities, language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if language == "" || language == "auto" {
		return ""
	}
	if len(caps.Languages) == 0 {
		return language
	}
	base := language
	if i := strings.IndexByte(base, '-'); i > 0 {
		base = base[:i]
	}
	for _, supported := range caps.Languages {
		if strings.EqualFold(supported, language) || strings.EqualFold(supported, base) {
			return language
		}
	}
	return ""
}

// stopRequested reports whether ctx was canceled with ErrStopRequested.
func stopRequested(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrStopRequested)
}

// splitAudio splits samples into chunks no longer than maxAudioMillis at 16 kHz.
// maxAudioMillis <= 0 means the model has no practical limit and samples is
// returned as a single chunk. Chunks do not overlap.
func splitAudio(samples []float32, maxAudioMillis int64) [][]float32 {
	if len(samples) == 0 {
		return nil
	}
	if maxAudioMillis <= 0 {
		return [][]float32{samples}
	}
	maxSamples := maxAudioMillis * int64(sampleRate) / 1000
	if maxSamples <= 0 {
		return [][]float32{samples}
	}
	if int64(len(samples)) <= maxSamples {
		return [][]float32{samples}
	}
	chunkSize := int(maxSamples)
	if int64(chunkSize) != maxSamples {
		// On 32-bit platforms a huge limit still fits in int only if the
		// audio itself fits; fall back to the whole slice.
		return [][]float32{samples}
	}
	parts := make([][]float32, 0, (len(samples)+chunkSize-1)/chunkSize)
	for start := 0; start < len(samples); start += chunkSize {
		end := min(start+chunkSize, len(samples))
		parts = append(parts, samples[start:end])
	}
	return parts
}

// Start loads the model name using backend and recognizes speech from input
// using it. An empty backend uses the backend configured on the Recognizer; an
// empty input selects the default input device; an empty or "auto" language
// selects automatic language handling.
func (s *Recognizer) Start(ctx context.Context, name string, wait int, backend transcribe.Backend, input string, language string) (string, error) {
	model, err := s.loadModel(name, backend)
	if err != nil {
		return "", err
	}
	defer model.Free()

	return s.RecognizeWithOptions(ctx, model, RecognizeOptions{
		Wait:     wait,
		Input:    input,
		Language: language,
	})
}
