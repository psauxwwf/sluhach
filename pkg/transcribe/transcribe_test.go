package transcribe

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBackend(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    Backend
		wantErr bool
	}{
		{name: "auto", in: "auto", want: BackendAuto},
		{name: "cpu", in: "cpu", want: BackendCPU},
		{name: "vulkan", in: "vulkan", want: BackendVulkan},
		{name: "cuda", in: "cuda", want: BackendCUDA},
		{name: "metal", in: "metal", want: BackendMetal},
		{name: "uppercase", in: "CPU", want: BackendCPU},
		{name: "mixed case and spaces", in: "  Vulkan  ", want: BackendVulkan},
		{name: "empty", in: "", wantErr: true},
		{name: "blank", in: "   ", wantErr: true},
		{name: "unknown", in: "opencl", wantErr: true},
		{name: "cpu accel not supported", in: "cpu_accel", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseBackend(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseBackend(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("ParseBackend(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestABIAndVersion(t *testing.T) {
	if err := globalInit(); err != nil {
		t.Fatalf("globalInit() error = %v", err)
	}
	if err := verifyABI(); err != nil {
		t.Fatalf("verifyABI() error = %v", err)
	}
	if got := Version(); got != "0.6.0" {
		t.Fatalf("Version() = %q, want %q", got, "0.6.0")
	}
	if got := VersionCommit(); got == "" {
		t.Fatal("VersionCommit() is empty")
	}
}

func TestInitBackend(t *testing.T) {
	if err := Init(BackendCPU); err != nil {
		t.Fatalf("Init(BackendCPU) error = %v", err)
	}
	if err := Init(BackendCPU); err != nil {
		t.Fatalf("second Init(BackendCPU) error = %v", err)
	}
	if err := Init(BackendVulkan); err == nil {
		t.Fatal("Init(BackendVulkan) after CPU succeeded, want error")
	} else if !strings.Contains(err.Error(), "already initialized") {
		t.Fatalf("Init(BackendVulkan) error = %v, want already initialized context", err)
	}
	if err := Init(Backend("bogus")); err == nil {
		t.Fatal("Init(bogus) succeeded, want error")
	}
}

func TestLoadModelValidation(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.gguf")
	tests := []struct {
		name    string
		path    string
		wantSub string
	}{
		{name: "empty path", path: "", wantSub: "path is empty"},
		{name: "missing file", path: missing, wantSub: "stat model"},
		{name: "directory", path: dir, wantSub: "is a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model, err := LoadModel(tt.path)
			if err == nil {
				model.Free()
				t.Fatalf("LoadModel(%q) succeeded, want error", tt.path)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("LoadModel(%q) error = %v, want substring %q", tt.path, err, tt.wantSub)
			}
		})
	}
}

func TestModelNilAndFreed(t *testing.T) {
	var nilModel *Model
	if got := nilModel.Architecture(); got != "" {
		t.Fatalf("nil Model.Architecture() = %q, want empty", got)
	}
	if got := nilModel.Backend(); got != "" {
		t.Fatalf("nil Model.Backend() = %q, want empty", got)
	}
	if _, err := nilModel.Capabilities(); err == nil {
		t.Fatal("nil Model.Capabilities() succeeded, want error")
	}
	nilModel.Free()

	m := &Model{}
	if _, err := m.Capabilities(); err == nil {
		t.Fatal("freed Model.Capabilities() succeeded, want error")
	}
	m.Free()
	m.Free()
	if _, err := NewSession(m); err == nil {
		t.Fatal("NewSession(freed model) succeeded, want error")
	}
}

func TestNewSessionNilModel(t *testing.T) {
	if _, err := NewSession(nil); err == nil {
		t.Fatal("NewSession(nil) succeeded, want error")
	} else if !strings.Contains(err.Error(), "nil model") {
		t.Fatalf("NewSession(nil) error = %v, want nil model context", err)
	}
}

func TestTranscribeInputValidation(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	tests := []struct {
		name    string
		samples []float32
		wantSub string
	}{
		{name: "empty", samples: nil, wantSub: "empty"},
		{name: "NaN", samples: []float32{0, nan, 0}, wantSub: "not finite"},
		{name: "positive infinity", samples: []float32{0, inf}, wantSub: "not finite"},
		{name: "negative infinity", samples: []float32{negInf}, wantSub: "not finite"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Session{}
			_, err := s.Transcribe(tt.samples)
			if err == nil {
				t.Fatalf("Transcribe(%v) succeeded, want error", tt.samples)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Fatalf("Transcribe error = %v, want substring %q", err, tt.wantSub)
			}
		})
	}
	var nilSession *Session
	if _, err := nilSession.Transcribe([]float32{0}); err == nil {
		t.Fatal("nil Session.Transcribe succeeded, want error")
	}
	nilSession.Free()
}

func TestIntegrationModel(t *testing.T) {
	path := os.Getenv("SLUHACH_TEST_MODEL")
	if path == "" {
		t.Skip("SLUHACH_TEST_MODEL is not set")
	}

	if err := Init(BackendCPU); err != nil {
		t.Fatalf("Init(BackendCPU) error = %v", err)
	}
	model, err := LoadModel(path)
	if err != nil {
		t.Fatalf("LoadModel(%q) error = %v", path, err)
	}
	defer model.Free()

	if arch := model.Architecture(); arch == "" {
		t.Fatal("Architecture() is empty")
	}
	if backend := model.Backend(); backend != "cpu" {
		t.Fatalf("Backend() = %q, want %q", backend, "cpu")
	}
	if variant := model.Variant(); variant == "" {
		t.Log("Variant() is empty")
	}
	caps, err := model.Capabilities()
	if err != nil {
		t.Fatalf("Capabilities() error = %v", err)
	}
	if caps.NativeSampleRate <= 0 {
		t.Fatalf("NativeSampleRate = %d, want > 0", caps.NativeSampleRate)
	}

	sess, err := NewSession(model)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	defer sess.Free()

	silence := make([]float32, 16000)
	text, err := sess.Transcribe(silence)
	if err != nil {
		t.Fatalf("Transcribe(silence) error = %v", err)
	}
	t.Logf("arch=%q variant=%q backend=%q langs=%d text=%q",
		model.Architecture(), model.Variant(), model.Backend(), len(caps.Languages), text)
}
