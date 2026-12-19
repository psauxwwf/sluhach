// Package models manages the fixed GGUF speech recognition model catalog and
// local installed models.
package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sluhach/pkg/fs"
)

const (
	// DefaultModel is the model used when no model is specified explicitly.
	DefaultModel = "parakeet-tdt-0.6b-v3"

	defaultHFBaseURL     = "https://huggingface.co"
	defaultMirrorBaseURL = "https://blob.handy.computer"
	defaultTimeout       = 10 * time.Minute
	userAgent            = "sluhach"
)

// Capabilities describes the optional features supported by a model.
type Capabilities struct {
	// SupportsStreaming reports whether the model supports streaming inference.
	SupportsStreaming bool
	// SupportsTranslation reports whether the model can translate speech to English.
	SupportsTranslation bool
	// SupportsLanguageDetection reports whether the model detects the spoken language.
	SupportsLanguageDetection bool
	// SupportsTimestamps reports whether the model produces timestamps.
	SupportsTimestamps bool
	// SupportsDiarization reports whether the model supports speaker diarization.
	SupportsDiarization bool
}

// Model describes a speech recognition model from the catalog or a locally
// installed model.
type Model struct {
	// Language is the model language or a short language summary.
	Language string
	// Name is the model identifier (catalog id for catalog models, directory
	// name for directory models, or file name without .gguf for flat models).
	Name string
	// Title is the human-readable model name.
	Title string
	// Size is the human-readable model size.
	Size string
	// Description is a short model description.
	Description string
	// Path is the local filesystem path for installed models.
	Path string
	// Repository is the Hugging Face repository, for example
	// "handy-computer/parakeet-tdt-0.6b-v3-gguf".
	Repository string
	// Revision is the pinned Hugging Face revision (commit hash).
	Revision string
	// Filename is the GGUF file name in the repository.
	Filename string
	// SHA256 is the expected hex-encoded SHA-256 checksum of Filename.
	SHA256 string
	// SizeBytes is the expected size of Filename in bytes.
	SizeBytes int64
	// Languages is the list of supported language codes.
	Languages []string
	// Capabilities describes the supported model features.
	Capabilities Capabilities
}

// Manager downloads and manages speech recognition models stored in modelDir.
type Manager struct {
	modelDir      string
	client        *http.Client
	hfBaseURL     string
	mirrorBaseURL string
	hfCacheDir    string
	catalog       []Model
}

// New returns a Manager that stores models in modelDir. Models are downloaded
// from the fixed catalog, preferring Hugging Face and falling back to the Handy
// mirror. The default HTTP client has a 10 minute timeout and honors the
// standard proxy environment variables.
func New(modelDir string) *Manager {
	return &Manager{
		modelDir:      modelDir,
		client:        &http.Client{Timeout: defaultTimeout},
		hfBaseURL:     defaultHFBaseURL,
		mirrorBaseURL: defaultMirrorBaseURL,
		hfCacheDir:    defaultHFCacheDir(),
	}
}

// Catalog returns a copy of the fixed offline model catalog.
func Catalog() []Model {
	return catalogModels()
}

// Available returns the list of models available for download. It does not perform
// any network requests and returns ctx.Err() when the context is already done.
func (m *Manager) Available(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return Catalog(), nil
}

// Load installs the catalog model with the given name into
// modelDir/<name>/<filename>. If the target file already exists with a matching
// SHA-256 checksum, Load succeeds without any I/O. Models found in the local
// Hugging Face cache are copied without network access; otherwise they are
// downloaded from Hugging Face, falling back to the Handy mirror. Progress is
// written to progress when it is non-nil.
func (m *Manager) Load(ctx context.Context, name string, progress io.Writer) error {
	if name == "" {
		return errors.New("model name is empty")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	model, ok := m.lookupModel(name)
	if !ok {
		return fmt.Errorf("unknown model %q (available: %s)", name, m.catalogNames())
	}

	targetDir := filepath.Join(m.modelDir, model.Name)
	targetPath := filepath.Join(targetDir, model.Filename)

	if info, err := os.Stat(targetPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("model path %q is a directory", targetPath)
		}
		sum, err := fileSHA256(ctx, targetPath)
		if err != nil {
			return fmt.Errorf("verify model %q: %w", name, err)
		}
		if strings.EqualFold(sum, model.SHA256) {
			return nil
		}
		return fmt.Errorf("model %q is corrupted: sha256 mismatch (got %s, want %s); run `sluhach model remove %s` and retry",
			name, sum, model.SHA256, name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat model %q: %w", targetPath, err)
	}

	if cachePath, ok := m.hfCachedFile(model); ok {
		err := m.installFromFile(ctx, cachePath, targetDir, model)
		if err == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("install model %q from HF cache: %w", name, err)
		}
		// A missing, truncated or corrupted cache entry falls through to a
		// network download.
	}

	if err := m.download(ctx, model, targetDir, progress); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("download model %q: %w", name, ctxErr)
		}
		return fmt.Errorf("download model %q: %w", name, err)
	}
	return nil
}

