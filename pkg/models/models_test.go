package models

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNewSetsHTTPTimeout(t *testing.T) {
	m := New(t.TempDir())
	if m.client == nil {
		t.Fatal("client is nil")
	}
	if m.client.Timeout <= 0 {
		t.Fatalf("Timeout = %v, want positive", m.client.Timeout)
	}
}

func TestCatalog(t *testing.T) {
	catalog := Catalog()
	byName := make(map[string]Model, len(catalog))
	for _, model := range catalog {
		byName[model.Name] = model
	}

	// Ordered best to worst on the mixed Russian-English IT dictation
	// benchmark (lower WER first, IT-term accuracy as tie-breaker).
	required := []string{
		"qwen3-asr-1.7b",
		"whisper-large-v3",
		"whisper-large-v3-turbo",
		"parakeet-ultra",
		"parakeet-tdt-0.6b-v3",
		"gigaam-v4-e2e-rnnt",
		"gigaam-multilingual-v2-e2e-rnnt",
		"whisper-small",
		"gigaam-v3-e2e-rnnt",
		"parakeet-unified-en-0.6b",
	}
	if len(catalog) != len(required) {
		t.Fatalf("catalog has %d models, want %d", len(catalog), len(required))
	}
	for i, name := range required {
		if catalog[i].Name != name {
			t.Errorf("catalog[%d] = %q, want %q", i, catalog[i].Name, name)
		}
	}
	hex40 := regexp.MustCompile(`^[0-9a-f]{40}$`)
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, name := range required {
		model, ok := byName[name]
		if !ok {
			t.Fatalf("catalog is missing %q", name)
		}
		if !hex40.MatchString(model.Revision) {
			t.Errorf("%s: Revision = %q, want 40 hex chars", name, model.Revision)
		}
		if !hex64.MatchString(model.SHA256) {
			t.Errorf("%s: SHA256 = %q, want 64 hex chars", name, model.SHA256)
		}
		if model.SizeBytes <= 0 {
			t.Errorf("%s: SizeBytes = %d, want positive", name, model.SizeBytes)
		}
		if model.Size == "" {
			t.Errorf("%s: Size is empty", name)
		}
		if !strings.HasSuffix(model.Filename, ".gguf") {
			t.Errorf("%s: Filename = %q, want .gguf", name, model.Filename)
		}
		if !strings.HasPrefix(model.Repository, "handy-computer/") {
			t.Errorf("%s: Repository = %q", name, model.Repository)
		}
		if model.Title == "" || model.Description == "" || model.Language == "" {
			t.Errorf("%s: missing metadata: %+v", name, model)
		}
	}

	if DefaultModel != "qwen3-asr-1.7b" {
		t.Fatalf("DefaultModel = %q", DefaultModel)
	}
	if _, ok := byName[DefaultModel]; !ok {
		t.Fatalf("DefaultModel %q is not in catalog", DefaultModel)
	}

	hasLang := func(model Model, lang string) bool {
		return slices.Contains(model.Languages, lang)
	}
	if !hasLang(byName["parakeet-tdt-0.6b-v3"], "ru") || !hasLang(byName["parakeet-tdt-0.6b-v3"], "en") {
		t.Errorf("parakeet-tdt-0.6b-v3 languages = %v, want ru and en", byName["parakeet-tdt-0.6b-v3"].Languages)
	}
	if !hasLang(byName["gigaam-v3-e2e-rnnt"], "ru") {
		t.Errorf("gigaam-v3-e2e-rnnt languages = %v, want ru", byName["gigaam-v3-e2e-rnnt"].Languages)
	}
	for _, name := range []string{
		"whisper-large-v3-turbo", "whisper-small", "whisper-large-v3",
		"parakeet-ultra", "gigaam-v4-e2e-rnnt", "gigaam-multilingual-v2-e2e-rnnt",
		"qwen3-asr-1.7b",
	} {
		if !hasLang(byName[name], "ru") || !hasLang(byName[name], "en") {
			t.Errorf("%s languages missing ru/en", name)
		}
	}
	if !byName["parakeet-unified-en-0.6b"].Capabilities.SupportsStreaming {
		t.Errorf("parakeet-unified-en-0.6b should support streaming")
	}
	if byName["parakeet-tdt-0.6b-v3"].Capabilities.SupportsStreaming {
		t.Errorf("parakeet-tdt-0.6b-v3 should not support streaming")
	}
	if !byName["qwen3-asr-1.7b"].Capabilities.SupportsLanguageDetection {
		t.Errorf("qwen3-asr-1.7b should support language detection")
	}
	if byName["qwen3-asr-1.7b"].Capabilities.SupportsTimestamps {
		t.Errorf("qwen3-asr-1.7b should not support timestamps")
	}
	if !byName["whisper-large-v3"].Capabilities.SupportsTranslation {
		t.Errorf("whisper-large-v3 should support translation")
	}

	// Catalog must return an independent copy.
	catalog[0].Name = "mutated"
	catalog[0].Languages[0] = "zz"
	fresh := Catalog()
	if fresh[0].Name == "mutated" || fresh[0].Languages[0] == "zz" {
		t.Fatalf("Catalog returned shared state: %+v", fresh[0])
	}
}

