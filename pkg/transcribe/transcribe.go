// Package transcribe is a thin cgo wrapper around the transcribe.cpp C API
// (pinned to v0.6.0). It exposes model loading, capability inspection and
// batch transcription of 16 kHz mono float32 PCM.
//
// Threading: transcribe.cpp models are safe for concurrent queries and
// session creation, but at most one transcribe_run may be in flight across
// all sessions of a model at a time. Model.Transcribe-related calls are
// serialized per model by the wrapper. C sessions are single-threaded; the
// wrapper serializes calls on a Session, but callers must still keep the
// Model alive longer than every Session derived from it.
//
// Native logging is disabled process-wide on first initialization so ggml
// does not write to stdout/stderr and mix with CLI output.
package transcribe

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/transcribe/include
#cgo LDFLAGS: -L${SRCDIR}/../../third_party/transcribe/lib -ltranscribe

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <transcribe.h>

static void sluhach_disable_logging(void) {
	transcribe_log_set(NULL, NULL);
}

static int sluhach_check_abi(char *buf, size_t buf_size) {
	const char *hdr = TRANSCRIBE_VERSION;
	const char *lib = transcribe_version();
	if (hdr == NULL || lib == NULL || strcmp(hdr, lib) != 0) {
		snprintf(buf, buf_size, "header version %s, library version %s",
			hdr != NULL ? hdr : "(null)", lib != NULL ? lib : "(null)");
		return 1;
	}

	struct sluhach_abi_entry {
		transcribe_abi_struct which;
		size_t size;
		const char *name;
	};
	const struct sluhach_abi_entry structs[] = {
		{TRANSCRIBE_ABI_MODEL_LOAD_PARAMS, sizeof(struct transcribe_model_load_params), "transcribe_model_load_params"},
		{TRANSCRIBE_ABI_SESSION_PARAMS, sizeof(struct transcribe_session_params), "transcribe_session_params"},
		{TRANSCRIBE_ABI_RUN_PARAMS, sizeof(struct transcribe_run_params), "transcribe_run_params"},
		{TRANSCRIBE_ABI_CAPABILITIES, sizeof(struct transcribe_capabilities), "transcribe_capabilities"},
		{TRANSCRIBE_ABI_BACKEND_INIT_PARAMS, sizeof(struct transcribe_backend_init_params), "transcribe_backend_init_params"},
	};
	for (size_t i = 0; i < sizeof(structs) / sizeof(structs[0]); i++) {
		size_t lib_size = transcribe_abi_struct_size(structs[i].which);
		if (lib_size == 0 || lib_size != structs[i].size) {
			snprintf(buf, buf_size, "%s: header sizeof=%zu, library reports %zu",
				structs[i].name, structs[i].size, lib_size);
			return 1;
		}
	}

	struct transcribe_model_load_params load_params;
	transcribe_model_load_params_init(&load_params);
	if (load_params.struct_size != sizeof(load_params)) {
		snprintf(buf, buf_size, "transcribe_model_load_params_init stamped struct_size=%llu, sizeof=%zu",
			(unsigned long long)load_params.struct_size, sizeof(load_params));
		return 1;
	}

	struct transcribe_session_params session_params;
	transcribe_session_params_init(&session_params);
	if (session_params.struct_size != sizeof(session_params)) {
		snprintf(buf, buf_size, "transcribe_session_params_init stamped struct_size=%llu, sizeof=%zu",
			(unsigned long long)session_params.struct_size, sizeof(session_params));
		return 1;
	}

	struct transcribe_run_params run_params;
	transcribe_run_params_init(&run_params);
	if (run_params.struct_size != sizeof(run_params)) {
		snprintf(buf, buf_size, "transcribe_run_params_init stamped struct_size=%llu, sizeof=%zu",
			(unsigned long long)run_params.struct_size, sizeof(run_params));
		return 1;
	}

	struct transcribe_capabilities caps;
	transcribe_capabilities_init(&caps);
	if (caps.struct_size != sizeof(caps)) {
		snprintf(buf, buf_size, "transcribe_capabilities_init stamped struct_size=%llu, sizeof=%zu",
			(unsigned long long)caps.struct_size, sizeof(caps));
		return 1;
	}

	struct transcribe_backend_init_params backend_params;
	transcribe_backend_init_params_init(&backend_params);
	if (backend_params.struct_size != sizeof(backend_params)) {
		snprintf(buf, buf_size, "transcribe_backend_init_params_init stamped struct_size=%llu, sizeof=%zu",
			(unsigned long long)backend_params.struct_size, sizeof(backend_params));
		return 1;
	}

	return 0;
}

