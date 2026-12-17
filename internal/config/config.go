// Package config loads and validates runtime configuration from the
// environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sluhach/pkg/fs"
	"sluhach/pkg/transcribe"
)

const (
	// DefaultLanguage is the default speech recognition language hint.
	DefaultLanguage = "ru"

	defaultModelDir = "~/.local/share/sluhach"
	modelDirEnv     = "SLUHACH_MODEL_DIR"
	backendEnv      = "SLUHACH_BACKEND"
	inputEnv        = "SLUHACH_INPUT"
	languageEnv     = "SLUHACH_LANGUAGE"
)

// Config holds validated runtime settings.
type Config struct {
	// SessionType is the value of XDG_SESSION_TYPE.
	SessionType string
	// ModelDir is the absolute path to the local models directory.
	ModelDir string
	// Backend is the transcribe.cpp compute backend. Defaults to auto.
	Backend transcribe.Backend
	// Input is the microphone input device index or name. Empty selects the
	// system default input device.
	Input string
	// Language is the speech recognition language hint. Defaults to "ru";
	// "auto" lets the model detect the language.
	Language string
}

// New loads the configuration from the environment, validates it and ensures
// that the models directory exists.
func New() (*Config, error) {
	cfg, err := fromEnv(os.Getenv, os.UserHomeDir)
	if err != nil {
		return nil, err
	}
	if err := fs.MkdirAll(cfg.ModelDir); err != nil {
		return nil, fmt.Errorf("create model dir %q: %w", cfg.ModelDir, err)
	}
	return &cfg, nil
}

func fromEnv(lookup func(string) string, home func() (string, error)) (Config, error) {
	sessionType := strings.TrimSpace(lookup("XDG_SESSION_TYPE"))
	if sessionType == "" {
		return Config{}, errors.New("XDG_SESSION_TYPE is not set")
	}
	modelDir := strings.TrimSpace(lookup(modelDirEnv))
	if modelDir == "" {
		modelDir = defaultModelDir
	}
	modelDir, err := expandHome(modelDir, home)
	if err != nil {
		return Config{}, fmt.Errorf("resolve model dir: %w", err)
	}
	abs, err := filepath.Abs(modelDir)
	if err != nil {
		return Config{}, fmt.Errorf("model dir %q: %w", modelDir, err)
	}
	backend := transcribe.BackendAuto
	if raw := strings.TrimSpace(lookup(backendEnv)); raw != "" {
		parsed, err := transcribe.ParseBackend(raw)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", backendEnv, err)
		}
		backend = parsed
	}
	language := strings.TrimSpace(lookup(languageEnv))
	if language == "" {
		language = DefaultLanguage
	}
	language = strings.ToLower(language)
	return Config{
		SessionType: sessionType,
		ModelDir:    abs,
		Backend:     backend,
		Input:       strings.TrimSpace(lookup(inputEnv)),
		Language:    language,
	}, nil
}

func expandHome(path string, home func() (string, error)) (string, error) {
	if !strings.HasPrefix(path, "~/") && path != "~" {
		return path, nil
	}
	dir, err := home()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	if path == "~" {
		return dir, nil
	}
	return filepath.Join(dir, path[2:]), nil
}
