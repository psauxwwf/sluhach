package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"sluhach/pkg/stt"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == DaemonArg {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		ready := os.NewFile(3, "ready")
		err := RunDaemon(ctx, os.Args[2], ready, func(Options) (Engine, error) {
			return &fakeEngine{}, nil
		})
		stop()
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeEngine struct {
	mu     sync.Mutex
	loaded string
}

func (f *fakeEngine) Warm(_ context.Context, model string) error {
	if model == "missing" {
		return errors.New("model not found")
	}
	f.mu.Lock()
	f.loaded = model
	f.mu.Unlock()
	return nil
}

func (f *fakeEngine) Loaded() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loaded
}

func (f *fakeEngine) Unload() {
	f.mu.Lock()
	f.loaded = ""
	f.mu.Unlock()
}

func (f *fakeEngine) Recognize(ctx context.Context, model string, wait int, input string, language string) (string, error) {
	if err := f.Warm(ctx, model); err != nil {
		return "", err
	}
	if wait == 55 {
		return "input:" + input, nil
	}
	if wait == 66 {
		return "language:" + language, nil
	}
	if wait == 99 {
		return "", errors.New("recognition failed")
	}
	if wait == 42 {
		time.Sleep(500 * time.Millisecond)
	}
	if wait == 77 {
		<-ctx.Done()
		if errors.Is(context.Cause(ctx), stt.ErrStopRequested) {
			return "stopped:" + model, nil
		}
		return "", ctx.Err()
	}
	return fmt.Sprintf("text:%s:%d", model, wait), nil
}

func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		ModelDir:    t.TempDir(),
		Model:       "model-a",
		IdleTimeout: time.Hour,
	}
}

func serviceDirFor(root string) string {
	return filepath.Join(root, fmt.Sprintf("sluhach-%d", os.Getuid()))
}

func TestBackgroundServiceLifecycle(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := testOptions(t)

	reply, alreadyRunning, err := svc.Start(ctx, opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if alreadyRunning {
		t.Fatal("first start reported already running")
	}
	if reply.PID == 0 || reply.Options.Model != "model-a" || reply.LoadedModel != "model-a" {
		t.Fatalf("start reply: %+v", reply)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()

	serviceDir := serviceDirFor(root)
	socket := filepath.Join(serviceDir, "service.sock")
	checkRemoved := func() {
		t.Helper()
		if _, err := os.Lstat(serviceDir); !os.IsNotExist(err) {
			t.Fatalf("service directory still exists: %v", err)
		}
	}

	info, err := svc.Info(ctx)
	if err != nil || info.PID != reply.PID || info.LoadedModel != "model-a" {
		t.Fatalf("service info: %+v, %v", info, err)
	}
	duplicate, alreadyRunning, err := svc.Start(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "model-b",
		IdleTimeout: time.Minute,
	})
	if err != nil || !alreadyRunning || duplicate.PID != reply.PID || duplicate.Options.Model != "model-a" {
		t.Fatalf("duplicate start: %+v, %v, %v", duplicate, alreadyRunning, err)
	}

	text, err := svc.Recognize(ctx, "", 5, "", "ru")
	if err != nil || text != "text:model-a:5" {
		t.Fatalf("recognize default model: %q, %v", text, err)
	}
	text, err = svc.Recognize(ctx, "model-b", 7, "", "en")
	if err != nil || text != "text:model-b:7" {
		t.Fatalf("recognize selected model: %q, %v", text, err)
	}
	info, err = svc.Info(ctx)
	if err != nil || info.LoadedModel != "model-b" {
		t.Fatalf("info after model switch: %+v, %v", info, err)
	}
	if _, err := svc.Recognize(ctx, "", 99, "", "ru"); err == nil || !strings.Contains(err.Error(), "recognition failed") {
		t.Fatalf("recognize failure: %v", err)
	}
	text, err = svc.Recognize(ctx, "", 55, "custom-mic", "ru")
	if err != nil || text != "input:custom-mic" {
		t.Fatalf("recognize with input: %q, %v", text, err)
	}
	text, err = svc.Recognize(ctx, "", 66, "", "ru")
	if err != nil || text != "language:ru" {
		t.Fatalf("recognize with language: %q, %v", text, err)
	}

	restarted, err := svc.Restart(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "model-c",
		IdleTimeout: time.Minute,
	}, OptionChanges{})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if restarted.PID == reply.PID || restarted.Options.Model != "model-a" ||
		restarted.Options.IdleTimeout != time.Hour || restarted.LoadedModel != "model-a" {
		t.Fatalf("restart preserved options: %+v", restarted)
	}
	restarted, err = svc.Restart(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "model-c",
		IdleTimeout: 2 * time.Minute,
	}, OptionChanges{Model: true, IdleTimeout: true})
	if err != nil {
		t.Fatalf("restart with overrides: %v", err)
	}
	if restarted.Options.Model != "model-c" || restarted.Options.IdleTimeout != 2*time.Minute ||
		restarted.LoadedModel != "model-c" {
		t.Fatalf("restart overrides: %+v", restarted)
	}

	if err := svc.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	checkRemoved()
	if err := svc.Stop(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("second stop: %v", err)
	}
	checkRemoved()

	started, err := svc.Restart(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "model-d",
		IdleTimeout: time.Minute,
	}, OptionChanges{})
	if err != nil {
		t.Fatalf("restart when stopped: %v", err)
	}
	if started.PID == 0 || started.Options.Model != "model-d" || started.LoadedModel != "model-d" {
		t.Fatalf("restart when stopped reply: %+v", started)
	}
	if err := svc.Stop(ctx); err != nil {
		t.Fatalf("stop after restart when stopped: %v", err)
	}
	checkRemoved()

	if err := os.Mkdir(serviceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Start(ctx, opts); err != nil {
		t.Fatalf("start with stale socket: %v", err)
	}
	if err := svc.Stop(ctx); err != nil {
		t.Fatalf("stop with stale socket: %v", err)
	}
	checkRemoved()

	if _, _, err := svc.Start(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "missing",
		IdleTimeout: time.Hour,
	}); err == nil || !strings.Contains(err.Error(), "preload model") {
		t.Fatalf("preload failure: %v", err)
	}
	checkRemoved()

	if _, _, err := svc.Start(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "",
		IdleTimeout: time.Hour,
	}); err == nil {
		t.Fatal("invalid options unexpectedly accepted")
	}

	if _, _, err := svc.Start(ctx, opts); err != nil {
		t.Fatalf("start before failed restart: %v", err)
	}
	if _, err := svc.Restart(ctx, Options{
		ModelDir:    opts.ModelDir,
		Model:       "missing",
		IdleTimeout: time.Hour,
	}, OptionChanges{Model: true}); err == nil {
		t.Fatal("restart with missing model unexpectedly succeeded")
	}
	if _, err := svc.Info(ctx); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("service still running after failed restart: %v", err)
	}
	checkRemoved()
}

