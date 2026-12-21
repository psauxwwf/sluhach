// Package config loads and validates runtime configuration from a YAML file
// and optional environment overrides.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"sluhach/internal/typing"
	"sluhach/pkg/models"
	"sluhach/pkg/transcribe"
)

const (
	// DefaultLanguage is the default speech recognition language hint.
	DefaultLanguage = "ru"
	// DefaultWait is the default number of seconds of silence before
	// recording stops.
	DefaultWait = 3
	// DefaultIdleTimeout is the default time after which the service unloads
	// an idle model.
	DefaultIdleTimeout = 30 * time.Minute

	defaultConfigDir = "sluhach"
	configName       = "sluhach.yaml"

	configPathEnv  = "SLUHACH_CONFIG"
	modelDirEnv    = "SLUHACH_MODEL_DIR"
	backendEnv     = "SLUHACH_BACKEND"
	inputEnv       = "SLUHACH_INPUT"
	languageEnv    = "SLUHACH_LANGUAGE"
	modelEnv       = "SLUHACH_MODEL"
	waitEnv        = "SLUHACH_WAIT"
	idleTimeoutEnv = "SLUHACH_IDLE_TIMEOUT"
	typingEnv      = "SLUHACH_TYPING"
	clipEnv        = "SLUHACH_CLIP"
)

const defaultConfigYAML = `# sluhach configuration file.
# Missing values use the defaults shown below.

model_dir: ~/.local/share/sluhach
model: qwen3-asr-1.7b
backend: auto
language: ru
wait: 3

# Default microphone input: PortAudio index/name or a key from sources.
# Empty selects the system default input device.
input: ""

# Named microphone sources. They can be used as "input" or with --input NAME.
sources: {}
#  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
#  headset: "Nothing Ear (3)"

# Live dictation: type recognized phrases into the focused window.
typing:
  enabled: true

# Clipboard: copy recognized text to the system clipboard.
# When disabled, live typing restores the previous clipboard contents.
clip:
  enabled: false

# PulseAudio/PipeWire integration for Bluetooth headset profile switching.
pactl:
  enabled: true
  command: pactl
  source_prefix: bluez_input.
  card_prefix: bluez_card.
  default_sources:
    - default
    - pipewire
    - sysdefault
  headset_profiles:
    - headset-head-unit
    - headset-head-unit-cvsd

# Background warm-model service.
service:
  # Empty uses the system temporary directory.
  runtime_dir: ""
  idle_timeout: 30m
`

// Clip configures copying recognized text to the system clipboard.
type Clip struct {
	// Enabled turns copying recognized text to the clipboard on or off.
	Enabled bool
}

// Pactl configures PulseAudio/PipeWire integration. Set Enabled to false to
// disable all pactl calls.
type Pactl struct {
	Enabled         bool
	Command         string
	SourcePrefix    string
	CardPrefix      string
	DefaultSources  []string
	HeadsetProfiles []string
}

// Service configures the background warm-model service.
type Service struct {
	// RuntimeDir stores the service socket/log and recording control socket.
	RuntimeDir string
	// IdleTimeout is the time after which an idle model is unloaded.
	IdleTimeout time.Duration
}

// Config holds validated runtime settings.
type Config struct {
	// ConfigPath is the absolute path of the YAML configuration file.
	ConfigPath string
	// ModelDir is the absolute path to the local models directory.
	ModelDir string
	// Model is the default model name or path.
	Model string
	// Backend is the transcribe.cpp compute backend. Defaults to auto.
	Backend transcribe.Backend
	// Input is the microphone input device index, name or a key from Sources.
	// Empty selects the system default input device.
	Input string
	// Sources maps short source names to PortAudio device indices or names.
	Sources map[string]string
	// Language is the speech recognition language hint. Defaults to "ru";
	// "auto" lets the model detect the language.
	Language string
	// Wait is the default number of seconds of silence before recording
	// stops.
	Wait int
	// Typing configures live dictation: typing recognized text into the
	// window that has keyboard focus.
	Typing typing.Config
	// Clip configures copying recognized text to the system clipboard.
	Clip Clip
	// Pactl configures PulseAudio/PipeWire integration.
	Pactl Pactl
	// Service configures the background service.
	Service Service
}

type fileConfig struct {
	ModelDir string            `yaml:"model_dir"`
	Model    string            `yaml:"model"`
	Backend  string            `yaml:"backend"`
	Language string            `yaml:"language"`
	Wait     int               `yaml:"wait"`
	Input    string            `yaml:"input"`
	Sources  map[string]string `yaml:"sources"`
	Typing   fileTyping        `yaml:"typing"`
	Clip     fileClip          `yaml:"clip"`
	Pactl    filePactl         `yaml:"pactl"`
	Service  fileService       `yaml:"service"`
}

