// Package models manages the TinyASR model catalog and local model files.
package models

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultModel is the model used when no model is specified explicitly.
	DefaultModel = "en-ru-uk"

	// VADFile is the Silero VAD ONNX file stored in the model directory.
	VADFile = "silero_vad.onnx"
	// LIDFile is the tinylid language identification model stored in the model
	// directory.
	LIDFile = "tinylid.bin"

	// TinyASRRevision pins the TinyASR source and model files.
	TinyASRRevision = "39021c5372df3d311c9968583c60331e03ab097b"

	modelExt  = ".tzf"
	userAgent = "sluhach"
)

const defaultBaseURL = "https://raw.githubusercontent.com/dkaraush/tinyasr/" + TinyASRRevision + "/models/"

// Model describes one speech recognition model.
type Model struct {
	// Name is the catalog name and model file stem.
	Name string
	// Path is the local file path for installed models.
	Path string
	// Languages lists the language codes supported by the model.
	Languages []string
	// SizeBytes is the compressed download size.
	SizeBytes int64
	// Size is a human-readable download size.
	Size string
}

// Catalog returns an independent copy of the built-in model catalog.
func Catalog() []Model {
	models := catalogModels()
	out := make([]Model, len(models))
	for i, model := range models {
		out[i] = cloneModel(model)
	}
	return out
}

func cloneModel(model Model) Model {
	model.Languages = append([]string(nil), model.Languages...)
	return model
}

// Manager downloads and manages TinyASR models in a local directory.
type Manager struct {
	modelDir string
	client   *http.Client
	baseURL  string
}

// New returns a model manager for modelDir.
func New(modelDir string) *Manager {
	return &Manager{
		modelDir: modelDir,
		client:   &http.Client{Timeout: 10 * time.Minute},
		baseURL:  defaultBaseURL,
	}
}

// ModelPath resolves a model argument to an existing .tzf file. name may be a
// path to a .tzf file or a catalog name stored as <modelDir>/<name>.tzf.
func ModelPath(modelDir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("model name is empty")
	}
	if isPathLike(name) {
		info, err := os.Stat(name)
		if err != nil {
			return "", fmt.Errorf("model path %q: %w", name, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("model path %q is a directory", name)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("model path %q is not a regular file", name)
		}
		return name, nil
	}
	file := name
	if !strings.EqualFold(filepath.Ext(file), modelExt) {
		file += modelExt
	}
	path := filepath.Join(modelDir, file)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("model %q not found in %q (run: sluhach models load %s)", name, modelDir, name)
		}
		return "", fmt.Errorf("stat model %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("model path %q is not a regular file", path)
	}
	return path, nil
}

func isPathLike(name string) bool {
	return filepath.IsAbs(name) ||
		strings.HasPrefix(name, ".") ||
		strings.ContainsRune(name, filepath.Separator)
}

// Available lists models available for download.
func (m *Manager) Available(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return Catalog(), nil
}

// List returns installed models in the model directory.
func (m *Manager) List(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(m.modelDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read model dir %q: %w", m.modelDir, err)
	}
	var list []Model
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), modelExt) {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		list = append(list, Model{
			Name: name,
			Path: filepath.Join(m.modelDir, entry.Name()),
		})
	}
	return list, nil
}

// Load downloads a catalog model and the shared VAD and language models into
// the model directory. Already installed files are skipped.
func (m *Manager) Load(ctx context.Context, name string, progress io.Writer) error {
	model, ok := findCatalogModel(name)
	if !ok {
		return fmt.Errorf("unknown model %q (run: sluhach models available)", name)
	}
	if err := os.MkdirAll(m.modelDir, 0o755); err != nil {
		return fmt.Errorf("create model dir %q: %w", m.modelDir, err)
	}

	modelFile := model.Name + modelExt
	if err := m.ensureFile(ctx, modelFile+".gz", filepath.Join(m.modelDir, modelFile), progress); err != nil {
		return fmt.Errorf("load model %q: %w", name, err)
	}
	if err := m.ensureFile(ctx, VADFile+".gz", filepath.Join(m.modelDir, VADFile), progress); err != nil {
		return fmt.Errorf("load VAD model: %w", err)
	}
	if err := m.ensureFile(ctx, LIDFile+".gz", filepath.Join(m.modelDir, LIDFile), progress); err != nil {
		return fmt.Errorf("load language model: %w", err)
	}
	return nil
}

func findCatalogModel(name string) (Model, bool) {
	for _, model := range catalogModels() {
		if model.Name == name {
			return model, true
		}
	}
	return Model{}, false
}

func (m *Manager) ensureFile(ctx context.Context, source, target string, progress io.Writer) error {
	if info, err := os.Stat(target); err == nil {
		if info.Mode().IsRegular() {
			return nil
		}
		return fmt.Errorf("%q is not a regular file", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %q: %w", target, err)
	}
	if p := progress; p != nil {
		if _, err := fmt.Fprintf(p, "download %s\n", strings.TrimSuffix(source, ".gz")); err != nil {
			return fmt.Errorf("write progress: %w", err)
		}
	}
	return m.downloadGzip(ctx, source, target)
}

func (m *Manager) downloadGzip(ctx context.Context, source, target string) error {
	url := m.baseURL + source
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: unexpected status %s", url, resp.Status)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	defer gz.Close()

	tmp, err := os.CreateTemp(m.modelDir, "."+filepath.Base(target)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := io.Copy(tmp, gz); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("decompress %s: %w", url, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("install %q: %w", target, err)
	}
	return nil
}

// Remove deletes a locally installed model.
func (m *Manager) Remove(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := ModelPath(m.modelDir, name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove model %q: %w", path, err)
	}
	return nil
}

// Clear removes all files from the model directory, keeping the directory
// itself.
func (m *Manager) Clear(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(m.modelDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read model dir %q: %w", m.modelDir, err)
	}
	for _, entry := range entries {
		path := filepath.Join(m.modelDir, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove %q: %w", path, err)
		}
	}
	return nil
}