func TestModelUnloadsAfterIdleTimeout(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := Options{
		ModelDir:    t.TempDir(),
		Model:       "model-a",
		IdleTimeout: 300 * time.Millisecond,
	}
	reply, _, err := svc.Start(ctx, opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()
	if reply.LoadedModel != "model-a" {
		t.Fatalf("model not preloaded: %+v", reply)
	}
	waitLoaded := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			info, err := svc.Info(ctx)
			if err != nil {
				t.Fatalf("info: %v", err)
			}
			if info.LoadedModel == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("loaded model = %q, want %q", info.LoadedModel, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	waitLoaded("")
	text, err := svc.Recognize(ctx, "", 5, "", "ru")
	if err != nil || text != "text:model-a:5" {
		t.Fatalf("recognize after unload: %q, %v", text, err)
	}
	waitLoaded("")
}

func TestModelStaysLoadedWhileRecognizing(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := Options{
		ModelDir:    t.TempDir(),
		Model:       "model-a",
		IdleTimeout: 200 * time.Millisecond,
	}
	if _, _, err := svc.Start(ctx, opts); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()
	text, err := svc.Recognize(ctx, "", 42, "", "ru")
	if err != nil || text != "text:model-a:42" {
		t.Fatalf("slow recognize: %q, %v", text, err)
	}
	info, err := svc.Info(ctx)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if info.LoadedModel != "model-a" {
		t.Fatalf("model unloaded during recognition: %+v", info)
	}
}

func TestStopRecordingStopsActiveRecognition(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	if _, _, err := svc.Start(ctx, testOptions(t)); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()

	if stopped, err := svc.StopRecording(ctx); err != nil || stopped {
		t.Fatalf("stop when idle = (%v, %v), want (false, nil)", stopped, err)
	}

	type result struct {
		text string
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		text, err := svc.Recognize(ctx, "", 77, "", "ru")
		resultCh <- result{text, err}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		stopped, err := svc.StopRecording(ctx)
		if err != nil {
			t.Fatalf("stop recording: %v", err)
		}
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("recognition did not become active")
		}
		time.Sleep(5 * time.Millisecond)
	}

	res := <-resultCh
	if res.err != nil || res.text != "stopped:model-a" {
		t.Fatalf("active recognition = (%q, %v), want (stopped:model-a, nil)", res.text, res.err)
	}
	if stopped, err := svc.StopRecording(ctx); err != nil || stopped {
		t.Fatalf("stop after recognition = (%v, %v), want (false, nil)", stopped, err)
	}
}

func TestDaemonRemovesDirectoryOnSignal(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	reply, _, err := svc.Start(ctx, testOptions(t))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	serviceDir := serviceDirFor(root)
	if err := syscall.Kill(reply.PID, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := os.Lstat(serviceDir)
		if os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("service directory not removed after SIGTERM: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBackendPreservedOnRestart(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := testOptions(t)
	opts.Backend = "vulkan"

	reply, _, err := svc.Start(ctx, opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()
	if reply.Options.Backend != "vulkan" {
		t.Fatalf("start backend = %q, want vulkan", reply.Options.Backend)
	}

	next := opts
	next.Backend = "cpu"
	restarted, err := svc.Restart(ctx, next, OptionChanges{})
	if err != nil {
		t.Fatalf("restart preserving backend: %v", err)
	}
	if restarted.Options.Backend != "vulkan" {
		t.Fatalf("preserved backend = %q, want vulkan", restarted.Options.Backend)
	}

	restarted, err = svc.Restart(ctx, next, OptionChanges{Backend: true})
	if err != nil {
		t.Fatalf("restart switching backend: %v", err)
	}
	if restarted.Options.Backend != "cpu" {
		t.Fatalf("switched backend = %q, want cpu", restarted.Options.Backend)
	}
}

func TestInputPreservedOnRestart(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := testOptions(t)
	opts.Input = "first-mic"

	reply, _, err := svc.Start(ctx, opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()
	if reply.Options.Input != "first-mic" {
		t.Fatalf("start input = %q, want first-mic", reply.Options.Input)
	}

	next := opts
	next.Input = "second-mic"
	restarted, err := svc.Restart(ctx, next, OptionChanges{})
	if err != nil {
		t.Fatalf("restart preserving input: %v", err)
	}
	if restarted.Options.Input != "first-mic" {
		t.Fatalf("preserved input = %q, want first-mic", restarted.Options.Input)
	}

	restarted, err = svc.Restart(ctx, next, OptionChanges{Input: true})
	if err != nil {
		t.Fatalf("restart switching input: %v", err)
	}
	if restarted.Options.Input != "second-mic" {
		t.Fatalf("switched input = %q, want second-mic", restarted.Options.Input)
	}
}

func TestLanguagePreservedOnRestart(t *testing.T) {
	root := t.TempDir()
	svc := New(root)
	ctx := context.Background()
	opts := testOptions(t)
	opts.Language = "ru"

	reply, _, err := svc.Start(ctx, opts)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		_ = svc.Stop(context.Background())
	}()
	if reply.Options.Language != "ru" {
		t.Fatalf("start language = %q, want ru", reply.Options.Language)
	}

	next := opts
	next.Language = "en"
	restarted, err := svc.Restart(ctx, next, OptionChanges{})
	if err != nil {
		t.Fatalf("restart preserving language: %v", err)
	}
	if restarted.Options.Language != "ru" {
		t.Fatalf("preserved language = %q, want ru", restarted.Options.Language)
	}

	restarted, err = svc.Restart(ctx, next, OptionChanges{Language: true})
	if err != nil {
		t.Fatalf("restart switching language: %v", err)
	}
	if restarted.Options.Language != "en" {
		t.Fatalf("switched language = %q, want en", restarted.Options.Language)
	}
}

func TestServiceDirectoryMustBePrivate(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, fmt.Sprintf("sluhach-%d", os.Getuid()))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := serviceDirAt(root); err == nil {
		t.Fatal("accepted a non-private service directory")
	}
}

func TestCleanupPreservesUnexpectedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-file")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeServiceDir(dir); err == nil {
		t.Fatal("cleanup should fail for non-empty directory")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("unexpected file modified: %q, %v", data, err)
	}
}
