// Package fs provides small filesystem helpers for files, directories and zip
// archives.
package fs

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Exists returns nil if path exists and an error from os.Stat otherwise.
func Exists(path string) error {
	_, err := os.Stat(path)
	return err
}

// CreateDirs creates path and any missing parent directories.
func CreateDirs(path string) error {
	return os.MkdirAll(path, 0o755)
}

// List returns the names of the entries in path.
func List(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(entries))
	for _, e := range entries {
		result = append(result, e.Name())
	}
	return result, nil
}

// Remove removes path and its contents.
func Remove(path string) error {
	return os.RemoveAll(path)
}

// Unzip extracts the zip archive src into dest. Entries that would escape dest
// are rejected.
func Unzip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	defer r.Close()

	for _, f := range r.File {
		fpath := filepath.Join(dest, f.Name)

		// защита от Zip Slip
		if !strings.HasPrefix(fpath, filepath.Clean(dest)+string(os.PathSeparator)) {
			return fmt.Errorf("illegal file path: %s", fpath)
		}

		if f.FileInfo().IsDir() {
			if err := CreateDirs(fpath); err != nil {
				return fmt.Errorf("create dir %s: %w", fpath, err)
			}
			continue
		}

		if err := CreateDirs(filepath.Dir(fpath)); err != nil {
			return fmt.Errorf("create dir %s: %w", filepath.Dir(fpath), err)
		}

		if err := extractFile(f, fpath); err != nil {
			return err
		}
	}

	return nil
}

func extractFile(f *zip.File, fpath string) error {
	dstFile, err := os.OpenFile(fpath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
	if err != nil {
		return fmt.Errorf("create file %s: %w", fpath, err)
	}
	defer dstFile.Close()

	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("open file in zip %s: %w", f.Name, err)
	}
	defer rc.Close()

	if _, err := io.Copy(dstFile, rc); err != nil {
		return fmt.Errorf("copy file %s: %w", fpath, err)
	}
	if err := dstFile.Close(); err != nil {
		return fmt.Errorf("close file %s: %w", fpath, err)
	}
	return nil
}