func TestAvailable(t *testing.T) {
	m := New(t.TempDir())
	got, err := m.Available(context.Background())
	if err != nil {
		t.Fatalf("Available: %v", err)
	}
	if len(got) != len(Catalog()) {
		t.Fatalf("got %d models, want %d", len(got), len(Catalog()))
	}
	got[0].Name = "mutated"
	if Catalog()[0].Name == "mutated" {
		t.Fatal("Available returned shared state")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Available(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func testModel(name string, content []byte) Model {
	return Model{
		Name:        name,
		Title:       "Test Model",
		Language:    "en",
		Description: "test model",
		Repository:  "handy-computer/" + name + "-gguf",
		Revision:    strings.Repeat("a", 40),
		Filename:    name + "-Q8_0.gguf",
		SHA256:      sha256Hex(content),
		SizeBytes:   int64(len(content)),
		Languages:   []string{"en"},
	}
}

func newTestManager(t *testing.T, modelDir string, model Model) *Manager {
	t.Helper()
	m := New(modelDir)
	m.catalog = []Model{model}
	m.hfCacheDir = t.TempDir()
	return m
}

func noTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") || strings.HasSuffix(entry.Name(), ".part") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestLoadWithServer(t *testing.T) {
	content := []byte("fake gguf model content")
	model := testModel("test-model", content)

	var (
		requests atomic.Int32
		gotPath  string
		gotUA    string
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		gotPath = r.URL.Path
		gotUA = r.UserAgent()
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL + "/mirror"
	m.client = ts.Client()

	var progress bytes.Buffer
	if err := m.Load(context.Background(), model.Name, &progress); err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantPath := "/handy-computer/test-model-gguf/resolve/" + model.Revision + "/" + model.Filename
	if gotPath != wantPath {
		t.Fatalf("request path = %q, want %q", gotPath, wantPath)
	}
	if gotUA != "sluhach" {
		t.Fatalf("User-Agent = %q, want sluhach", gotUA)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	data, err := os.ReadFile(filepath.Join(targetDir, model.Filename))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("installed file = %q, err %v", data, err)
	}
	if !strings.Contains(progress.String(), "downloaded") || !strings.Contains(progress.String(), "%") {
		t.Fatalf("progress = %q", progress.String())
	}
	noTempFiles(t, targetDir)

	// Second Load is idempotent and must not hit the network.
	if err := m.Load(context.Background(), model.Name, nil); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want 1", requests.Load())
	}
	noTempFiles(t, targetDir)
}

func TestLoadExistingCorrupted(t *testing.T) {
	content := []byte("correct content")
	model := testModel("test-model", content)
	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = "http://127.0.0.1:1"
	m.mirrorBaseURL = "http://127.0.0.1:1"

	targetDir := filepath.Join(modelDir, model.Name)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(targetDir, model.Filename)
	if err := os.WriteFile(target, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := m.Load(context.Background(), model.Name, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v, want sha256 mismatch", err)
	}
	data, readErr := os.ReadFile(target)
	if readErr != nil || string(data) != "broken" {
		t.Fatalf("corrupted file was overwritten: %q, %v", data, readErr)
	}
	noTempFiles(t, targetDir)
}

func TestLoadUnknownModel(t *testing.T) {
	m := New(t.TempDir())
	err := m.Load(context.Background(), "missing", nil)
	if err == nil || !strings.Contains(err.Error(), "unknown model") {
		t.Fatalf("err = %v, want unknown model", err)
	}
}

func TestLoadFallbackMirror(t *testing.T) {
	content := []byte("mirror content")
	model := testModel("test-model", content)

	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/handy-computer/test-model-gguf/resolve/"+model.Revision+"/"+model.Filename {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	if err := m.Load(context.Background(), model.Name, nil); err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantMirror := "/handy-computer/test-model-gguf/" + model.Revision + "/" + model.Filename
	if len(paths) != 2 || paths[0] == wantMirror || paths[1] != wantMirror {
		t.Fatalf("paths = %v, want HF then mirror", paths)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	data, err := os.ReadFile(filepath.Join(targetDir, model.Filename))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("installed file = %q, err %v", data, err)
	}
	noTempFiles(t, targetDir)
}

func TestLoadFallbackOnSHAMismatch(t *testing.T) {
	content := []byte("correct content")
	model := testModel("test-model", content)

	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/handy-computer/test-model-gguf/resolve/"+model.Revision+"/"+model.Filename {
			bad := []byte("bad content")
			w.Header().Set("Content-Length", fmt.Sprint(len(bad)))
			_, _ = w.Write(bad)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	if err := m.Load(context.Background(), model.Name, nil); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("paths = %v, want two attempts", paths)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	noTempFiles(t, targetDir)
	data, err := os.ReadFile(filepath.Join(targetDir, model.Filename))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("installed file = %q, err %v", data, err)
	}
}

func TestLoadSHAMismatchBoth(t *testing.T) {
	content := []byte("correct content")
	model := testModel("test-model", content)
	bad := []byte("bad content")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(bad)))
		_, _ = w.Write(bad)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	err := m.Load(context.Background(), model.Name, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v, want sha256 mismatch", err)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	if _, statErr := os.Stat(filepath.Join(targetDir, model.Filename)); !os.IsNotExist(statErr) {
		t.Fatalf("target file exists after failed Load: %v", statErr)
	}
	noTempFiles(t, targetDir)
}