static const char *sluhach_cap_language(const struct transcribe_capabilities *caps, int i) {
	if (caps == NULL || caps->languages == NULL || i < 0 || i >= caps->n_languages) {
		return NULL;
	}
	return caps->languages[i];
}
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"unsafe"
)

const maxCSamples = int64(1<<31 - 1)

var (
	cInitOnce sync.Once
	abiErr    error

	backendMu     sync.Mutex
	backendSet    bool
	activeBackend Backend
	backendErr    error
)

// Init initializes the transcribe.cpp backend runtime for the process. It
// disables native logging, validates the C ABI, and registers the allowed
// backend modules. Init should be called once before loading models when a
// non-default backend is desired; LoadModel initializes the CPU backend
// automatically if Init was not called.
//
// The allowed-backend mask is fixed by the first initialization (a
// transcribe.cpp 0.x requirement). Subsequent Init calls with the same
// backend are idempotent and return the first result; a different backend
// returns an error.
func Init(backend Backend) error {
	b, err := ParseBackend(string(backend))
	if err != nil {
		return fmt.Errorf("transcribe: init backend: %w", err)
	}
	if err := globalInit(); err != nil {
		return fmt.Errorf("transcribe: ABI check: %w", err)
	}
	backendMu.Lock()
	defer backendMu.Unlock()
	return initBackendLocked(b)
}

func globalInit() error {
	cInitOnce.Do(func() {
		C.sluhach_disable_logging()
		abiErr = verifyABI()
	})
	return abiErr
}

func ensureInitialized() error {
	if err := globalInit(); err != nil {
		return fmt.Errorf("transcribe: ABI check: %w", err)
	}
	backendMu.Lock()
	defer backendMu.Unlock()
	if backendSet {
		return backendErr
	}
	return initBackendLocked(BackendCPU)
}

func initBackendLocked(b Backend) error {
	if backendSet {
		if b != activeBackend {
			return fmt.Errorf("transcribe: backend already initialized as %q; cannot switch to %q", activeBackend, b)
		}
		return backendErr
	}
	err := initBackendsC(b)
	backendSet = true
	activeBackend = b
	if err != nil {
		backendErr = err
		return backendErr
	}
	return nil
}

func currentBackendLocked() (Backend, error) {
	if !backendSet {
		return "", errors.New("transcribe: backends are not initialized")
	}
	if backendErr != nil {
		return "", backendErr
	}
	return activeBackend, nil
}

func initBackendsC(b Backend) error {
	_, mask, err := backendMapping(b)
	if err != nil {
		return err
	}
	var params C.struct_transcribe_backend_init_params
	C.transcribe_backend_init_params_init(&params)
	// NULL selects the package-local default: backend modules are loaded
	// from the directory containing libtranscribe.
	params.artifact_dir = nil
	params.allowed_backends = C.uint32_t(mask)
	status := C.transcribe_init_backends_ex(&params)
	if status != C.TRANSCRIBE_OK {
		return statusError(fmt.Sprintf("init %s backends", b), status)
	}
	return nil
}

func backendMapping(b Backend) (C.transcribe_backend_request, uint32, error) {
	switch b {
	case BackendAuto:
		return C.TRANSCRIBE_BACKEND_AUTO, uint32(C.TRANSCRIBE_BACKEND_MASK_ALL), nil
	case BackendCPU:
		return C.TRANSCRIBE_BACKEND_CPU, uint32(C.TRANSCRIBE_BACKEND_MASK_CPU), nil
	case BackendVulkan:
		return C.TRANSCRIBE_BACKEND_VULKAN, uint32(C.TRANSCRIBE_BACKEND_MASK_CPU | C.TRANSCRIBE_BACKEND_MASK_VULKAN), nil
	case BackendCUDA:
		return C.TRANSCRIBE_BACKEND_CUDA, uint32(C.TRANSCRIBE_BACKEND_MASK_CPU | C.TRANSCRIBE_BACKEND_MASK_CUDA), nil
	case BackendMetal:
		return C.TRANSCRIBE_BACKEND_METAL, uint32(C.TRANSCRIBE_BACKEND_MASK_CPU | C.TRANSCRIBE_BACKEND_MASK_METAL), nil
	default:
		return C.TRANSCRIBE_BACKEND_AUTO, 0, fmt.Errorf("unknown backend %q", b)
	}
}

func verifyABI() error {
	var buf [256]C.char
	if status := C.sluhach_check_abi(&buf[0], C.size_t(len(buf))); status != 0 {
		return errors.New(C.GoString(&buf[0]))
	}
	return nil
}

