//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	modelName = "en-ru-uk"
	timeout   = 5 * time.Minute
)

// testEnv runs the tinyasr binary with an isolated config, home and model
// directory.
type testEnv struct {
	t          *testing.T
	bin        string
	root       string
	home       string
	configHome string
	modelDir   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	bin := strings.TrimSpace(os.Getenv("TINYASR_BIN"))
	if bin == "" {
		t.Fatal("TINYASR_BIN is not set (run task test:e2e)")
	}
	absBin, err := filepath.Abs(bin)
	if err != nil {
		t.Fatalf("resolve TINYASR_BIN %q: %v", bin, err)
	}
	if info, err := os.Stat(absBin); err != nil {
		t.Fatalf("TINYASR_BIN %q: %v", absBin, err)
	} else if info.IsDir() {
		t.Fatalf("TINYASR_BIN %q is a directory", absBin)
	}
	root := t.TempDir()
	return &testEnv{
		t:          t,
		bin:        absBin,
		root:       root,
		home:       filepath.Join(root, "home"),
		configHome: filepath.Join(root, "config"),
		modelDir:   filepath.Join(root, "models"),
	}
}

func (e *testEnv) environ(extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+4)
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		switch name {
		case "HOME", "XDG_CONFIG_HOME", "ALSA_CONFIG_PATH":
			continue
		}
		if strings.HasPrefix(name, "TINYASR_") {
			continue
		}
		env = append(env, item)
	}
	env = append(env,
		"HOME="+e.home,
		"XDG_CONFIG_HOME="+e.configHome,
		"TINYASR_MODEL_DIR="+e.modelDir,
		"TINYASR_CLIP=false",
		"TINYASR_TYPING=false",
	)
	return append(env, extra...)
}

func (e *testEnv) run(t *testing.T, extraEnv []string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.bin, args...)
	cmd.Env = e.environ(extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("tinyasr %s: %v\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func TestModelsLifecycle(t *testing.T) {
	e := newTestEnv(t)

	help := e.run(t, nil, "--help")
	for _, want := range []string{"reco", "models", "clear"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help missing %q:\n%s", want, help)
		}
	}

	available := e.run(t, nil, "models", "available")
	for _, want := range []string{modelName, "en, ru, uk"} {
		if !strings.Contains(available, want) {
			t.Fatalf("models available missing %q:\n%s", want, available)
		}
	}

	list := e.run(t, nil, "models", "list")
	if !strings.Contains(list, "Name") {
		t.Fatalf("models list missing header:\n%s", list)
	}

	loaded := e.run(t, nil, "models", "load", modelName)
	for _, want := range []string{
		"download " + modelName + ".tzf",
		"download silero_vad.onnx",
		"download tinylid.bin",
	} {
		if !strings.Contains(loaded, want) {
			t.Fatalf("models load output missing %q:\n%s", want, loaded)
		}
	}
	for _, file := range []string{modelName + ".tzf", "silero_vad.onnx", "tinylid.bin"} {
		path := filepath.Join(e.modelDir, file)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("installed file %q: %v", path, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			t.Fatalf("installed file %q is not a non-empty regular file", path)
		}
	}

	again := e.run(t, nil, "models", "load", modelName)
	if strings.Contains(again, "download") {
		t.Fatalf("second models load downloaded files again:\n%s", again)
	}

	list = e.run(t, nil, "models", "list")
	if !strings.Contains(list, modelName) || !strings.Contains(list, filepath.Join(e.modelDir, modelName+".tzf")) {
		t.Fatalf("models list missing installed model:\n%s", list)
	}

	e.run(t, nil, "models", "remove", modelName)
	if _, err := os.Stat(filepath.Join(e.modelDir, modelName+".tzf")); !os.IsNotExist(err) {
		t.Fatalf("model file still exists after remove: %v", err)
	}

	e.run(t, nil, "clear")
	entries, err := os.ReadDir(e.modelDir)
	if err != nil {
		t.Fatalf("read model dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("model dir not empty after clear: %v", entries)
	}
}

func TestRecognizeEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ALSA file capture is Linux-only")
	}
	e := newTestEnv(t)
	e.run(t, nil, "models", "load", modelName)

	// testdata/ru-it.raw is Russian speech with mixed IT terminology:
	// "Сегодня мы настроим сервер на Linux, запустим контейнер Docker,
	// подключимся по SSH и проверим API через Python." followed by 3 s of
	// silence. It was generated with Piper voice ru_RU-irina-medium.
	fixture, err := filepath.Abs(filepath.Join("testdata", "ru-it.raw"))
	if err != nil {
		t.Fatalf("resolve fixture path: %v", err)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Fatalf("fixture %q: %v", fixture, err)
	}
	alsaConfig := writeALSAConfig(t, e.root, fixture)
	extraEnv := []string{"ALSA_CONFIG_PATH=" + alsaConfig}

	inputs := e.run(t, extraEnv, "reco", "--list-inputs")
	if !strings.Contains(inputs, "e2e") {
		t.Fatalf("listed inputs missing virtual e2e device:\n%s", inputs)
	}

	for _, language := range []string{"ru", "auto"} {
		t.Run("language="+language, func(t *testing.T) {
			out := e.run(t, extraEnv,
				"reco",
				"--input", "e2e",
				"--language", language,
				"--wait", "1",
				"--no-paste",
			)
			assertRecognized(t, out)
		})
	}
}

// writeALSAConfig creates an ALSA configuration whose "e2e" capture device
// reads raw 16 kHz mono signed 16-bit PCM from rawPath via the file plugin.
func writeALSAConfig(t *testing.T, dir, rawPath string) string {
	t.Helper()
	base := strings.TrimSpace(os.Getenv("ALSA_CONFIG_PATH"))
	if base == "" {
		for _, candidate := range []string{"/usr/share/alsa/alsa.conf", "/etc/alsa/alsa.conf"} {
			if _, err := os.Stat(candidate); err == nil {
				base = candidate
				break
			}
		}
	}
	if base == "" {
		t.Skip("system ALSA configuration not found")
	}
	conf := filepath.Join(dir, "alsa.conf")
	content := fmt.Sprintf(`pcm.e2e {
    type file
    slave.pcm "null"
    file "/dev/null"
    infile %q
    format "raw"
}
`, rawPath)
	if err := os.WriteFile(conf, []byte(content), 0o600); err != nil {
		t.Fatalf("write ALSA config: %v", err)
	}
	return base + ":" + conf
}

func assertRecognized(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		t.Fatalf("reco output lines = %d, want at least 2:\n%s", len(lines), out)
	}
	if !strings.Contains(lines[0], "listening") {
		t.Fatalf("first output line = %q, want listening", lines[0])
	}
	text := strings.ToLower(strings.Join(lines[1:], " "))
	if !strings.Contains(text, "сегодня мы настроим сервер на linux") {
		t.Fatalf("recognized text = %q, want Russian phrase", text)
	}
	for _, want := range []string{"контейнер", "api", "python"} {
		if !strings.Contains(text, want) {
			t.Fatalf("recognized text = %q, missing %q", text, want)
		}
	}
	if strings.Contains(out, "text copied to clipboard") {
		t.Fatalf("unexpected clipboard message with --no-paste:\n%s", out)
	}
	if strings.Contains(out, "paste is not available") {
		t.Fatalf("unexpected paste message with typing disabled:\n%s", out)
	}
}
