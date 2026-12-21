package stt

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveModelPath(t *testing.T) {
	root := t.TempDir()
	modelDir := filepath.Join(root, "models")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}

	flat := writeTestFile(t, filepath.Join(modelDir, "flat.gguf"))
	dirSingle := writeTestFile(t, filepath.Join(modelDir, "dirsingle", "arbitrary.gguf"))
	dirNamed := writeTestFile(t, filepath.Join(modelDir, "dirnamed", "dirnamed.gguf"))
	dirPreferred := writeTestFile(t, filepath.Join(modelDir, "dirpref", "dirpref.gguf"))
	writeTestFile(t, filepath.Join(modelDir, "dirpref", "other.gguf"))
	writeTestFile(t, filepath.Join(modelDir, "dirmulti", "a.gguf"))
	writeTestFile(t, filepath.Join(modelDir, "dirmulti", "b.gguf"))
	writeTestFile(t, filepath.Join(modelDir, "dirempty", "readme.txt"))
	nonGGUF := writeTestFile(t, filepath.Join(modelDir, "plain.txt"))

	external := writeTestFile(t, filepath.Join(root, "external.gguf"))
	externalBin := writeTestFile(t, filepath.Join(root, "external.bin"))
	externalDir := writeTestFile(t, filepath.Join(root, "externaldir", "model.gguf"))
	emptyExternalDir := filepath.Join(root, "emptyexternal")
	if err := os.MkdirAll(emptyExternalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	multiExternalDir := filepath.Join(root, "multiexternal")
	writeTestFile(t, filepath.Join(multiExternalDir, "x.gguf"))
	writeTestFile(t, filepath.Join(multiExternalDir, "y.gguf"))

	t.Chdir(root)

	tests := []struct {
		name    string
		arg     string
		want    string
		wantErr string
	}{
		{name: "empty name", arg: "", wantErr: "empty"},
		{name: "blank name", arg: "   ", wantErr: "empty"},
		{name: "missing name", arg: "missing", wantErr: "not found"},
		{name: "flat model", arg: "flat", want: flat},
		{name: "flat model with extension", arg: "flat.gguf", want: flat},
		{name: "directory with single arbitrary gguf", arg: "dirsingle", want: dirSingle},
		{name: "directory with named gguf", arg: "dirnamed", want: dirNamed},
		{name: "directory without gguf", arg: "dirempty", wantErr: "contains no .gguf"},
		{name: "directory with multiple gguf", arg: "dirmulti", wantErr: "multiple .gguf"},
		{name: "directory prefers named gguf", arg: "dirpref", want: dirPreferred},
		{name: "non-gguf file under model dir", arg: "plain.txt", wantErr: "must have .gguf"},
		{name: "direct absolute gguf path", arg: external, want: external},
		{name: "direct relative gguf path", arg: "./external.gguf", want: "./external.gguf"},
		{name: "direct non-gguf path", arg: externalBin, wantErr: "must have .gguf"},
		{name: "direct missing path", arg: filepath.Join(root, "missing.gguf"), wantErr: "model path"},
		{name: "direct directory with single gguf", arg: filepath.Join(root, "externaldir"), want: externalDir},
		{name: "direct directory without gguf", arg: emptyExternalDir, wantErr: "contains no .gguf"},
		{name: "direct directory with multiple gguf", arg: multiExternalDir, wantErr: "multiple .gguf"},
		{name: "relative directory path", arg: "./externaldir", want: "externaldir/model.gguf"},
		{name: "non-gguf path in model dir", arg: nonGGUF, wantErr: "must have .gguf"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveModelPath(modelDir, tt.arg)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("resolveModelPath(%q) = %q, want error containing %q", tt.arg, got, tt.wantErr)
				}
				if !contains(err.Error(), tt.wantErr) {
					t.Fatalf("resolveModelPath(%q) error = %v, want substring %q", tt.arg, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveModelPath(%q) error = %v", tt.arg, err)
			}
			if got != tt.want {
				t.Fatalf("resolveModelPath(%q) = %q, want %q", tt.arg, got, tt.want)
			}
		})
	}
}

func TestLoadModelValidationErrors(t *testing.T) {
	s := NewWithBackend(t.TempDir(), "")
	if _, err := s.LoadModel(""); err == nil || !contains(err.Error(), "empty") {
		t.Fatalf("LoadModel(\"\") error = %v, want empty-name error", err)
	}
	if _, err := s.LoadModel("missing"); err == nil || !contains(err.Error(), "not found") {
		t.Fatalf("LoadModel(\"missing\") error = %v, want not-found error", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