// List returns the locally installed models found in modelDir. Supported
// layouts are:
//   - modelDir/<name>/<file>.gguf (including the catalog layout
//     modelDir/<name>/<name>.gguf);
//   - flat modelDir/<file>.gguf, exposed with the name without the .gguf
//     extension.
//
// Custom GGUF files placed in modelDir are supported and listed alongside
// catalog models. If no models are installed List returns an error.
func (m *Manager) List(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(m.modelDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("no models loaded")
		}
		return nil, fmt.Errorf("list models: %w", err)
	}
	var result []Model
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if entry.IsDir() {
			dir := filepath.Join(m.modelDir, name)
			gguf, ok := m.findModelInDir(dir, name)
			if !ok {
				continue
			}
			result = append(result, m.installedModel(name, gguf))
			continue
		}
		if !hasGGUFExt(name) {
			continue
		}
		modelName := strings.TrimSuffix(name, filepath.Ext(name))
		result = append(result, m.installedModel(modelName, filepath.Join(m.modelDir, name)))
	}
	if len(result) == 0 {
		return nil, errors.New("no models loaded")
	}
	return result, nil
}

// Remove deletes the locally installed model with the given name. name may be
// a catalog/directory name, a flat file name with or without the .gguf
// extension. Path separators and traversal components are rejected.
func (m *Manager) Remove(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateModelName(name); err != nil {
		return err
	}

	dirPath := filepath.Join(m.modelDir, name)
	if info, err := os.Lstat(dirPath); err == nil && info.IsDir() {
		if err := fs.RemoveAll(dirPath); err != nil {
			return fmt.Errorf("remove model %q: %w", name, err)
		}
		return nil
	}

	candidates := []string{dirPath}
	if !hasGGUFExt(name) {
		candidates = append(candidates, dirPath+".gguf")
	}
	for _, candidate := range candidates {
		_, err := os.Lstat(candidate)
		if err == nil {
			if err := os.Remove(candidate); err != nil {
				return fmt.Errorf("remove model %q: %w", name, err)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat model %q: %w", name, err)
		}
	}
	return fmt.Errorf("model %q does not exist", name)
}

// Clear removes all entries from modelDir, including downloaded catalog
// models, custom GGUF files and temporary download files. The directory itself
// is left in place; a missing modelDir is not an error.
func (m *Manager) Clear(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(m.modelDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("list models: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fs.RemoveAll(filepath.Join(m.modelDir, entry.Name())); err != nil {
			return fmt.Errorf("remove model %q: %w", entry.Name(), err)
		}
	}
	return nil
}

func (m *Manager) download(ctx context.Context, model Model, targetDir string, progress io.Writer) error {
	hfURL := fmt.Sprintf("%s/%s/resolve/%s/%s",
		strings.TrimRight(m.hfBaseURL, "/"), model.Repository, model.Revision, model.Filename)
	hfErr := m.downloadFrom(ctx, hfURL, model, targetDir, progress)
	if hfErr == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	mirrorURL := fmt.Sprintf("%s/%s/%s/%s",
		strings.TrimRight(m.mirrorBaseURL, "/"), model.Repository, model.Revision, model.Filename)
	mirrorErr := m.downloadFrom(ctx, mirrorURL, model, targetDir, progress)
	if mirrorErr == nil {
		return nil
	}
	return fmt.Errorf("primary source: %v; mirror: %w", hfErr, mirrorErr)
}

func (m *Manager) downloadFrom(ctx context.Context, url string, model Model, targetDir string, progress io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create model dir: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %s from %s", resp.Status, url)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = model.SizeBytes
	}
	tmp, err := os.CreateTemp(targetDir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	sum, _, err := copyHash(ctx, tmp, resp.Body, total, progress)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if !strings.EqualFold(sum, model.SHA256) {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", sum, model.SHA256)
	}
	if err := os.Rename(tmpPath, filepath.Join(targetDir, model.Filename)); err != nil {
		return fmt.Errorf("rename model file: %w", err)
	}
	return nil
}

func (m *Manager) installFromFile(ctx context.Context, srcPath, targetDir string, model Model) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open cached model: %w", err)
	}
	defer src.Close()

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create model dir: %w", err)
	}
	tmp, err := os.CreateTemp(targetDir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	sum, _, err := copyHash(ctx, tmp, src, 0, nil)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if !strings.EqualFold(sum, model.SHA256) {
		return fmt.Errorf("cached model sha256 mismatch: got %s, want %s", sum, model.SHA256)
	}
	if err := os.Rename(tmpPath, filepath.Join(targetDir, model.Filename)); err != nil {
		return fmt.Errorf("rename model file: %w", err)
	}
	return nil
}

