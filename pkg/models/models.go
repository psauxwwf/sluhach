// Package models discovers, downloads and manages local speech recognition
// models.
package models

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sluhach/pkg/fs"

	"github.com/PuerkitoBio/goquery"
)

const (
	defaultBaseURL = "https://alphacephei.com/vosk/models"
	defaultTimeout = 10 * time.Minute
)

// Model describes a speech recognition model.
type Model struct {
	// Lang is the model language or catalog section.
	Lang string
	// Name is the model name.
	Name string
	// Size is the approximate model size from the catalog.
	Size string
	// Desc is a short catalog description.
	Desc string
	// Path is the local filesystem path for installed models.
	Path string
}

// Manager downloads and manages speech recognition models stored in modelDir.
type Manager struct {
	base     string
	modelDir string
	client   *http.Client
}

// New returns a Manager that stores models in modelDir and downloads them from
// the default Vosk catalog. The default HTTP client has a 10 minute timeout and
// honors the standard proxy environment variables.
func New(modelDir string) *Manager {
	return &Manager{
		base:     defaultBaseURL,
		modelDir: modelDir,
		client:   &http.Client{Timeout: defaultTimeout},
	}
}

// Load downloads the zip archive of model, extracts it into the models
// directory and removes the temporary archive. Progress is written to progress
// when it is non-nil and the response size is known.
func (m *Manager) Load(ctx context.Context, model string, progress io.Writer) error {
	if model == "" {
		return errors.New("model name is empty")
	}
	url := fmt.Sprintf("%s/%s.zip", strings.TrimRight(m.base, "/"), model)

	tmp, err := os.CreateTemp(m.modelDir, model+"-*.zip")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	defaultHeaders(req)

	resp, err := m.client.Do(req)
	if err != nil {
		return fmt.Errorf("download model %q: %w", model, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download model %q: unexpected status %s", model, resp.Status)
	}

	if err := copyArchive(tmp, resp, progress); err != nil {
		return fmt.Errorf("download model %q: %w", model, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close model archive: %w", err)
	}
	closed = true

	if err := fs.Unzip(tmpPath, m.modelDir); err != nil {
		return fmt.Errorf("unzip model %q: %w", model, err)
	}
	return nil
}

func copyArchive(dst io.Writer, resp *http.Response, progress io.Writer) error {
	if progress == nil || resp.ContentLength <= 0 {
		if _, err := io.Copy(dst, resp.Body); err != nil {
			return fmt.Errorf("save model archive: %w", err)
		}
		return nil
	}

	total := resp.ContentLength
	buf := make([]byte, 32*1024)
	var downloaded int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := dst.Write(buf[:n]); err != nil {
				return fmt.Errorf("save model archive: %w", err)
			}
			downloaded += int64(n)
			percent := float64(downloaded) * 100 / float64(total)
			if _, err := fmt.Fprintf(progress, "\r⬇️ downloaded: %.1f%% (%d / %d bytes)", percent, downloaded, total); err != nil {
				return fmt.Errorf("write progress: %w", err)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read response body: %w", readErr)
		}
	}
	if _, err := fmt.Fprintln(progress); err != nil {
		return fmt.Errorf("write progress: %w", err)
	}
	return nil
}

// Avail fetches the list of models available for download.
func (m *Manager) Avail(ctx context.Context) ([]Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.base, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	defaultHeaders(req)

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch models page: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch models page: unexpected status %s", resp.Status)
	}
	return parseAvail(io.LimitReader(resp.Body, 5<<20))
}

func parseAvail(r io.Reader) ([]Model, error) {
	doc, err := goquery.NewDocumentFromReader(r)
	if err != nil {
		return nil, fmt.Errorf("parse html: %w", err)
	}

	table := doc.Find("table.table.table-bordered").First()
	if table.Length() == 0 {
		return nil, errors.New("models table not found")
	}

	tbody := table.Find("tbody")
	if tbody.Length() == 0 {
		return nil, errors.New("models content not found")
	}

	var (
		models []Model
		lang   string
	)
	tbody.Find("tr").Each(func(_ int, tr *goquery.Selection) {
		var tds []*goquery.Selection
		tr.Find("td").Each(func(_ int, td *goquery.Selection) {
			if strings.TrimSpace(td.Text()) == "" {
				return
			}
			tds = append(tds, td)
		})
		if len(tds) < 5 {
			if len(tds) > 0 {
				lang = strings.TrimSpace(tds[0].Text())
			}
			return
		}
		models = append(models, Model{
			Lang: strings.TrimSpace(lang),
			Name: strings.TrimSpace(tds[0].Text()),
			Size: strings.TrimSpace(tds[1].Text()),
			Desc: strings.TrimSpace(tds[3].Text()),
		})
	})

	if len(models) == 0 {
		return nil, errors.New("no models found")
	}
	return models, nil
}

// Remove deletes the locally installed model with the given name.
func (m *Manager) Remove(ctx context.Context, model string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	installed, err := fs.List(m.modelDir)
	if err != nil {
		return fmt.Errorf("list models: %w", err)
	}
	if !slices.Contains(installed, model) {
		return fmt.Errorf("model %q does not exist", model)
	}
	if err := fs.Remove(path.Join(m.modelDir, model)); err != nil {
		return fmt.Errorf("remove model %q: %w", model, err)
	}
	return nil
}

// List returns the locally installed models.
func (m *Manager) List(ctx context.Context) ([]Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	names, err := fs.List(m.modelDir)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	if len(names) == 0 {
		return nil, errors.New("no models loaded")
	}
	result := make([]Model, 0, len(names))
	for _, name := range names {
		result = append(result, Model{
			Name: name,
			Path: filepath.Join(m.modelDir, name),
		})
	}
	return result, nil
}

func defaultHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.8,en-US;q=0.5,en;q=0.3")
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Priority", "u=0, i")
}