func TestLoadTruncated(t *testing.T) {
	content := []byte("truncated content")
	model := testModel("test-model", content)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(content)+100))
		_, _ = w.Write(content)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	err := m.Load(context.Background(), model.Name, nil)
	if err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("err = %v, want unexpected EOF", err)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	noTempFiles(t, targetDir)
	if _, statErr := os.Stat(filepath.Join(targetDir, model.Filename)); !os.IsNotExist(statErr) {
		t.Fatalf("target file exists after failed Load: %v", statErr)
	}
}

func TestLoadContextCanceled(t *testing.T) {
	m := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Load(ctx, DefaultModel, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

type cancelOnFirstWrite struct {
	cancel context.CancelFunc
}

func (w cancelOnFirstWrite) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestLoadCanceledMidDownloadRemovesTemp(t *testing.T) {
	content := []byte("partial body that is long enough to flush")
	model := testModel("test-model", content)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(content)+1000))
		_, _ = w.Write(content)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := m.Load(ctx, model.Name, cancelOnFirstWrite{cancel: cancel})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	noTempFiles(t, filepath.Join(modelDir, model.Name))
}

func TestLoadFromHFCache(t *testing.T) {
	content := []byte("cached model content")
	model := testModel("test-model", content)
	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)

	cachePath := filepath.Join(m.hfCacheDir,
		"models--handy-computer--test-model-gguf", "snapshots", model.Revision, model.Filename)
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, content, 0o644); err != nil {
		t.Fatal(err)
	}

	var requests atomic.Int32
	m.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, errors.New("unexpected HTTP request")
	})}

	if err := m.Load(context.Background(), model.Name, nil); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests.Load())
	}
	targetDir := filepath.Join(modelDir, model.Name)
	data, err := os.ReadFile(filepath.Join(targetDir, model.Filename))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("installed file = %q, err %v", data, err)
	}
	noTempFiles(t, targetDir)
}