type fileTyping struct {
	Enabled bool `yaml:"enabled"`
}

type fileClip struct {
	Enabled bool `yaml:"enabled"`
}

type filePactl struct {
	Enabled         bool     `yaml:"enabled"`
	Command         string   `yaml:"command"`
	SourcePrefix    string   `yaml:"source_prefix"`
	CardPrefix      string   `yaml:"card_prefix"`
	DefaultSources  []string `yaml:"default_sources"`
	HeadsetProfiles []string `yaml:"headset_profiles"`
}

type fileService struct {
	RuntimeDir  string `yaml:"runtime_dir"`
	IdleTimeout string `yaml:"idle_timeout"`
}

func defaultFileConfig() fileConfig {
	return fileConfig{
		ModelDir: "~/.local/share/sluhach",
		Model:    models.DefaultModel,
		Backend:  string(transcribe.BackendAuto),
		Language: DefaultLanguage,
		Wait:     DefaultWait,
		Sources:  map[string]string{},
		Typing:   fileTyping{Enabled: true},
		Clip:     fileClip{Enabled: false},
		Pactl: filePactl{
			Enabled:         true,
			Command:         "pactl",
			SourcePrefix:    "bluez_input.",
			CardPrefix:      "bluez_card.",
			DefaultSources:  []string{"default", "pipewire", "sysdefault"},
			HeadsetProfiles: []string{"headset-head-unit", "headset-head-unit-cvsd"},
		},
		Service: fileService{
			IdleTimeout: DefaultIdleTimeout.String(),
		},
	}
}

// New loads the configuration from the YAML file (creating it with defaults
// when missing), validates it and ensures that the models and runtime
// directories exist.
func New() (*Config, error) {
	path, err := configPath(os.Getenv, os.UserConfigDir, os.UserHomeDir)
	if err != nil {
		return nil, err
	}
	if err := ensureConfigFile(path); err != nil {
		return nil, err
	}
	cfg, err := load(path, os.Getenv, os.UserHomeDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.ModelDir, 0o755); err != nil {
		return nil, fmt.Errorf("create model dir %q: %w", cfg.ModelDir, err)
	}
	if err := os.MkdirAll(cfg.Service.RuntimeDir, 0o755); err != nil {
		return nil, fmt.Errorf("create runtime dir %q: %w", cfg.Service.RuntimeDir, err)
	}
	return &cfg, nil
}

func configPath(
	lookup func(string) string,
	userConfigDir func() (string, error),
	home func() (string, error),
) (string, error) {
	path := strings.TrimSpace(lookup(configPathEnv))
	if path == "" {
		dir, err := userConfigDir()
		if err != nil {
			return "", fmt.Errorf("get config dir: %w", err)
		}
		path = filepath.Join(dir, defaultConfigDir, configName)
	} else {
		expanded, err := expandHome(path, home)
		if err != nil {
			return "", fmt.Errorf("%s: resolve path: %w", configPathEnv, err)
		}
		path = expanded
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("config path %q: %w", path, err)
	}
	return abs, nil
}

func ensureConfigFile(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat config %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create config %q: %w", path, err)
	}
	defer f.Close()
	if _, err := io.WriteString(f, defaultConfigYAML); err != nil {
		return fmt.Errorf("write config %q: %w", path, err)
	}
	return nil
}

func load(
	path string,
	lookup func(string) string,
	home func() (string, error),
) (Config, error) {
	raw := defaultFileConfig()
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := decodeYAML(data, &raw); err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}
	if err := applyEnv(&raw, lookup); err != nil {
		return Config{}, err
	}
	return resolve(path, raw, home)
}

func decodeYAML(data []byte, out *fileConfig) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return err
	} else if err == nil {
		return errors.New("multiple YAML documents are not supported")
	}
	return nil
}

func applyEnv(raw *fileConfig, lookup func(string) string) error {
	if value := strings.TrimSpace(lookup(modelDirEnv)); value != "" {
		raw.ModelDir = value
	}
	if value := strings.TrimSpace(lookup(modelEnv)); value != "" {
		raw.Model = value
	}
	if value := strings.TrimSpace(lookup(backendEnv)); value != "" {
		raw.Backend = value
	}
	if value := strings.TrimSpace(lookup(inputEnv)); value != "" {
		raw.Input = value
	}
	if value := strings.TrimSpace(lookup(languageEnv)); value != "" {
		raw.Language = value
	}
	if value := strings.TrimSpace(lookup(waitEnv)); value != "" {
		wait, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s: %w", waitEnv, err)
		}
		raw.Wait = wait
	}
	if value := strings.TrimSpace(lookup(idleTimeoutEnv)); value != "" {
		raw.Service.IdleTimeout = value
	}
	if value := strings.TrimSpace(lookup(typingEnv)); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s: %w", typingEnv, err)
		}
		raw.Typing.Enabled = enabled
	}
	if value := strings.TrimSpace(lookup(clipEnv)); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s: %w", clipEnv, err)
		}
		raw.Clip.Enabled = enabled
	}
	return nil
}

