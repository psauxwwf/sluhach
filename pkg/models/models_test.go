package models

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestParseAvail(t *testing.T) {
	validTable := `<html><body>
<table class="table table-bordered"><tbody>
<tr><td>Small models</td><td></td><td></td><td></td><td></td></tr>
<tr><td> model-a </td><td> 40M </td><td>x</td><td> desc a </td><td>link</td></tr>
<tr><td></td><td></td><td></td><td></td><td></td></tr>
<tr><td>model-b</td><td>1G</td><td>x</td><td>desc b</td><td>link</td></tr>
<tr><td>Big models</td><td></td><td></td><td></td><td></td></tr>
<tr><td>model-c</td><td>2G</td><td>x</td><td>desc c</td><td>link</td></tr>
</tbody></table></body></html>`

	tests := []struct {
		name    string
		html    string
		want    []Model
		wantErr string
	}{
		{
			name: "grouped rows",
			html: validTable,
			want: []Model{
				{Lang: "Small models", Name: "model-a", Size: "40M", Desc: "desc a"},
				{Lang: "Small models", Name: "model-b", Size: "1G", Desc: "desc b"},
				{Lang: "Big models", Name: "model-c", Size: "2G", Desc: "desc c"},
			},
		},
		{
			name:    "missing table",
			html:    `<html><body><table class="other"></table></body></html>`,
			wantErr: "models table not found",
		},
		{
			name:    "missing tbody",
			html:    `<html><body><table class="table table-bordered"></table></body></html>`,
			wantErr: "models content not found",
		},
		{
			name:    "empty tbody",
			html:    `<html><body><table class="table table-bordered"><tbody></tbody></table></body></html>`,
			wantErr: "no models found",
		},
		{
			name:    "only language rows",
			html:    `<html><body><table class="table table-bordered"><tbody><tr><td>Lang</td></tr></tbody></table></body></html>`,
			wantErr: "no models found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseAvail(strings.NewReader(tt.html))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d models, want %d", len(got), len(tt.want))
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("model[%d] = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestAvailWithServer(t *testing.T) {
	const page = `<html><body><table class="table table-bordered"><tbody>
<tr><td>English</td></tr>
<tr><td>model-a</td><td>40M</td><td>x</td><td>desc a</td><td>link</td></tr>
</tbody></table></body></html>`

	var gotUserAgent string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserAgent = r.UserAgent()
		_, _ = fmt.Fprint(w, page)
	}))
	defer ts.Close()

	m := New(t.TempDir())
	m.base = ts.URL
	m.client = ts.Client()

	got, err := m.Avail(context.Background())
	if err != nil {
		t.Fatalf("Avail: %v", err)
	}
	if len(got) != 1 || got[0].Name != "model-a" || got[0].Lang != "English" {
		t.Fatalf("unexpected models: %+v", got)
	}
	if !strings.HasPrefix(gotUserAgent, "Mozilla/5.0") {
		t.Fatalf("User-Agent = %q", gotUserAgent)
	}
}

func TestAvailStatusError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	m := New(t.TempDir())
	m.base = ts.URL
	m.client = ts.Client()

	if _, err := m.Avail(context.Background()); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestAvailContextCanceled(t *testing.T) {
	m := New(t.TempDir())
	m.base = "http://127.0.0.1:1"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Avail(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLoadWithServer(t *testing.T) {
	archive := makeZip(t, map[string]string{
		"model-a/README":   "hello",
		"model-a/sub/file": "data",
	})

	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
		_, _ = w.Write(archive)
	}))
	defer ts.Close()

	modelDir := t.TempDir()
	m := New(modelDir)
	m.base = ts.URL
	m.client = ts.Client()

	var progress bytes.Buffer
	if err := m.Load(context.Background(), "model-a", &progress); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if gotPath != "/model-a.zip" {
		t.Fatalf("request path = %q", gotPath)
	}
	data, err := os.ReadFile(filepath.Join(modelDir, "model-a", "sub", "file"))
	if err != nil || string(data) != "data" {
		t.Fatalf("extracted file = %q, err %v", data, err)
	}
	if !strings.Contains(progress.String(), "downloaded") {
		t.Fatalf("progress = %q", progress.String())
	}
	entries, err := os.ReadDir(modelDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".zip") {
			t.Fatalf("temporary archive left behind: %s", e.Name())
		}
	}
}

func TestLoadErrors(t *testing.T) {
	const broken = "not-a-zip"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad.zip" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(broken)))
		_, _ = w.Write([]byte(broken))
	}))
	defer ts.Close()

	m := New(t.TempDir())
	m.base = ts.URL
	m.client = ts.Client()

	if err := m.Load(context.Background(), "", nil); err == nil {
		t.Fatal("empty model name accepted")
	}
	if err := m.Load(context.Background(), "bad", nil); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("status error = %v", err)
	}
	if err := m.Load(context.Background(), "broken", nil); err == nil || !strings.Contains(err.Error(), "unzip") {
		t.Fatalf("unzip error = %v", err)
	}
}

func TestLoadContextCanceled(t *testing.T) {
	m := New(t.TempDir())
	m.base = "http://127.0.0.1:1"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.Load(ctx, "model-a", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestListAndRemove(t *testing.T) {
	modelDir := t.TempDir()
	m := New(modelDir)

	if _, err := m.List(context.Background()); err == nil {
		t.Fatal("empty model dir listed without error")
	}
	for _, name := range []string{"model-a", "model-b"} {
		if err := os.Mkdir(filepath.Join(modelDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 || list[0].Name != "model-a" || list[1].Name != "model-b" {
		t.Fatalf("unexpected list: %+v", list)
	}
	if err := m.Remove(context.Background(), "missing"); err == nil {
		t.Fatal("missing model removed without error")
	}
	if err := m.Remove(context.Background(), "model-a"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modelDir, "model-a")); !os.IsNotExist(err) {
		t.Fatalf("model-a still exists: %v", err)
	}
}