func TestLoadHFCacheCorruptedFallsBack(t *testing.T) {
	content := []byte("correct content")
	model := testModel("test-model", content)
	modelDir := t.TempDir()
	m := newTestManager(t, modelDir, model)

	cachePath := filepath.Join(m.hfCacheDir,
		"models--handy-computer--test-model-gguf", "snapshots", model.Revision, model.Filename)
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, []byte("bad cache"), 0o644); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	defer ts.Close()
	m.hfBaseURL = ts.URL
	m.mirrorBaseURL = ts.URL
	m.client = ts.Client()

	if err := m.Load(context.Background(), model.Name, nil); err != nil {
		t.Fatalf("Load: %v", err)
	}
	targetDir := filepath.Join(modelDir, model.Name)
	data, err := os.ReadFile(filepath.Join(targetDir, model.Filename))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatalf("installed file = %q, err %v", data, err)
	}
	noTempFiles(t, targetDir)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestListAndRemove(t *testing.T) {
	modelDir := t.TempDir()
	m := New(modelDir)

	if _, err := m.List(context.Background()); err == nil || !strings.Contains(err.Error(), "no models loaded") {
		t.Fatalf("empty dir List err = %v, want no models loaded", err)
	}

	// Catalog layout.
	catalogModel, _ := m.lookupModel("parakeet-tdt-0.6b-v3")
	catalogPath := filepath.Join(modelDir, catalogModel.Name, catalogModel.Filename)
	if err := os.MkdirAll(filepath.Dir(catalogPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalogPath, []byte("catalog"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Custom directory layout with multiple gguf files: preferred name wins.
	customDir := filepath.Join(modelDir, "custom-model")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "aaa.gguf"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	preferred := filepath.Join(customDir, "custom-model.gguf")
	if err := os.WriteFile(preferred, []byte("preferred"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Flat layout.
	flatPath := filepath.Join(modelDir, "flat-model.gguf")
	if err := os.WriteFile(flatPath, []byte("flat"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-model entries are skipped.
	if err := os.Mkdir(filepath.Join(modelDir, "empty-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	byName := make(map[string]Model, len(list))
	for _, model := range list {
		byName[model.Name] = model
	}
	if len(list) != 3 {
		t.Fatalf("list = %+v, want 3 models", list)
	}
	if got := byName["parakeet-tdt-0.6b-v3"]; got.Path != catalogPath || got.Title != catalogModel.Title {
		t.Fatalf("catalog model = %+v", got)
	}
	if got := byName["custom-model"]; got.Path != preferred || got.Size == "" {
		t.Fatalf("custom model = %+v, want path %q", got, preferred)
	}
	if got := byName["flat-model"]; got.Path != flatPath {
		t.Fatalf("flat model = %+v, want path %q", got, flatPath)
	}

	// Remove errors.
	if err := m.Remove(context.Background(), "missing"); err == nil {
		t.Fatal("missing model removed without error")
	}
	for _, bad := range []string{"", "../x", "a/b", `a\b`, "/abs", "..", "."} {
		if err := m.Remove(context.Background(), bad); err == nil {
			t.Errorf("Remove(%q) accepted invalid name", bad)
		}
	}

	// Remove catalog directory recursively.
	if err := m.Remove(context.Background(), "parakeet-tdt-0.6b-v3"); err != nil {
		t.Fatalf("Remove catalog: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modelDir, "parakeet-tdt-0.6b-v3")); !os.IsNotExist(err) {
		t.Fatalf("catalog dir still exists: %v", err)
	}

	// Remove custom directory.
	if err := m.Remove(context.Background(), "custom-model"); err != nil {
		t.Fatalf("Remove custom: %v", err)
	}
	if _, err := os.Stat(customDir); !os.IsNotExist(err) {
		t.Fatalf("custom dir still exists: %v", err)
	}

	// Remove flat model by name without extension and by full file name.
	if err := m.Remove(context.Background(), "flat-model"); err != nil {
		t.Fatalf("Remove flat: %v", err)
	}
	if _, err := os.Stat(flatPath); !os.IsNotExist(err) {
		t.Fatalf("flat file still exists: %v", err)
	}
	other := filepath.Join(modelDir, "other.gguf")
	if err := os.WriteFile(other, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background(), "other.gguf"); err != nil {
		t.Fatalf("Remove flat by filename: %v", err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatalf("flat file still exists: %v", err)
	}

	// Empty after removing all models.
	if _, err := m.List(context.Background()); err == nil {
		t.Fatal("List after removing all models returned nil error")
	}
}

func TestListRemoveContextCanceled(t *testing.T) {
	m := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("List err = %v, want context.Canceled", err)
	}
	if err := m.Remove(ctx, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Remove err = %v, want context.Canceled", err)
	}
	if err := m.Clear(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Clear err = %v, want context.Canceled", err)
	}
}

func TestClear(t *testing.T) {
	root := t.TempDir()
	modelDir := filepath.Join(root, "models")
	if err := os.MkdirAll(filepath.Join(modelDir, "catalog-model"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "catalog-model", "model.gguf"), []byte("catalog"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "flat.gguf"), []byte("flat"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := New(modelDir)
	if err := m.Clear(context.Background()); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	entries, err := os.ReadDir(modelDir)
	if err != nil {
		t.Fatalf("ReadDir after Clear: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("modelDir entries after Clear = %v, want empty", entries)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("sibling file was removed: %v", err)
	}

	// Clearing an already missing directory is idempotent.
	if err := os.RemoveAll(modelDir); err != nil {
		t.Fatal(err)
	}
	if err := m.Clear(context.Background()); err != nil {
		t.Fatalf("Clear missing dir: %v", err)
	}
	if _, err := os.Stat(modelDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Clear recreated modelDir: %v", err)
	}
}
