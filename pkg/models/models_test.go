package models

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCatalog(t *testing.T) {
	catalog := Catalog()
	if len(catalog) != 38 {
		t.Fatalf("catalog has %d models, want 38", len(catalog))
	}
	byName := make(map[string]Model, len(catalog))
	for _, model := range catalog {
		byName[model.Name] = model
	}
	if _, ok := byName[DefaultModel]; !ok {
		t.Fatalf("DefaultModel %q is not in catalog", DefaultModel)
	}
	def := byName[DefaultModel]
	if !slices.Contains(def.Languages, "ru") || !slices.Contains(def.Languages, "en") {
		t.Fatalf("default languages = %v, want ru and en", def.Languages)
	}
	for _, model := range catalog {
		if model.Name == "" || model.Size == "" || model.SizeBytes <= 0 || len(model.Languages) == 0 {
			t.Fatalf("incomplete catalog entry: %+v", model)
		}
	}
	catalog[0].Name = "mutated"
	catalog[0].Languages[0] = "zz"
	if fresh := Catalog(); fresh[0].Name == "mutated" || fresh[0].Languages[0] == "zz" {
		t.Fatal("Catalog returned shared state")
	}
}

func TestModelPath(t *testing.T) {
	root := t.TempDir()
	modelDir := filepath.Join(root, "models")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	flat := filepath.Join(modelDir, "en-ru-uk.tzf")
	if err := os.WriteFile(flat, []byte("tzf"), 0o600); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(root, "custom.tzf")
	if err := os.WriteFile(external, []byte("tzf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notmodel.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		arg     string
		want    string
		wantErr string
	}{
		{name: "empty", arg: "", wantErr: "empty"},
		{name: "catalog name", arg: "en-ru-uk", want: flat},
		{name: "with extension", arg: "en-ru-uk.tzf", want: flat},
		{name: "missing", arg: "missing", wantErr: "not found"},
		{name: "absolute path", arg: external, want: external},
		{name: "relative path", arg: "./custom.tzf", want: "./custom.tzf"},
		{name: "missing path", arg: filepath.Join(root, "missing.tzf"), wantErr: "model path"},
		{name: "directory path", arg: root, wantErr: "directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(root)
			got, err := ModelPath(modelDir, tt.arg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ModelPath(%q) = %q, err = %v, want %q", tt.arg, got, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ModelPath(%q): %v", tt.arg, err)
			}
			if got != tt.want {
				t.Fatalf("ModelPath(%q) = %q, want %q", tt.arg, got, tt.want)
			}
		})
	}
}

func TestLoadListRemoveClear(t *testing.T) {
	modelData := []byte("model")
	vadData := []byte("vad")
	lidData := []byte("lid")
	payloads := map[string][]byte{
		"/en-ru-uk.tzf.gz":    gzipBytes(t, modelData),
		"/silero_vad.onnx.gz": gzipBytes(t, vadData),
		"/tinylid.bin.gz":     gzipBytes(t, lidData),
	}
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("User-Agent") != userAgent {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		body, ok := payloads[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := New(modelDir)
	m.baseURL = ts.URL + "/"
	m.client = ts.Client()

	var progress bytes.Buffer
	if err := m.Load(context.Background(), DefaultModel, &progress); err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, path := range []string{
		filepath.Join(modelDir, "en-ru-uk.tzf"),
		filepath.Join(modelDir, VADFile),
		filepath.Join(modelDir, LIDFile),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing installed file %q: %v", path, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(modelDir, "en-ru-uk.tzf")); !bytes.Equal(data, modelData) {
		t.Fatalf("model content = %q", data)
	}
	if !strings.Contains(progress.String(), "download") {
		t.Fatalf("progress = %q", progress.String())
	}
	if requests != 3 {
		t.Fatalf("requests = %d, want 3", requests)
	}
	if err := m.Load(context.Background(), DefaultModel, nil); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if requests != 3 {
		t.Fatalf("requests after repeated load = %d, want 3", requests)
	}
	if err := m.Load(context.Background(), "missing", nil); err == nil || !strings.Contains(err.Error(), "unknown model") {
		t.Fatalf("unknown model err = %v", err)
	}

	list, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].Name != "en-ru-uk" || list[0].Path != filepath.Join(modelDir, "en-ru-uk.tzf") {
		t.Fatalf("List = %+v", list)
	}

	if err := m.Remove(context.Background(), DefaultModel); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modelDir, "en-ru-uk.tzf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("model not removed: %v", err)
	}

	if err := m.Clear(context.Background()); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	entries, err := os.ReadDir(modelDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("model dir not empty after Clear: %v", entries)
	}
}

func TestLoadContextCanceled(t *testing.T) {
	m := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Load(ctx, DefaultModel, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Load err = %v, want context.Canceled", err)
	}
	if _, err := m.Available(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Available err = %v, want context.Canceled", err)
	}
}
