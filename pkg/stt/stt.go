// Package stt records microphone audio and recognizes speech with Vosk.
package stt

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sluhach/pkg/fs"

	vosk "github.com/alphacep/vosk-api/go"
	"github.com/gordonklaus/portaudio"
)

// SpeechToText recognizes speech using models from a local model directory.
type SpeechToText struct {
	modelDir string
}

// New returns a SpeechToText that loads models from modelDir.
//
// PortAudio development headers are required:
// sudo apt-get install portaudio19-dev
// sudo dnf install portaudio-devel
func New(modelDir string) *SpeechToText {
	vosk.SetLogLevel(-1)
	return &SpeechToText{modelDir: modelDir}
}

// LoadModel loads the Vosk model stored at path relative to the model
// directory.
func (s *SpeechToText) LoadModel(name string) (*vosk.VoskModel, error) {
	path := filepath.Join(s.modelDir, name)
	if err := fs.Exists(path); err != nil {
		return nil, fmt.Errorf("find model %q: %w", name, err)
	}
	model, err := vosk.NewModel(path)
	if err != nil {
		return nil, fmt.Errorf("load model %q: %w", name, err)
	}
	return model, nil
}

// Recognize records audio from the default microphone and recognizes speech
// with model. Recording stops after wait seconds of silence or when ctx is
// canceled.
func (s *SpeechToText) Recognize(ctx context.Context, model *vosk.VoskModel, wait int) (string, error) {
	rec, err := vosk.NewRecognizer(model, 16000.0)
	if err != nil {
		return "", fmt.Errorf("create recognizer: %w", err)
	}
	defer rec.Free()

	if err := portaudio.Initialize(); err != nil {
		return "", fmt.Errorf("initialize portaudio: %w", err)
	}
	defer portaudio.Terminate()

	var (
		mu        sync.Mutex
		recErr    error
		collected []string
		lastTime  = time.Now()
	)

	stream, err := portaudio.OpenDefaultStream(1, 0, 16000, 8000, func(in []int16) {
		mu.Lock()
		defer mu.Unlock()
		if recErr != nil {
			return
		}

		data := int16ToBytes(in)
		if b := rec.AcceptWaveform(data); b > 0 {
			var result map[string]any
			if err := json.Unmarshal([]byte(rec.Result()), &result); err != nil {
				recErr = fmt.Errorf("unmarshal result: %w", err)
				return
			}
			text, ok := result["text"].(string)
			if !ok {
				recErr = fmt.Errorf("unexpected result format: no 'text' field")
				return
			}
			if text != "" {
				collected = append(collected, text)
				lastTime = time.Now()
			}
		} else {
			var partial map[string]any
			if err := json.Unmarshal([]byte(rec.PartialResult()), &partial); err != nil {
				recErr = fmt.Errorf("unmarshal partial result: %w", err)
				return
			}
			text, ok := partial["partial"].(string)
			if !ok {
				return
			}
			if text != "" {
				lastTime = time.Now()
			}
		}
	})
	if err != nil {
		return "", fmt.Errorf("open audio stream: %w", err)
	}
	defer stream.Close()

	if err := stream.Start(); err != nil {
		return "", fmt.Errorf("start audio stream: %w", err)
	}
	defer stream.Stop()

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		mu.Lock()
		errNow := recErr
		sinceLast := time.Since(lastTime)
		mu.Unlock()

		if errNow != nil {
			return "", fmt.Errorf("recognize speech: %w", errNow)
		}
		if sinceLast >= time.Duration(wait)*time.Second {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if recErr != nil {
		return "", fmt.Errorf("recognize speech: %w", recErr)
	}
	return strings.Join(collected, "\n"), nil
}

// Start loads the model name and recognizes speech using it.
func (s *SpeechToText) Start(ctx context.Context, name string, wait int) (string, error) {
	model, err := s.LoadModel(name)
	if err != nil {
		return "", err
	}
	defer model.Free()

	return s.Recognize(ctx, model, wait)
}

func int16ToBytes(input []int16) []byte {
	output := make([]byte, len(input)*2)
	for i, v := range input {
		binary.LittleEndian.PutUint16(output[i*2:], uint16(v))
	}
	return output
}
