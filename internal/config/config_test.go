package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tinyasr/internal/typing"
	"tinyasr/pkg/models"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func homeFunc(home string, err error) func() (string, error) {
	return func() (string, error) { return home, err }
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tinyasr.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

var defaultPactl = Pactl{
	Enabled:         true,
	Command:         "pactl",
	SourcePrefix:    "bluez_input.",
	CardPrefix:      "bluez_card.",
	DefaultSources:  []string{"default", "pipewire", "sysdefault"},
	HeadsetProfiles: []string{"headset-head-unit", "headset-head-unit-cvsd"},
}

func TestDefaultConfigYAMLMatchesDefaults(t *testing.T) {
	path := writeConfig(t, defaultConfigYAML)
	got, err := load(path, envLookup(nil), homeFunc("/home/test", nil))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := Config{
		ConfigPath: path,
		ModelDir:   "/home/test/.local/share/tinyasr",
		Model:      models.DefaultModel,
		Sources:    map[string]string{},
		Language:   "ru",
		Wait:       3,
		Stream:     Stream{Enabled: true},
		Typing:     typing.Config{Enabled: false},
		Clip:       Clip{Enabled: false},
		Pactl:      defaultPactl,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLoadYAML(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name        string
		env         map[string]string
		content     string
		home        string
		homeErr     error
		want        Config
		wantErrText string
	}{
		{
			name: "missing file uses defaults",
			home: "/home/test",
			want: Config{
				ModelDir: "/home/test/.local/share/tinyasr",
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl:    defaultPactl,
			},
		},
		{
			name:    "custom absolute model dir",
			content: "model_dir: /var/lib/tinyasr/models\n",
			home:    "/home/test",
			want: Config{
				ModelDir: "/var/lib/tinyasr/models",
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl:    defaultPactl,
			},
		},
		{
			name:    "tilde model dir",
			content: "model_dir: ~/models\n",
			home:    "/home/test",
			want: Config{
				ModelDir: "/home/test/models",
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl:    defaultPactl,
			},
		},
		{
			name:    "tilde only",
			content: "model_dir: \"~\"\n",
			home:    "/home/test",
			want: Config{
				ModelDir: "/home/test",
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl:    defaultPactl,
			},
		},
		{
			name:    "relative model dir",
			content: "model_dir: models\n",
			home:    "/home/test",
			want: Config{
				ModelDir: filepath.Join(cwd, "models"),
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl:    defaultPactl,
			},
		},
		{
			name: "full config",
			content: `model_dir: ~/models
model: custom-model
language:  EN-us
wait: 8
input: headset
sources:
  laptop: "Starship/Matisse Analog"
  headset: "Nothing Ear (3)"
stream:
  enabled: false
typing:
  enabled: true
clip:
  enabled: true
pactl:
  enabled: false
  command: /usr/bin/pactl
  source_prefix: bt_src.
  card_prefix: bt_card.
  default_sources: [default, bt-default]
  headset_profiles: [hfp, hsp]
`,
			home: "/home/test",
			want: Config{
				ModelDir: "/home/test/models",
				Model:    "custom-model",
				Language: "en-us",
				Wait:     8,
				Stream:   Stream{Enabled: false},
				Typing:   typing.Config{Enabled: true},
				Input:    "headset",
				Sources: map[string]string{
					"laptop":  "Starship/Matisse Analog",
					"headset": "Nothing Ear (3)",
				},
				Clip: Clip{Enabled: true},
				Pactl: Pactl{
					Enabled:         false,
					Command:         "/usr/bin/pactl",
					SourcePrefix:    "bt_src.",
					CardPrefix:      "bt_card.",
					DefaultSources:  []string{"default", "bt-default"},
					HeadsetProfiles: []string{"hfp", "hsp"},
				},
			},
		},
		{
			name:    "partial pactl keeps other defaults",
			content: "pactl:\n  enabled: false\n",
			home:    "/home/test",
			want: Config{
				ModelDir: "/home/test/.local/share/tinyasr",
				Model:    models.DefaultModel,
				Sources:  map[string]string{},
				Language: "ru",
				Wait:     3,
				Stream:   Stream{Enabled: true},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: false},
				Pactl: Pactl{
					Enabled:         false,
					Command:         "pactl",
					SourcePrefix:    "bluez_input.",
					CardPrefix:      "bluez_card.",
					DefaultSources:  []string{"default", "pipewire", "sysdefault"},
					HeadsetProfiles: []string{"headset-head-unit", "headset-head-unit-cvsd"},
				},
			},
		},
		{
			name: "environment overrides YAML",
			env: map[string]string{
				modelDirEnv: "/env/models",
				modelEnv:    "env-model",
				languageEnv: "auto",
				inputEnv:    "laptop",
				waitEnv:     "7",
				streamEnv:   "false",
				typingEnv:   "false",
				clipEnv:     "true",
			},
			content: `model: yaml-model
language: ru
wait: 5
clip:
  enabled: false
`,
			home: "/home/test",
			want: Config{
				ModelDir: "/env/models",
				Model:    "env-model",
				Sources:  map[string]string{},
				Language: "auto",
				Input:    "laptop",
				Wait:     7,
				Stream:   Stream{Enabled: false},
				Typing:   typing.Config{Enabled: false},
				Clip:     Clip{Enabled: true},
				Pactl:    defaultPactl,
			},
		},
		{
			name:        "unknown field",
			content:     "unknown: true\n",
			home:        "/home/test",
			wantErrText: "unknown",
		},
		{
			name:        "empty model",
			content:     "model: ''\n",
			home:        "/home/test",
			wantErrText: "model",
		},
		{
			name:        "negative wait",
			content:     "wait: -1\n",
			home:        "/home/test",
			wantErrText: "wait",
		},
		{
			name:        "empty source value",
			content:     "sources:\n  mic: ''\n",
			home:        "/home/test",
			wantErrText: "sources.mic",
		},
		{
			name:        "pactl enabled requires command",
			content:     "pactl:\n  enabled: true\n  command: ''\n",
			home:        "/home/test",
			wantErrText: "pactl.command",
		},
		{
			name:        "invalid env wait",
			env:         map[string]string{waitEnv: "soon"},
			home:        "/home/test",
			wantErrText: waitEnv,
		},
		{
			name:        "invalid env stream",
			env:         map[string]string{streamEnv: "sometimes"},
			home:        "/home/test",
			wantErrText: streamEnv,
		},
		{
			name:        "invalid env typing",
			env:         map[string]string{typingEnv: "sometimes"},
			home:        "/home/test",
			wantErrText: typingEnv,
		},
		{
			name:        "invalid env clip",
			env:         map[string]string{clipEnv: "sometimes"},
			home:        "/home/test",
			wantErrText: clipEnv,
		},
		{
			name:        "home error with default dir",
			homeErr:     errors.New("no home"),
			wantErrText: "model_dir",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "missing.yaml")
			if tt.content != "" {
				path = writeConfig(t, tt.content)
			}
			if tt.wantErrText == "" {
				tt.want.ConfigPath = path
			}
			got, err := load(path, envLookup(tt.env), homeFunc(tt.home, tt.homeErr))
			if tt.wantErrText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrText) {
					t.Fatalf("err = %v, want substring %q", err, tt.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNewCreatesDefaultConfigAndDirs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("HOME", filepath.Join(root, "home"))

	cfg, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	wantPath := filepath.Join(root, "config", "tinyasr", "tinyasr.yaml")
	if cfg.ConfigPath != wantPath {
		t.Fatalf("ConfigPath = %q, want %q", cfg.ConfigPath, wantPath)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("read created config: %v", err)
	}
	if string(data) != defaultConfigYAML {
		t.Fatalf("created config differs from default template")
	}
	if info, err := os.Stat(cfg.ModelDir); err != nil || !info.IsDir() {
		t.Fatalf("model dir %q not created: %v", cfg.ModelDir, err)
	}
}

func TestNewUsesExistingConfig(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "custom.yaml")
	content := "model: custom-model\nmodel_dir: " + filepath.Join(root, "models") + "\n"
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(configPathEnv, configPath)
	t.Setenv("HOME", filepath.Join(root, "home"))

	cfg, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if cfg.ConfigPath != configPath || cfg.Model != "custom-model" {
		t.Fatalf("cfg = %+v", cfg)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("existing config modified: %q", data)
	}
}

func TestConfigPathOverrideSupportsTilde(t *testing.T) {
	got, err := configPath(
		envLookup(map[string]string{configPathEnv: "~/custom.yaml"}),
		func() (string, error) { return "/ignored", nil },
		homeFunc("/home/test", nil),
	)
	if err != nil {
		t.Fatalf("configPath: %v", err)
	}
	if got != "/home/test/custom.yaml" {
		t.Fatalf("path = %q", got)
	}
}
