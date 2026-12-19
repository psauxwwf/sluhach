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
	// defaultPhraseSilence is the pause length that ends a phrase in live
	// recognition. It must stay below the default wait so a phrase is emitted
	// before recording stops.
	defaultPhraseSilence = 400 * time.Millisecond
	// defaultPhraseMargin keeps a short tail after the detected speech end so
	// soft endings of words are not cut away.
	defaultPhraseMargin = 150 * time.Millisecond
	// defaultMaxPhrase bounds one phrase during continuous speech so live
	// dictation emits text even when the speaker does not pause.
	defaultMaxPhrase = 3 * time.Second
	// defaultLiveSilenceThreshold is lower than the batch threshold so quiet
	// microphones (for example Bluetooth headsets in HFP mode) still produce
	// live phrases instead of waiting for the final stop.
	defaultLiveSilenceThreshold = 0.004
)

// SegmentSink receives recognized text segments during live recognition.
// Implementations must not block for a long time: recognition continues while
// the sink runs.
type SegmentSink func(text string)

// liveDetector classifies speech windows and detects phrase boundaries for
// live dictation. Leading silence never triggers a commit; a phrase is emitted
// after a short pause and recording stops after the configured wait.
type liveDetector struct {
	threshold     float32
	phraseSilence time.Duration
	maxPhrase     time.Duration
	wait          time.Duration

	hasSpeech     bool
	phraseStart   time.Time
	lastSpeechEnd time.Time
	emitted       bool
	// commitAt is the time up to which the last completed phrase is
	// committed. It is captured when the phrase ends so speech from the next
	// phrase in the same audio chunk is not cut off.
	commitAt time.Time
}

func newLiveDetector(threshold float32, wait time.Duration) *liveDetector {
	return &liveDetector{
		threshold:     threshold,
		phraseSilence: defaultPhraseSilence,
		maxPhrase:     defaultMaxPhrase,
		wait:          wait,
	}
}

// feed processes samples whose last sample was captured at now and reports
// whether the current phrase ended and whether recording should stop. Only one
// phrase end is reported until new speech is detected after it.
func (d *liveDetector) feed(samples []float32, now time.Time) (phraseEnd bool, stopRecording bool) {
	if len(samples) == 0 {
		return false, false
	}
	blockStart := now.Add(-samplesDuration(len(samples)))
	for start := 0; start < len(samples); start += silenceWindowSamples {
		end := min(start+silenceWindowSamples, len(samples))
		windowStart := blockStart.Add(samplesDuration(start))
		windowEnd := blockStart.Add(samplesDuration(end))
		if windowRMS(samples[start:end]) >= d.threshold {
			if d.emitted || !d.hasSpeech {
				d.phraseStart = windowStart
			}
			d.hasSpeech = true
			d.lastSpeechEnd = windowEnd
			d.emitted = false
			if d.maxPhrase > 0 && windowEnd.Sub(d.phraseStart) >= d.maxPhrase {
				d.emitted = true
				d.commitAt = windowEnd
				phraseEnd = true
			}
			continue
		}
		if !d.hasSpeech {
			continue
		}
		gap := windowEnd.Sub(d.lastSpeechEnd)
		if !d.emitted && gap >= d.phraseSilence {
			d.emitted = true
			d.commitAt = d.lastSpeechEnd.Add(defaultPhraseMargin)
			phraseEnd = true
		}
		if gap >= d.wait {
			return phraseEnd, true
		}
	}
	return phraseEnd, false
}

// commitTime returns the time up to which the completed phrase is complete.
func (d *liveDetector) commitTime() time.Time {
	return d.commitAt
}

// speechSinceEmit reports whether new speech was detected after the last
// emitted phrase.
func (d *liveDetector) speechSinceEmit() bool {
	return !d.emitted
}