func (m *Manager) hfCachedFile(model Model) (string, bool) {
	if m.hfCacheDir == "" {
		return "", false
	}
	repoDir := "models--" + strings.ReplaceAll(model.Repository, "/", "--")
	path := filepath.Join(m.hfCacheDir, repoDir, "snapshots", model.Revision, model.Filename)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", false
	}
	return path, true
}

func defaultHFCacheDir() string {
	if dir := strings.TrimSpace(os.Getenv("HF_HUB_CACHE")); dir != "" {
		return dir
	}
	if home := strings.TrimSpace(os.Getenv("HF_HOME")); home != "" {
		return filepath.Join(home, "hub")
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(userHome, ".cache", "huggingface", "hub")
}

func fileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum, _, err := copyHash(ctx, io.Discard, f, 0, nil)
	return sum, err
}

func copyHash(ctx context.Context, dst io.Writer, src io.Reader, total int64, progress io.Writer) (string, int64, error) {
	h := sha256.New()
	buf := make([]byte, 32*1024)
	var downloaded int64
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return "", 0, fmt.Errorf("write model file: %w", err)
			}
			_, _ = h.Write(buf[:n])
			downloaded += int64(n)
			if progress != nil {
				var err error
				if total > 0 {
					percent := float64(downloaded) * 100 / float64(total)
					_, err = fmt.Fprintf(progress, "\rdownloaded: %.1f%% (%d / %d bytes)", percent, downloaded, total)
				} else {
					_, err = fmt.Fprintf(progress, "\rdownloaded: %d bytes", downloaded)
				}
				if err != nil {
					return "", 0, fmt.Errorf("write progress: %w", err)
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", 0, fmt.Errorf("read model data: %w", readErr)
		}
	}
	if progress != nil {
		if _, err := fmt.Fprintln(progress); err != nil {
			return "", 0, fmt.Errorf("write progress: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), downloaded, nil
}

func (m *Manager) lookupModel(name string) (Model, bool) {
	for _, model := range m.availableModels() {
		if model.Name == name {
			return model, true
		}
	}
	return Model{}, false
}

func (m *Manager) availableModels() []Model {
	if m.catalog != nil {
		return m.catalog
	}
	return catalogModels()
}

func (m *Manager) catalogNames() string {
	models := m.availableModels()
	names := make([]string, 0, len(models))
	for _, model := range models {
		names = append(names, model.Name)
	}
	return strings.Join(names, ", ")
}

func (m *Manager) installedModel(name, path string) Model {
	if model, ok := m.lookupModel(name); ok {
		model.Name = name
		model.Path = path
		return model
	}
	model := Model{Name: name, Path: path}
	if info, err := os.Stat(path); err == nil {
		model.Size = formatSize(info.Size())
	}
	return model
}

func (m *Manager) findModelInDir(dir, name string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	var ggufs []string
	for _, entry := range entries {
		if entry.IsDir() || !hasGGUFExt(entry.Name()) {
			continue
		}
		ggufs = append(ggufs, filepath.Join(dir, entry.Name()))
	}
	if len(ggufs) == 0 {
		return "", false
	}
	preferred := []string{name + ".gguf"}
	if model, ok := m.lookupModel(name); ok {
		preferred = append(preferred, model.Filename)
	}
	for _, want := range preferred {
		for _, path := range ggufs {
			if filepath.Base(path) == want {
				return path, true
			}
		}
	}
	return ggufs[0], true
}

func validateModelName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("model name is empty")
	}
	if filepath.IsAbs(name) ||
		strings.ContainsAny(name, `/\`) ||
		strings.Contains(name, "..") ||
		strings.ContainsRune(name, 0) ||
		name == "." {
		return fmt.Errorf("invalid model name %q", name)
	}
	return nil
}

func hasGGUFExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".gguf")
}

func formatSize(n int64) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}