func resolve(path string, raw fileConfig, home func() (string, error)) (Config, error) {
	modelDir, err := resolvePath(raw.ModelDir, home)
	if err != nil {
		return Config{}, fmt.Errorf("model_dir: %w", err)
	}
	model := strings.TrimSpace(raw.Model)
	if model == "" {
		return Config{}, errors.New("model must not be empty")
	}
	backend := transcribe.BackendAuto
	if value := strings.TrimSpace(raw.Backend); value != "" {
		parsed, err := transcribe.ParseBackend(value)
		if err != nil {
			return Config{}, fmt.Errorf("backend: %w", err)
		}
		backend = parsed
	}
	language := strings.ToLower(strings.TrimSpace(raw.Language))
	if language == "" {
		language = DefaultLanguage
	}
	if raw.Wait < 0 {
		return Config{}, fmt.Errorf("wait must not be negative: %d", raw.Wait)
	}
	sources, err := normalizeSources(raw.Sources)
	if err != nil {
		return Config{}, err
	}
	pactl, err := resolvePactl(raw.Pactl)
	if err != nil {
		return Config{}, err
	}
	idleTimeout := DefaultIdleTimeout
	if value := strings.TrimSpace(raw.Service.IdleTimeout); value != "" {
		parsed, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("service.idle_timeout: %w", err)
		}
		if parsed <= 0 {
			return Config{}, fmt.Errorf("service.idle_timeout must be positive: %s", value)
		}
		idleTimeout = parsed
	}
	runtimeDir := strings.TrimSpace(raw.Service.RuntimeDir)
	if runtimeDir == "" {
		runtimeDir = os.TempDir()
	}
	runtimeDir, err = resolvePath(runtimeDir, home)
	if err != nil {
		return Config{}, fmt.Errorf("service.runtime_dir: %w", err)
	}
	typingCfg := resolveTyping(raw.Typing)
	return Config{
		ConfigPath: path,
		ModelDir:   modelDir,
		Model:      model,
		Backend:    backend,
		Input:      strings.TrimSpace(raw.Input),
		Sources:    sources,
		Language:   language,
		Wait:       raw.Wait,
		Typing:     typingCfg,
		Clip:       Clip{Enabled: raw.Clip.Enabled},
		Pactl:      pactl,
		Service: Service{
			RuntimeDir:  runtimeDir,
			IdleTimeout: idleTimeout,
		},
	}, nil
}

func resolvePath(value string, home func() (string, error)) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("must not be empty")
	}
	expanded, err := expandHome(value, home)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("%q: %w", expanded, err)
	}
	return abs, nil
}

func normalizeSources(raw map[string]string) (map[string]string, error) {
	sources := make(map[string]string, len(raw))
	for name, value := range raw {
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if name == "" {
			return nil, errors.New("sources: source name must not be empty")
		}
		if value == "" {
			return nil, fmt.Errorf("sources.%s: input device must not be empty", name)
		}
		if _, dup := sources[name]; dup {
			return nil, fmt.Errorf("sources.%s: duplicate source name", name)
		}
		sources[name] = value
	}
	return sources, nil
}

func resolvePactl(raw filePactl) (Pactl, error) {
	pactl := Pactl{
		Enabled:         raw.Enabled,
		Command:         strings.TrimSpace(raw.Command),
		SourcePrefix:    strings.TrimSpace(raw.SourcePrefix),
		CardPrefix:      strings.TrimSpace(raw.CardPrefix),
		DefaultSources:  normalizeList(raw.DefaultSources),
		HeadsetProfiles: normalizeList(raw.HeadsetProfiles),
	}
	if pactl.Enabled {
		if pactl.Command == "" {
			return Pactl{}, errors.New("pactl.command must not be empty when pactl.enabled is true")
		}
		if pactl.SourcePrefix == "" {
			return Pactl{}, errors.New("pactl.source_prefix must not be empty when pactl.enabled is true")
		}
		if pactl.CardPrefix == "" {
			return Pactl{}, errors.New("pactl.card_prefix must not be empty when pactl.enabled is true")
		}
	}
	return pactl, nil
}

func resolveTyping(raw fileTyping) typing.Config {
	return typing.Config{Enabled: raw.Enabled}
}

func normalizeList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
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