// RecognizeLive records audio and recognizes speech incrementally: it splits
// speech into phrases at short pauses and sends each recognized phrase to sink
// as soon as it is available. Recording still stops after opts.Wait seconds of
// silence following the last phrase; the audio that has not been emitted then
// is recognized and emitted before returning.
//
// Leading silence never triggers a commit. When ctx is canceled with
// ErrStopRequested as the cause, the audio captured so far is recognized and
// emitted before returning. An empty or "auto" language lets the model detect
// or use its default language. RecognizeLive returns all emitted segments
// joined with a single space.
func (s *Recognizer) RecognizeLive(ctx context.Context, model *transcribe.Model, opts RecognizeOptions, sink SegmentSink) (string, error) {
	if model == nil {
		return "", errors.New("model is nil")
	}
	if sink == nil {
		return "", errors.New("sink is nil")
	}
	if opts.Wait < 0 {
		return "", fmt.Errorf("wait must not be negative: %d", opts.Wait)
	}
	if ctx.Err() != nil {
		return "", nil
	}
	caps, err := s.capabilities(model)
	if err != nil {
		return "", fmt.Errorf("get model capabilities: %w", err)
	}
	texts, err := s.recordLive(ctx, model, caps, opts, sink)
	if err != nil {
		return "", err
	}
	return strings.Join(texts, " "), nil
}

func (s *Recognizer) recordLive(ctx context.Context, model *transcribe.Model, caps transcribe.Capabilities, opts RecognizeOptions, sink SegmentSink) ([]string, error) {
	capture := s.newCapture(opts.Input)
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
		return nil, fmt.Errorf("start audio capture: %w", err)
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

	ld := newLiveDetector(defaultLiveSilenceThreshold, time.Duration(opts.Wait)*time.Second)
	maxSamples := samplesForDuration(s.maxDuration)

	var (
		segment  []float32
		segStart time.Time
		texts    []string
	)

	// commit sends the completed prefix of the current segment to sink and
	// keeps the remaining samples for the next phrase.
	commit := func() {
		if len(segment) == 0 {
			return
		}
		cut := max(min(int(int64(ld.commitTime().Sub(segStart))*int64(sampleRate)/int64(time.Second)), len(segment)), 0)
		if cut == 0 {
			return
		}
		text, err := s.transcribe(ctx, model, segment[:cut], caps, opts.Language)
		if err == nil {
			if text = strings.TrimSpace(text); text != "" {
				texts = append(texts, text)
				sink(text)
			}
		}
		segment = segment[cut:]
		segStart = segStart.Add(samplesDuration(cut))
	}
	// accept appends a chunk, emits a finished phrase and reports whether
	// recording should stop.
	accept := func(chunk audioChunk) bool {
		accepted := chunk.samples
		limitReached := false
		if maxSamples > 0 && len(segment)+len(accepted) >= maxSamples {
			remaining := max(maxSamples-len(segment), 0)
			if remaining < len(accepted) {
				accepted = accepted[:remaining]
			}
			limitReached = true
		}
		if len(accepted) > 0 {
			if len(segment) == 0 {
				segStart = chunk.at.Add(-samplesDuration(len(chunk.samples)))
			}
			segment = append(segment, accepted...)
			acceptedEnd := chunk.at.Add(-samplesDuration(len(chunk.samples) - len(accepted)))
			commitNow, stop := ld.feed(accepted, acceptedEnd)
			if commitNow {
				commit()
			}
			if stop {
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
		if ctx.Err() != nil {
			drain()
			break loop
		}
		select {
		case <-ctx.Done():
			drain()
			break loop
		case chunk := <-chunks:
			if accept(chunk) {
				break loop
			}
		}
	}

	if err := stop(); err != nil {
		return nil, fmt.Errorf("stop audio capture: %w", err)
	}

	// Emit the audio that has not formed a finished phrase yet.
	if ld.speechSinceEmit() && len(segment) > 0 {
		text, err := s.transcribe(ctx, model, segment, caps, opts.Language)
		if err == nil {
			if text = strings.TrimSpace(text); text != "" {
				texts = append(texts, text)
				sink(text)
			}
		}
	}

	return texts, nil
}

// StartLive is like Start but recognizes speech phrase by phrase and sends
// each finished phrase to sink as soon as it becomes available.
func (s *Recognizer) StartLive(ctx context.Context, name string, wait int, backend transcribe.Backend, input string, language string, sink SegmentSink) (string, error) {
	model, err := s.loadModel(name, backend)
	if err != nil {
		return "", err
	}
	defer model.Free()

	return s.RecognizeLive(ctx, model, RecognizeOptions{
		Wait:     wait,
		Input:    input,
		Language: language,
	}, sink)
}
