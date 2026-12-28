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

	"sluhach/pkg/models"
	"sluhach/pkg/tinyasr"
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

// engine is the subset of *tinyasr.Models used for recognition; tests replace
// it with a fake.
type engine interface {
	Languages() []string
	Transcribe(language string, samples []float32) (string, error)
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

	maxDuration      time.Duration
	silenceThreshold float32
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
		maxDuration:      defaultMaxDuration,
		silenceThreshold: defaultSilenceThreshold,
	}
}

// Start loads the model name from the model directory and recognizes speech
// from input, stopping after wait seconds of silence, after the maximum
// recording duration, or when ctx is canceled. Canceling ctx with
// ErrStopRequested as the cause stops recording immediately and still
// transcribes the audio captured so far. An empty input selects the default
// input device; an empty or "auto" language uses tinylid to choose among the
// model's languages.
func (s *Recognizer) Start(ctx context.Context, name string, wait int, input string, language string) (string, error) {
	if wait < 0 {
		return "", fmt.Errorf("wait must not be negative: %d", wait)
	}
	if err := ctx.Err(); err != nil {
		if stopRequested(ctx) {
			return "", nil
		}
		return "", err
	}
	modelPath, err := models.ModelPath(s.modelDir, name)
	if err != nil {
		return "", err
	}
	vadPath := filepath.Join(s.modelDir, models.VADFile)
	eng, err := s.loadEngine(modelPath, vadPath)
	if err != nil {
		return "", fmt.Errorf("load model %q: %w", name, err)
	}
	defer eng.Free()

	langs := eng.Languages()
	language = normalizeLanguage(language)
	explicitLang := ""
	if language != "auto" {
		explicitLang, err = matchLanguage(langs, language)
		if err != nil {
			return "", err
		}
	} else if len(langs) == 1 {
		explicitLang = langs[0]
	}
	if language == "auto" && explicitLang == "" {
		lidPath := filepath.Join(s.modelDir, models.LIDFile)
		if _, err := os.Stat(lidPath); err != nil {
			return "", fmt.Errorf("find language model %q: %w", lidPath, err)
		}
	}

	rec, err := s.record(ctx, wait, input)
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
