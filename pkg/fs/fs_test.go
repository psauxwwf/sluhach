package fs

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func makeZipFile(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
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
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnzip(t *testing.T) {
	src := makeZipFile(t, map[string]string{
		"model/file.txt": "content",
		"top.txt":        "top",
	})
	dest := t.TempDir()
	if err := Unzip(src, dest); err != nil {
		t.Fatalf("Unzip: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "model", "file.txt"))
	if err != nil || string(data) != "content" {
		t.Fatalf("nested file = %q, err %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(dest, "top.txt"))
	if err != nil || string(data) != "top" {
		t.Fatalf("top file = %q, err %v", data, err)
	}
}

func TestUnzipRejectsZipSlip(t *testing.T) {
	src := makeZipFile(t, map[string]string{
		"../evil.txt": "evil",
	})
	dest := t.TempDir()
	if err := Unzip(src, dest); err == nil {
		t.Fatal("zip slip entry accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("evil file created: %v", err)
	}
}

func TestHelpers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := CreateDirs(dir); err != nil {
		t.Fatalf("CreateDirs: %v", err)
	}
	if err := Exists(dir); err != nil {
		t.Fatalf("Exists: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := List(dir)
	if err != nil || len(list) != 1 || list[0] != "file" {
		t.Fatalf("List = %v, %v", list, err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := Exists(dir); err == nil {
		t.Fatal("Exists returned nil after Remove")
	}
}
