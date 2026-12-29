// Package stt records microphone audio and recognizes speech with TinyASR.
package stt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tinyasr/pkg/models"
	"tinyasr/pkg/tinyasr"
)

const (
	// defaultMaxDuration caps one recording so leading silence (or a stuck
	// microphone) cannot record forever.
	defaultMaxDuration = 5 * time.Minute
)

// ErrStopRequested is a context cancellation cause that asks recognition to
// stop recording early and transcribe the audio captured so far. Unlike
// ordinary context cancellation, it is not an error.
var ErrStopRequested = errors.New("stop recording requested")

// SegmentSink receives recognized text segments as they become available
// during streaming recognition.
type SegmentSink func(text string) error

const streamAutoDetectDuration = 2 * time.Second

// engine is the subset of *tinyasr.Models used for recognition; tests replace
// it with a fake.
type engine interface {
	Languages() []string
	Transcribe(language string, samples []float32) (string, error)
	NewStream(language string) (tinyasr.SegmentStream, error)
	NewVAD() tinyasr.VADDetector
	Free()
}

// languageDetector is the subset of *tinyasr.LID used for language detection.
type languageDetector interface {
	Detect(samples []float32, candidates []string) (string, error)
	Free()
}

// Recognizer recognizes speech using TinyASR models from a local model
// directory.
type Recognizer struct {
	modelDir string

	loadEngine func(asrPath, vadPath string) (engine, error)
	loadLID    func(path, vadPath string) (languageDetector, error)
	newCapture func(input string) audioCapture

	maxDuration time.Duration
}

// recording is the audio collected during one recording session.
type recording struct {
	samples []float32
	speech  bool
}

// New returns a Recognizer that loads models from modelDir.
//
// PortAudio development headers are required:
// sudo apt-get install portaudio19-dev
// sudo dnf install portaudio-devel
func New(modelDir string) *Recognizer {
	return &Recognizer{
		modelDir: modelDir,
		loadEngine: func(asrPath, vadPath string) (engine, error) {
			return tinyasr.Load(asrPath, vadPath)
		},
		loadLID: func(path, vadPath string) (languageDetector, error) {
			return tinyasr.LoadLID(path, vadPath)
		},
		newCapture: func(input string) audioCapture {
			return &portaudioCapture{input: input}
		},
		maxDuration: defaultMaxDuration,
	}
}

// Start loads the model name from the model directory and recognizes speech
// from input, stopping after wait seconds of silence, after the maximum
// recording duration, or when ctx is canceled. Canceling ctx with
// ErrStopRequested as the cause stops recording immediately and still
// transcribes the audio captured so far. An empty input selects the default
// input device; an empty or "auto" language uses tinylid to choose among the
// model's languages.
func (s *Recognizer) Start(ctx context.Context, name string, wait int, input string, language string, ready func() error) (string, error) {
	if wait < 0 {
		return "", fmt.Errorf("wait must not be negative: %d", wait)
	}
	if err := ctx.Err(); err != nil {
		if stopRequested(ctx) {
			return "", nil
		}
		return "", err
	}
	eng, langs, explicitLang, err := s.prepare(name, language)
	if err != nil {
		return "", err
	}
	defer eng.Free()
	vad := eng.NewVAD()
	if vad == nil {
		return "", errors.New("create voice activity detector")
	}
	defer vad.Free()

	rec, err := s.recordWithSamples(ctx, wait, input, ready, vad, nil)
	if err != nil {
		return "", err
	}
	if len(rec.samples) == 0 {
		return "", nil
	}
	if !rec.speech && !stopRequested(ctx) {
		return "", nil
	}
	if explicitLang == "" {
		explicitLang, err = s.detectLanguage(rec.samples, langs)
		if err != nil {
			return "", err
		}
	}
	return s.transcribe(ctx, eng, rec.samples, explicitLang)
}

