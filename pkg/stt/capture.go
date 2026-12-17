package stt

import (
	"errors"
	"fmt"
	"time"

	"github.com/gordonklaus/portaudio"
)

const (
	// framesPerBuffer is the number of samples per PortAudio callback
	// (0.5 s at 16 kHz).
	framesPerBuffer = 8000
	// captureQueueSize bounds the number of buffered audio chunks between the
	// PortAudio callback thread and the recording loop (about 32 s).
	captureQueueSize = 64
)

// audioChunk is a block of mono 16 kHz float32 PCM. at is the capture time of
// the end of the chunk.
type audioChunk struct {
	samples []float32
	at      time.Time
}

// audioCapture is a source of 16 kHz mono float32 PCM chunks.
type audioCapture interface {
	// Start begins capture and delivers chunks to emit. emit may be called
	// from an audio callback thread and must not block for long. Stop is
	// idempotent and releases all resources.
	Start(emit func(audioChunk)) error
	// Stop stops capture and releases resources.
	Stop() error
}

// portaudioCapture captures audio from the default microphone via PortAudio.
type portaudioCapture struct {
	stream      *portaudio.Stream
	initialized bool
}

func (c *portaudioCapture) Start(emit func(audioChunk)) error {
	if err := portaudio.Initialize(); err != nil {
		return fmt.Errorf("initialize portaudio: %w", err)
	}
	c.initialized = true

	stream, err := portaudio.OpenDefaultStream(1, 0, sampleRate, framesPerBuffer, func(in []int16) {
		// Only convert and forward in the callback; no transcribe calls or
		// blocking work happen here.
		emit(audioChunk{
			samples: int16ToFloat32(in),
			at:      time.Now(),
		})
	})
	if err != nil {
		_ = c.terminate()
		return fmt.Errorf("open audio stream: %w", err)
	}
	c.stream = stream

	if err := stream.Start(); err != nil {
		_ = stream.Close()
		c.stream = nil
		_ = c.terminate()
		return fmt.Errorf("start audio stream: %w", err)
	}
	return nil
}

func (c *portaudioCapture) Stop() error {
	var errs []error
	if c.stream != nil {
		if err := c.stream.Stop(); err != nil {
			errs = append(errs, err)
		}
		if err := c.stream.Close(); err != nil {
			errs = append(errs, err)
		}
		c.stream = nil
	}
	if c.initialized {
		if err := c.terminate(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *portaudioCapture) terminate() error {
	defer func() { c.initialized = false }()
	if err := portaudio.Terminate(); err != nil {
		return fmt.Errorf("terminate portaudio: %w", err)
	}
	return nil
}

// int16ToFloat32 converts signed 16-bit PCM samples to float32 in [-1, 1].
func int16ToFloat32(in []int16) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v) / 32768.0
	}
	return out
}
