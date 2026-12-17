package stt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const modelFileExt = ".gguf"

// resolveModelPath resolves a model argument to an existing .gguf file. name
// may be:
//   - an absolute or relative path (contains a path separator or starts with
//     "."), pointing to a .gguf file or a directory with a single .gguf file;
//   - a model name: modelDir/<name> (file, or directory with one .gguf file
//     or <name>.gguf);
//   - a flat modelDir/<name>.gguf file.
func resolveModelPath(modelDir, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("model name is empty")
	}

	if isPathLike(name) {
		return resolveExistingModelPath(name)
	}

	// modelDir/<name>
	candidate := filepath.Join(modelDir, name)
	info, err := os.Stat(candidate)
	if err == nil {
		if info.IsDir() {
			return resolveModelDir(candidate, preferredModelFile(name))
		}
		if err := validateModelFile(candidate, info); err != nil {
			return "", err
		}
		return candidate, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat model %q: %w", candidate, err)
	}

	// Flat layout: modelDir/<name>.gguf.
	if !hasModelExt(name) {
		flat := filepath.Join(modelDir, name+modelFileExt)
		info, err := os.Stat(flat)
		if err == nil {
			if err := validateModelFile(flat, info); err != nil {
				return "", err
			}
			return flat, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("stat model %q: %w", flat, err)
		}
		return "", fmt.Errorf("model %q not found in %q (tried %q and %q)", name, modelDir, candidate, flat)
	}
	return "", fmt.Errorf("model %q not found in %q (tried %q)", name, modelDir, candidate)
}

func resolveExistingModelPath(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("model path %q: %w", path, err)
	}
	if info.IsDir() {
		return resolveModelDir(path, preferredModelFile(filepath.Base(filepath.Clean(path))))
	}
	if err := validateModelFile(path, info); err != nil {
		return "", err
	}
	return path, nil
}

func resolveModelDir(dir, preferred string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read model dir %q: %w", dir, err)
	}
	var ggufs []string
	for _, entry := range entries {
		if entry.IsDir() || !hasModelExt(entry.Name()) {
			continue
		}
		ggufs = append(ggufs, filepath.Join(dir, entry.Name()))
	}
	if len(ggufs) == 0 {
		return "", fmt.Errorf("model directory %q contains no %s files", dir, modelFileExt)
	}
	if len(ggufs) == 1 {
		return validateResolvedModelPath(ggufs[0])
	}
	if preferred != "" {
		for _, path := range ggufs {
			if filepath.Base(path) == preferred {
				return validateResolvedModelPath(path)
			}
		}
	}
	names := make([]string, 0, len(ggufs))
	for _, path := range ggufs {
		names = append(names, filepath.Base(path))
	}
	return "", fmt.Errorf("model directory %q contains multiple %s files (%s); specify one explicitly",
		dir, modelFileExt, strings.Join(names, ", "))
}

func validateResolvedModelPath(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat model %q: %w", path, err)
	}
	if err := validateModelFile(path, info); err != nil {
		return "", err
	}
	return path, nil
}

func validateModelFile(path string, info os.FileInfo) error {
	if info.IsDir() {
		return fmt.Errorf("model path %q is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("model path %q is not a regular file", path)
	}
	if !hasModelExt(path) {
		return fmt.Errorf("model file %q must have %s extension", path, modelFileExt)
	}
	return nil
}

func isPathLike(name string) bool {
	return filepath.IsAbs(name) ||
		strings.HasPrefix(name, ".") ||
		strings.ContainsRune(name, filepath.Separator)
}

func hasModelExt(name string) bool {
	return strings.EqualFold(filepath.Ext(name), modelFileExt)
}

func preferredModelFile(name string) string {
	if hasModelExt(name) {
		return name
	}
	return name + modelFileExt
}