func statusString(status C.transcribe_status) string {
	s := cString(C.transcribe_status_string(C.int(status)))
	if s == "" {
		return fmt.Sprintf("unknown status %d", int(status))
	}
	return s
}

func statusError(op string, status C.transcribe_status) error {
	return fmt.Errorf("transcribe: %s: %s (status %d)", op, statusString(status), int(status))
}

func cString(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

// Version returns the runtime version of libtranscribe (for example
// "0.6.0"). It must match the pinned header version.
func Version() string {
	return cString(C.transcribe_version())
}

// VersionCommit returns the git commit libtranscribe was built from, or
// "unknown" when the build carried no git metadata.
func VersionCommit() string {
	return cString(C.transcribe_version_commit())
}

// Capabilities describes the semantic properties of a loaded model.
type Capabilities struct {
	// NativeSampleRate is the input sample rate expected by the model.
	NativeSampleRate int
	// Languages is the list of short language codes supported by the model.
	Languages []string
	// SupportsLanguageDetection reports whether the model can auto-detect the
	// language without a hint.
	SupportsLanguageDetection bool
	// SupportsTranslation reports whether the model supports translation.
	SupportsTranslation bool
	// SupportsStreaming reports whether the model supports streaming.
	SupportsStreaming bool
	// MaxAudioMillis is the longest audio accepted in one run, in milliseconds;
	// 0 means no practical limit.
	MaxAudioMillis int64
}

// Model is a loaded transcribe.cpp model.
//
// Model methods are safe for concurrent use. The model must outlive every
// session created from it; Free must only be called after all sessions have
// been freed. At most one transcribe run per model is serialized by the
// wrapper in accordance with the transcribe.cpp 0.x limitation.
type Model struct {
	mu        sync.RWMutex
	computeMu sync.Mutex
	ptr       *C.struct_transcribe_model
}

// LoadModel loads a GGUF model (or a supported whisper.cpp .bin) from path.
// The path is validated in Go before calling into C. If Init was not called,
// the CPU backend is initialized automatically.
func LoadModel(path string) (*Model, error) {
	if path == "" {
		return nil, errors.New("transcribe: model path is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("transcribe: stat model %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("transcribe: model path %q is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("transcribe: model path %q is not a regular file", path)
	}
	if err := ensureInitialized(); err != nil {
		return nil, err
	}

	backendMu.Lock()
	backend, err := currentBackendLocked()
	backendMu.Unlock()
	if err != nil {
		return nil, err
	}
	request, _, err := backendMapping(backend)
	if err != nil {
		return nil, err
	}

	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))

	var params C.struct_transcribe_model_load_params
	C.transcribe_model_load_params_init(&params)
	params.backend = request

	var out *C.struct_transcribe_model
	status := C.transcribe_model_load_file(cPath, &params, &out)
	if status != C.TRANSCRIBE_OK {
		return nil, statusError(fmt.Sprintf("load model %q", path), status)
	}
	if out == nil {
		return nil, fmt.Errorf("transcribe: load model %q: native returned nil model", path)
	}
	return &Model{ptr: out}, nil
}

// Architecture returns the model architecture string (for example "whisper").
// It returns an empty string if the model is nil or freed.
func (m *Model) Architecture() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ptr == nil {
		return ""
	}
	return cString(C.transcribe_model_arch_string(m.ptr))
}

// Variant returns the model variant string. It returns an empty string if the
// model is nil, freed, or carries no variant identifier.
func (m *Model) Variant() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ptr == nil {
		return ""
	}
	return cString(C.transcribe_model_variant_string(m.ptr))
}

// Backend returns the runtime backend bound to the model, normalized to
// lower case (for example "cpu", "vulkan" or "cuda"). It returns an empty
// string if the model is nil or freed.
func (m *Model) Backend() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ptr == nil {
		return ""
	}
	return strings.ToLower(cString(C.transcribe_model_backend(m.ptr)))
}