// StartStream is like Start but prints recognized segments through sink as
// they become available during recording, using TinyASR's incremental
// full-context file transcription. It returns all recognized segments joined
// with a single space. ready is called once audio capture has started; a
// non-nil error from ready stops recording and is returned.
func (s *Recognizer) StartStream(
	ctx context.Context,
	name string,
	wait int,
	input string,
	language string,
	sink SegmentSink,
	ready func() error,
) (string, error) {
	if wait < 0 {
		return "", fmt.Errorf("wait must not be negative: %d", wait)
	}
	if sink == nil {
		return "", errors.New("sink is nil")
	}
	if err := ctx.Err(); err != nil {
		if stopRequested(ctx) {
			return "", nil
		}
		return "", err
	}
	eng, langs, explicitLang, err := s.prepare(name, language)
	if err != nil {
		return "", err
	}
	defer eng.Free()
	vad := eng.NewVAD()
	if vad == nil {
		return "", errors.New("create voice activity detector")
	}
	defer vad.Free()

	var (
		stream tinyasr.SegmentStream
		lid    languageDetector
		parts  []string
	)
	defer func() {
		if stream != nil {
			stream.Free()
		}
		if lid != nil {
			lid.Free()
		}
	}()

	emit := func(segments []tinyasr.Segment) error {
		texts := make([]string, 0, len(segments))
		for _, segment := range segments {
			if text := strings.TrimSpace(segment.Text); text != "" {
				texts = append(texts, text)
			}
		}
		if len(texts) == 0 {
			return nil
		}
		text := strings.Join(texts, " ")
		parts = append(parts, text)
		return sink(text)
	}
	drain := func() error {
		if stream == nil {
			return nil
		}
		for {
			segments, ok, err := stream.Next()
			if err != nil {
				return fmt.Errorf("transcribe: %w", err)
			}
			if !ok {
				return nil
			}
			if err := emit(segments); err != nil {
				return err
			}
		}
	}
	var pending []float32
	startStream := func(lang string) error {
		st, err := eng.NewStream(lang)
		if err != nil {
			return fmt.Errorf("create transcription stream: %w", err)
		}
		stream = st
		if len(pending) > 0 {
			stream.Push(pending)
			pending = nil
		}
		return drain()
	}

	if explicitLang != "" {
		if err := startStream(explicitLang); err != nil {
			return "", err
		}
	} else {
		lid, err = s.loadLID(
			filepath.Join(s.modelDir, models.LIDFile),
			filepath.Join(s.modelDir, models.VADFile),
		)
		if err != nil {
			return "", fmt.Errorf("load language model: %w", err)
		}
	}

	speechStart := -1
	autoDetectSamples := samplesForDuration(streamAutoDetectDuration)
	onSamples := func(samples []float32, hasSpeech bool) error {
		if stream != nil {
			stream.Push(samples)
			return drain()
		}
		chunkStart := len(pending)
		pending = append(pending, samples...)
		if hasSpeech && speechStart < 0 {
			speechStart = chunkStart
		}
		if speechStart >= 0 && len(pending)-speechStart >= autoDetectSamples {
			detectStart := max(speechStart-sampleRate/2, 0)
			detected, err := lid.Detect(pending[detectStart:], langs)
			if err != nil {
				return fmt.Errorf("detect language: %w", err)
			}
			lang, err := matchLanguage(langs, detected)
			if err != nil {
				return err
			}
			return startStream(lang)
		}
		return nil
	}

	rec, err := s.recordWithSamples(ctx, wait, input, ready, vad, onSamples)
	if err != nil {
		return "", err
	}
	if len(rec.samples) == 0 {
		return "", nil
	}
	if !rec.speech && !stopRequested(ctx) {
		return "", nil
	}
	if stream == nil {
		detected, err := lid.Detect(rec.samples, langs)
		if err != nil {
			return "", fmt.Errorf("detect language: %w", err)
		}
		lang, err := matchLanguage(langs, detected)
		if err != nil {
			return "", err
		}
		if err := startStream(lang); err != nil {
			return "", err
		}
	}
	stream.Finish()
	if err := drain(); err != nil {
		return "", err
	}
	return strings.Join(parts, " "), nil
}

// prepare loads the model and resolves the recognition language. An empty
// explicit language means the language must be detected with tinylid after
// recording.
func (s *Recognizer) prepare(name, language string) (engine, []string, string, error) {
	modelPath, err := models.ModelPath(s.modelDir, name)
	if err != nil {
		return nil, nil, "", err
	}
	vadPath := filepath.Join(s.modelDir, models.VADFile)
	eng, err := s.loadEngine(modelPath, vadPath)
	if err != nil {
		return nil, nil, "", fmt.Errorf("load model %q: %w", name, err)
	}
	langs := eng.Languages()
	language = normalizeLanguage(language)
	explicitLang := ""
	if language != "auto" {
		explicitLang, err = matchLanguage(langs, language)
		if err != nil {
			eng.Free()
			return nil, nil, "", err
		}
	} else if len(langs) == 1 {
		explicitLang = langs[0]
	}
	if language == "auto" && explicitLang == "" {
		lidPath := filepath.Join(s.modelDir, models.LIDFile)
		if _, err := os.Stat(lidPath); err != nil {
			eng.Free()
			return nil, nil, "", fmt.Errorf("find language model %q: %w", lidPath, err)
		}
	}
	return eng, langs, explicitLang, nil
}

