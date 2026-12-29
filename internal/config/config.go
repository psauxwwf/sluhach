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

	"go.yaml.in/yaml/v3"

	"tinyasr/internal/typing"
	"tinyasr/pkg/models"
)

const (
	// DefaultLanguage is the default speech recognition language hint.
	DefaultLanguage = "ru"
	// DefaultWait is the default number of seconds of silence before
	// recording stops.
	DefaultWait = 3

	defaultConfigDir = "tinyasr"
	configName       = "tinyasr.yaml"

	configPathEnv = "TINYASR_CONFIG"
	modelDirEnv   = "TINYASR_MODEL_DIR"
	inputEnv      = "TINYASR_INPUT"
	languageEnv   = "TINYASR_LANGUAGE"
	modelEnv      = "TINYASR_MODEL"
	waitEnv       = "TINYASR_WAIT"
	streamEnv     = "TINYASR_STREAM"
	typingEnv     = "TINYASR_TYPING"
	clipEnv       = "TINYASR_CLIP"
)

const defaultConfigYAML = `# tinyasr configuration file.
# Missing values use the defaults shown below.

model_dir: ~/.local/share/tinyasr
model: en-ru-uk
language: ru
wait: 3

# Default microphone input: PortAudio index/name or a key from sources.
# Empty selects the system default input device.
input: ""

# Named microphone sources. They can be used as "input" or with --input NAME.
sources: {}
#  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
#  headset: "Nothing Ear (3)"

# Streaming output: print recognized segments to the terminal as they become
# available while recording. Set enabled to false to print only the final text.
stream:
  enabled: true

# Paste mode: copy recognized text to the clipboard and paste it into the
# focused window (Ctrl+Shift+V) after recognition. Disabled by default; set
# enabled to true to paste.
typing:
  enabled: false

# Clipboard: copy recognized text to the system clipboard. Disabled by default;
# set enabled to true to copy.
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
`

// Stream configures streaming terminal output during recognition.
type Stream struct {
	// Enabled prints recognized text segments as they become available.
	Enabled bool
}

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

// Config holds validated runtime settings.
type Config struct {
	// ConfigPath is the absolute path of the YAML configuration file.
	ConfigPath string
	// ModelDir is the absolute path to the local models directory.
	ModelDir string
	// Model is the default model name or path.
	Model string
	// Input is the microphone input device index, name or a key from Sources.
	// Empty selects the system default input device.
	Input string
	// Sources maps short source names to PortAudio device indices or names.
	Sources map[string]string
	// Language is the speech recognition language hint. Defaults to "ru";
	// "auto" lets tinylid detect the language.
	Language string
	// Wait is the default number of seconds of silence before recording
	// stops.
	Wait int
	// Stream configures streaming terminal output during recognition.
	Stream Stream
	// Typing configures pasting recognized text into the focused window.
	Typing typing.Config
	// Clip configures copying recognized text to the system clipboard.
	Clip Clip
	// Pactl configures PulseAudio/PipeWire integration.
	Pactl Pactl
}

type fileConfig struct {
	ModelDir string            `yaml:"model_dir"`
	Model    string            `yaml:"model"`
	Language string            `yaml:"language"`
	Wait     int               `yaml:"wait"`
	Input    string            `yaml:"input"`
	Sources  map[string]string `yaml:"sources"`
	Stream   fileStream        `yaml:"stream"`
	Typing   fileTyping        `yaml:"typing"`
	Clip     fileClip          `yaml:"clip"`
	Pactl    filePactl         `yaml:"pactl"`
}

type fileStream struct {
	Enabled bool `yaml:"enabled"`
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

func defaultFileConfig() fileConfig {
	return fileConfig{
		ModelDir: "~/.local/share/tinyasr",
		Model:    models.DefaultModel,
		Language: DefaultLanguage,
		Wait:     DefaultWait,
		Sources:  map[string]string{},
		Stream:   fileStream{Enabled: true},
		Typing:   fileTyping{Enabled: false},
		Clip:     fileClip{Enabled: false},
		Pactl: filePactl{
			Enabled:         true,
			Command:         "pactl",
			SourcePrefix:    "bluez_input.",
			CardPrefix:      "bluez_card.",
			DefaultSources:  []string{"default", "pipewire", "sysdefault"},
			HeadsetProfiles: []string{"headset-head-unit", "headset-head-unit-cvsd"},
		},
	}
}

// New loads the configuration from the YAML file (creating it with defaults
// when missing), validates it and ensures that the models directory exists.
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
	if value := strings.TrimSpace(lookup(streamEnv)); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s: %w", streamEnv, err)
		}
		raw.Stream.Enabled = enabled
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
	return Config{
		ConfigPath: path,
		ModelDir:   modelDir,
		Model:      model,
		Input:      strings.TrimSpace(raw.Input),
		Sources:    sources,
		Language:   language,
		Wait:       raw.Wait,
		Stream:     Stream{Enabled: raw.Stream.Enabled},
		Typing:     typing.Config{Enabled: raw.Typing.Enabled},
		Clip:       Clip{Enabled: raw.Clip.Enabled},
		Pactl:      pactl,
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
