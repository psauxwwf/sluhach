// Package engine keeps speech recognition models loaded in memory.
package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"sluhach/pkg/stt"
	"sluhach/pkg/transcribe"
)

// Engine owns the currently loaded model and serializes access to it.
type Engine struct {
	recognizer *stt.Recognizer

	mu    sync.RWMutex
	name  string
	model *transcribe.Model
}

// New returns an engine that loads models from modelDir using backend. An
// empty backend selects CPU.
func New(modelDir string, backend transcribe.Backend) *Engine {
	return &Engine{recognizer: stt.NewWithBackend(modelDir, backend)}
}

// Warm loads model into memory unless it is already loaded.
func (e *Engine) Warm(ctx context.Context, model string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.loadLocked(ctx, model)
}

func (e *Engine) loadLocked(ctx context.Context, model string) error {
	if model == "" {
		return errors.New("model name is empty")
	}
	if e.model != nil && e.name == model {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.unloadLocked()
	m, err := e.recognizer.LoadModel(model)
	if err != nil {
		return fmt.Errorf("load model %q: %w", model, err)
	}
	if err := ctx.Err(); err != nil {
		m.Free()
		return err
	}
	e.model = m
	e.name = model
	return nil
}

func (e *Engine) unloadLocked() {
	if e.model != nil {
		e.model.Free()
		e.model = nil
	}
	e.name = ""
}

// Unload frees the currently loaded model, if any.
func (e *Engine) Unload() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.unloadLocked()
}

// Loaded returns the name of the model currently in memory, or "".
func (e *Engine) Loaded() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.name
}

// Recognize records audio from input and recognizes speech using model,
// loading it first if it is not in memory. An empty input selects the system
// default input device; an empty or "auto" language selects automatic language
// handling.
func (e *Engine) Recognize(ctx context.Context, model string, wait int, input string, language string) (string, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		e.mu.RLock()
		if e.model != nil && e.name == model {
			text, err := e.recognizer.RecognizeWithOptions(ctx, e.model, stt.RecognizeOptions{
				Wait:     wait,
				Input:    input,
				Language: language,
			})
			e.mu.RUnlock()
			if err != nil {
				return "", fmt.Errorf("recognize: %w", err)
			}
			return text, nil
		}
		e.mu.RUnlock()
		if err := e.Warm(ctx, model); err != nil {
			return "", err
		}
	}
}