func (s *Recognizer) detectLanguage(samples []float32, langs []string) (string, error) {
	lid, err := s.loadLID(filepath.Join(s.modelDir, models.LIDFile), filepath.Join(s.modelDir, models.VADFile))
	if err != nil {
		return "", fmt.Errorf("load language model: %w", err)
	}
	defer lid.Free()
	language, err := lid.Detect(samples, langs)
	if err != nil {
		return "", fmt.Errorf("detect language: %w", err)
	}
	return matchLanguage(langs, language)
}

// normalizeLanguage trims and normalizes a language hint. Empty selects auto.
func normalizeLanguage(language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	if language == "" {
		return "auto"
	}
	return language
}

func matchLanguage(langs []string, language string) (string, error) {
	language = strings.ToLower(strings.TrimSpace(language))
	if language == "" || language == "auto" {
		return "", errors.New("language must not be auto or empty")
	}
	for _, supported := range langs {
		if strings.EqualFold(supported, language) {
			return supported, nil
		}
	}
	return "", fmt.Errorf("model does not support language %q (supported: %s)", language, strings.Join(langs, ", "))
}

func (s *Recognizer) recordWithSamples(
	ctx context.Context,
	wait int,
	input string,
	ready func() error,
	vad tinyasr.VADDetector,
	onSamples func(samples []float32, hasSpeech bool) error,
) (recording, error) {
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
	if ready != nil {
		if err := ready(); err != nil {
			close(done)
			_ = capture.Stop()
			return recording{}, err
		}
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

	detector := newSilenceDetector(time.Duration(wait) * time.Second)
	maxSamples := samplesForDuration(s.maxDuration)
	var (
		buffer       []float32
		vadProcessed int
		speechState  bool
		streamErr    error
	)

	// accept appends a chunk and reports whether recording should stop.
	accept := func(chunk audioChunk) (bool, error) {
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
			prevLen := len(buffer)
			buffer = append(buffer, accepted...)
			acceptedEnd := chunk.at.Add(-samplesDuration(len(chunk.samples) - len(accepted)))
			acceptedStart := acceptedEnd.Add(-samplesDuration(len(accepted)))
			stopBySilence := false
			for vadProcessed+vadFrameSamples <= len(buffer) {
				frameEnd := acceptedStart.Add(samplesDuration(vadProcessed + vadFrameSamples - prevLen))
				speechState = vad.Push(buffer[vadProcessed : vadProcessed+vadFrameSamples])
				vadProcessed += vadFrameSamples
				if detector.feed(speechState, frameEnd) {
					stopBySilence = true
					break
				}
			}
			if !stopBySilence && vadProcessed < len(buffer) && !speechState {
				stopBySilence = detector.silence(acceptedEnd)
			}
			if onSamples != nil {
				if err := onSamples(accepted, detector.hasSpeech); err != nil {
					return true, err
				}
			}
			if stopBySilence {
				return true, nil
			}
		}
		return limitReached, nil
	}
	// Keep audio already delivered by the capture callback when another
	// invocation requests an early stop.
	drain := func() {
		for {
			select {
			case chunk := <-chunks:
				stop, err := accept(chunk)
				if err != nil {
					streamErr = err
					return
				}
				if stop {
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
			stop, err := accept(chunk)
			if err != nil {
				streamErr = err
				break loop
			}
			if stop {
				break loop
			}
		}
	}

	if err := stop(); err != nil {
		return recording{}, fmt.Errorf("stop audio capture: %w", err)
	}
	if streamErr != nil {
		return recording{}, streamErr
	}
	return recording{samples: buffer, speech: detector.hasSpeech}, nil
}

func (s *Recognizer) transcribe(ctx context.Context, eng engine, samples []float32, language string) (string, error) {
	if err := ctx.Err(); err != nil && !stopRequested(ctx) {
		return "", err
	}
	text, err := eng.Transcribe(language, samples)
	if err != nil {
		return "", fmt.Errorf("transcribe: %w", err)
	}
	return strings.TrimSpace(text), nil
}

// stopRequested reports whether ctx was canceled with ErrStopRequested.
func stopRequested(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrStopRequested)
}
