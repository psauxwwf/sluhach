package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sluhach/pkg/transcribe"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func homeFunc(home string, err error) func() (string, error) {
	return func() (string, error) { return home, err }
}

func TestFromEnv(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name        string
		env         map[string]string
		home        string
		homeErr     error
		want        Config
		wantErrIs   error
		wantErrText string
	}{
		{
			name: "default model dir",
			env:  map[string]string{"XDG_SESSION_TYPE": "wayland"},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "custom absolute model dir",
			env: map[string]string{
				"XDG_SESSION_TYPE": "x11",
				modelDirEnv:        "/var/lib/sluhach/models",
			},
			home: "/home/test",
			want: Config{
				SessionType: "x11",
				ModelDir:    "/var/lib/sluhach/models",
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "tilde model dir",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				modelDirEnv:        "~/models",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/models",
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "tilde only",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				modelDirEnv:        "~",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test",
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "relative model dir",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				modelDirEnv:        "models",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    filepath.Join(cwd, "models"),
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "explicit backend",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				backendEnv:         "vulkan",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendVulkan,
				Language:    "ru",
			},
		},
		{
			name: "explicit cpu backend",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				backendEnv:         "cpu",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendCPU,
				Language:    "ru",
			},
		},
		{
			name: "backend normalized",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				backendEnv:         "  Auto ",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendAuto,
				Language:    "ru",
			},
		},
		{
			name: "explicit input",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				inputEnv:           "  Starship/Matisse Analog  ",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendAuto,
				Input:       "Starship/Matisse Analog",
				Language:    "ru",
			},
		},
		{
			name: "explicit language",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				languageEnv:        "  EN-us  ",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendAuto,
				Language:    "en-us",
			},
		},
		{
			name: "auto language",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				languageEnv:        "auto",
			},
			home: "/home/test",
			want: Config{
				SessionType: "wayland",
				ModelDir:    "/home/test/.local/share/sluhach",
				Backend:     transcribe.BackendAuto,
				Language:    "auto",
			},
		},
		{
			name: "invalid backend",
			env: map[string]string{
				"XDG_SESSION_TYPE": "wayland",
				backendEnv:         "opencl",
			},
			home:        "/home/test",
			wantErrText: "SLUHACH_BACKEND",
		},
		{
			name:        "missing session type",
			env:         map[string]string{},
			home:        "/home/test",
			wantErrText: "XDG_SESSION_TYPE",
		},
		{
			name:        "blank session type",
			env:         map[string]string{"XDG_SESSION_TYPE": "  "},
			home:        "/home/test",
			wantErrText: "XDG_SESSION_TYPE",
		},
		{
			name:        "home error with default dir",
			env:         map[string]string{"XDG_SESSION_TYPE": "wayland"},
			homeErr:     errors.New("no home"),
			wantErrText: "resolve model dir",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fromEnv(envLookup(tt.env), homeFunc(tt.home, tt.homeErr))
			if tt.wantErrText != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrText) {
					t.Fatalf("err = %v, want substring %q", err, tt.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNewCreatesModelDir(t *testing.T) {
	modelDir := filepath.Join(t.TempDir(), "models")
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	t.Setenv(modelDirEnv, modelDir)

	cfg, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if cfg.ModelDir != modelDir {
		t.Fatalf("ModelDir = %q, want %q", cfg.ModelDir, modelDir)
	}
	if info, err := os.Stat(modelDir); err != nil || !info.IsDir() {
		t.Fatalf("model dir not created: %v", err)
	}
}

func TestNewValidatesSessionType(t *testing.T) {
	t.Setenv("XDG_SESSION_TYPE", "")
	if _, err := New(); err == nil {
		t.Fatal("expected error for missing XDG_SESSION_TYPE")
	}
}

func TestFromEnvCustomDirIgnoresHomeError(t *testing.T) {
	got, err := fromEnv(envLookup(map[string]string{
		"XDG_SESSION_TYPE": "wayland",
		modelDirEnv:        "/opt/models",
	}), homeFunc("", errors.New("no home")))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ModelDir != "/opt/models" {
		t.Fatalf("ModelDir = %q", got.ModelDir)
	}
}