// Capabilities returns the model capabilities. Strings and slices are copied
// into Go memory because the backing storage belongs to the model and is only
// valid until Free.
func (m *Model) Capabilities() (Capabilities, error) {
	if m == nil {
		return Capabilities{}, errors.New("transcribe: nil model")
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ptr == nil {
		return Capabilities{}, errors.New("transcribe: model is freed")
	}

	var caps C.struct_transcribe_capabilities
	C.transcribe_capabilities_init(&caps)
	status := C.transcribe_model_get_capabilities(m.ptr, &caps)
	if status != C.TRANSCRIBE_OK {
		return Capabilities{}, statusError("get capabilities", status)
	}

	out := Capabilities{
		NativeSampleRate:          int(caps.native_sample_rate),
		SupportsLanguageDetection: bool(caps.supports_language_detect),
		SupportsTranslation:       bool(caps.supports_translate),
		SupportsStreaming:         bool(caps.supports_streaming),
		MaxAudioMillis:            int64(caps.max_audio_ms),
	}
	n := int(caps.n_languages)
	if n > 0 && caps.languages != nil {
		out.Languages = make([]string, 0, n)
		for i := 0; i < n; i++ {
			if p := C.sluhach_cap_language(&caps, C.int(i)); p != nil {
				out.Languages = append(out.Languages, C.GoString(p))
			}
		}
	}
	return out, nil
}

// Free releases the native model. Free is idempotent and safe to call on a
// nil model. The model must outlive every session created from it; calling
// Free while sessions are still alive is the caller's responsibility.
func (m *Model) Free() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ptr != nil {
		C.transcribe_model_free(m.ptr)
		m.ptr = nil
	}
}

// Session is a transcription session bound to a Model.
//
// C sessions are single-threaded; the wrapper serializes calls on a Session
// and concurrent runs across sessions of the same model. The model must stay
// alive until Free is called on the session.
type Session struct {
	mu    sync.Mutex
	model *Model
	ptr   *C.struct_transcribe_session
}

// NewSession creates a transcription session attached to model. The model
// must not be freed before the session is freed.
func NewSession(model *Model) (*Session, error) {
	if model == nil {
		return nil, errors.New("transcribe: nil model")
	}
	model.mu.RLock()
	defer model.mu.RUnlock()
	if model.ptr == nil {
		return nil, errors.New("transcribe: model is freed")
	}

	var params C.struct_transcribe_session_params
	C.transcribe_session_params_init(&params)
	var out *C.struct_transcribe_session
	status := C.transcribe_session_init(model.ptr, &params, &out)
	if status != C.TRANSCRIBE_OK {
		return nil, statusError("create session", status)
	}
	if out == nil {
		return nil, errors.New("transcribe: create session: native returned nil session")
	}
	return &Session{model: model, ptr: out}, nil
}

// Transcribe runs one batch transcription over mono float32 PCM at 16 kHz in
// [-1, 1] with automatic language handling. An empty slice or a slice
// containing NaN/Inf is rejected in Go before calling into C. The returned
// text is copied into Go memory before return and is safe to use after
// subsequent calls. On error an empty string is returned.
func (s *Session) Transcribe(samples []float32) (string, error) {
	return s.TranscribeWithLanguage(samples, "")
}

// TranscribeWithLanguage is like Transcribe but hints the source language as a
// short code such as "ru". An empty language or "auto" lets the model detect or
// use its default language. The language hint must be supported by the model.
func (s *Session) TranscribeWithLanguage(samples []float32, language string) (string, error) {
	if s == nil {
		return "", errors.New("transcribe: nil session")
	}
	if err := validateSamples(samples); err != nil {
		return "", err
	}

	var cLanguage *C.char
	if language != "" && !strings.EqualFold(language, "auto") {
		cLanguage = C.CString(language)
		defer C.free(unsafe.Pointer(cLanguage))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr == nil {
		return "", errors.New("transcribe: session is freed")
	}
	if s.model == nil {
		return "", errors.New("transcribe: session has no model")
	}

	s.model.computeMu.Lock()
	defer s.model.computeMu.Unlock()

	var params C.struct_transcribe_run_params
	C.transcribe_run_params_init(&params)
	params.language = cLanguage
	status := C.transcribe_run(
		s.ptr,
		(*C.float)(unsafe.Pointer(&samples[0])),
		C.int(len(samples)),
		&params,
	)
	if status != C.TRANSCRIBE_OK {
		return "", statusError("run", status)
	}
	text := cString(C.transcribe_full_text(s.ptr))
	return text, nil
}

// Free releases the native session. Free is idempotent and safe to call on a
// nil session. It does not free the model.
func (s *Session) Free() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ptr != nil {
		C.transcribe_session_free(s.ptr)
		s.ptr = nil
	}
}

func validateSamples(samples []float32) error {
	if len(samples) == 0 {
		return errors.New("transcribe: audio samples are empty")
	}
	if int64(len(samples)) > maxCSamples {
		return fmt.Errorf("transcribe: audio has %d samples, exceeding C int limit %d", len(samples), maxCSamples)
	}
	for i, sample := range samples {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
			return fmt.Errorf("transcribe: sample %d is not finite (%v)", i, sample)
		}
	}
	return nil
}
