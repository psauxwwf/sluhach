// Package tinyasr is a thin cgo wrapper around the tinyasr C API. It loads
// TinyASR models and transcribes 16 kHz mono float32 PCM.
package tinyasr

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/tinyasr/include
#cgo LDFLAGS: -L${SRCDIR}/../../third_party/tinyasr/lib -ltinyasr -lm -lpthread -ldl

#include <stdint.h>
#include <stdlib.h>
#include <tinyasr.h>
#include <tinylid.h>
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"
)

const errBufLen = 512

// Models is a loaded TinyASR recognizer model and its Silero VAD model.
// Models are safe for concurrent use by sessions, but recognition through
// File is called from a single goroutine.
type Models struct {
	ptr *C.tinyasr_models
}

// Load loads the model file and Silero VAD ONNX file from disk.
func Load(asrPath, vadPath string) (*Models, error) {
	asr := C.CString(asrPath)
	defer C.free(unsafe.Pointer(asr))
	vad := C.CString(vadPath)
	defer C.free(unsafe.Pointer(vad))

	var errBuf [errBufLen]C.char
	ptr := C.tinyasr_load_file(asr, vad, &errBuf[0], C.size_t(errBufLen))
	if ptr == nil {
		return nil, fmt.Errorf("%s", errString(&errBuf))
	}
	return &Models{ptr: ptr}, nil
}

// Free releases the model. It is safe to call multiple times.
func (m *Models) Free() {
	if m == nil || m.ptr == nil {
		return
	}
	C.tinyasr_free(m.ptr)
	m.ptr = nil
}

// VADDetector reports whether speech is active in mono 16 kHz audio. Push
// must be called with consecutive 512-sample frames.
type VADDetector interface {
	// Push processes a 512-sample frame and reports whether speech is active.
	Push(frame []float32) bool
	// Free releases the detector.
	Free()
}

// vadChunkSamples is the number of samples Silero VAD consumes per chunk.
const vadChunkSamples = 512

// VAD is a speech activity stream backed by the model's Silero VAD.
type VAD struct {
	ptr *C.tinyasr_vad
}

// NewVAD creates a voice activity detector using the model's Silero VAD and
// speech thresholds.
func (m *Models) NewVAD() VADDetector {
	if m == nil || m.ptr == nil {
		return nil
	}
	ptr := C.tinyasr_vad_new(m.ptr)
	if ptr == nil {
		return nil
	}
	return &VAD{ptr: ptr}
}

// Push processes consecutive 512-sample frames and reports whether speech is
// active. If frame contains multiple complete chunks, the state after the
// last chunk is returned.
func (v *VAD) Push(frame []float32) bool {
	if v == nil || v.ptr == nil || len(frame) < vadChunkSamples {
		return false
	}
	n := len(frame) / vadChunkSamples * vadChunkSamples
	return C.tinyasr_vad_push(v.ptr, (*C.float)(unsafe.Pointer(&frame[0])), C.size_t(n)) != 0
}

// Free releases the VAD stream. It is safe to call multiple times.
func (v *VAD) Free() {
	if v == nil || v.ptr == nil {
		return
	}
	C.tinyasr_vad_free(v.ptr)
	v.ptr = nil
}

// Languages returns the language codes supported by the loaded model.
func (m *Models) Languages() []string {
	if m == nil || m.ptr == nil {
		return nil
	}
	n := int(C.tinyasr_lang_count(m.ptr))
	langs := make([]string, 0, n)
	for i := range n {
		if code := C.tinyasr_lang(m.ptr, C.uint32_t(i)); code != nil {
			langs = append(langs, C.GoString(code))
		}
	}
	return langs
}

// Segment is one recognized text segment from tinyasr_file_next.
type Segment struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// SegmentStream is an incremental transcription stream fed with 16 kHz mono
// float32 PCM chunks.
type SegmentStream interface {
	// Push appends audio samples.
	Push(samples []float32)
	// Finish marks the end of pushed audio.
	Finish()
	// Next returns the next batch of finished text segments.
	Next() (segments []Segment, ok bool, err error)
	// Free releases the stream.
	Free()
}

// File is a single whole-recording transcription stream.
type File struct {
	ptr *C.tinyasr_file
}

// NewStream creates an incremental transcription stream for exactly one
// supported language.
func (m *Models) NewStream(language string) (SegmentStream, error) {
	file, err := m.NewFile(language)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// NewFile creates a transcription file for exactly one supported language.
func (m *Models) NewFile(language string) (*File, error) {
	if m == nil || m.ptr == nil {
		return nil, errors.New("model is nil")
	}
	lang := C.CString(language)
	defer C.free(unsafe.Pointer(lang))

	var errBuf [errBufLen]C.char
	ptr := C.tinyasr_file_new(m.ptr, lang, 0, &errBuf[0], C.size_t(errBufLen))
	if ptr == nil {
		return nil, fmt.Errorf("%s", errString(&errBuf))
	}
	return &File{ptr: ptr}, nil
}

// Push appends mono 16 kHz float32 audio samples.
func (f *File) Push(samples []float32) {
	if f == nil || f.ptr == nil || len(samples) == 0 {
		return
	}
	C.tinyasr_file_push(f.ptr, (*C.float)(unsafe.Pointer(&samples[0])), C.size_t(len(samples)))
}

// Finish marks the end of pushed audio.
func (f *File) Finish() {
	if f == nil || f.ptr == nil {
		return
	}
	C.tinyasr_file_finish(f.ptr)
}

// Next returns the next batch of finished text segments. ok is false when no
// more segments are available. The caller must keep pushing or finish when
// Next returns ok=false before Finish; after Finish it drains until ok=false.
func (f *File) Next() (segments []Segment, ok bool, err error) {
	if f == nil || f.ptr == nil {
		return nil, false, nil
	}
	raw := C.tinyasr_file_next(f.ptr)
	if raw == nil {
		return nil, false, nil
	}
	if err := json.Unmarshal([]byte(C.GoString(raw)), &segments); err != nil {
		return nil, true, fmt.Errorf("decode tinyasr output: %w", err)
	}
	return segments, true, nil
}

// Free releases the file stream. It is safe to call multiple times.
func (f *File) Free() {
	if f == nil || f.ptr == nil {
		return
	}
	C.tinyasr_file_free(f.ptr)
	f.ptr = nil
}

// Transcribe recognizes a complete recording in one language and returns the
// joined text.
func (m *Models) Transcribe(language string, samples []float32) (string, error) {
	file, err := m.NewFile(language)
	if err != nil {
		return "", fmt.Errorf("create transcription file: %w", err)
	}
	defer file.Free()

	file.Push(samples)
	file.Finish()

	var parts []string
	for {
		segments, ok, err := file.Next()
		if err != nil {
			return "", err
		}
		if !ok {
			break
		}
		for _, segment := range segments {
			if text := strings.TrimSpace(segment.Text); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, " "), nil
}

// LID is a loaded tinylid language identification model.
type LID struct {
	ptr *C.TinylidModel
}

// LoadLID loads a tinylid.bin model file and configures the Silero VAD model
// from vadPath so detection only considers speech.
func LoadLID(path, vadPath string) (*LID, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read language model %q: %w", path, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("language model %q is empty", path)
	}
	vad, err := os.ReadFile(vadPath)
	if err != nil {
		return nil, fmt.Errorf("read VAD model %q: %w", vadPath, err)
	}
	if len(vad) == 0 {
		return nil, fmt.Errorf("VAD model %q is empty", vadPath)
	}
	ptr := C.tinylid_load((*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
	if ptr == nil {
		return nil, fmt.Errorf("language model %q is invalid", path)
	}
	if C.tinylid_set_vad(ptr, (*C.uint8_t)(unsafe.Pointer(&vad[0])), C.size_t(len(vad))) != 0 {
		C.tinylid_free(ptr)
		return nil, fmt.Errorf("VAD model %q is invalid", vadPath)
	}
	return &LID{ptr: ptr}, nil
}

// Free releases the language identification model. It is safe to call
// multiple times.
func (l *LID) Free() {
	if l == nil || l.ptr == nil {
		return
	}
	C.tinylid_free(l.ptr)
	l.ptr = nil
}

// Detect chooses the most likely language among candidates for the audio.
func (l *LID) Detect(samples []float32, candidates []string) (string, error) {
	if l == nil || l.ptr == nil {
		return "", errors.New("language model is nil")
	}
	if len(samples) == 0 {
		return "", errors.New("no audio")
	}
	cands := C.CString(strings.Join(candidates, ","))
	defer C.free(unsafe.Pointer(cands))

	var (
		lang [32]C.char
		prob C.float
	)
	res := C.tinylid_detect(l.ptr, (*C.float)(unsafe.Pointer(&samples[0])), C.size_t(len(samples)),
		cands, &lang[0], C.size_t(len(lang)), &prob)
	switch res {
	case 1:
		code := C.GoString(&lang[0])
		if code == "" {
			return "", errors.New("language model returned an empty language")
		}
		return code, nil
	case 0:
		return "", errors.New("language detection found no speech")
	default:
		return "", errors.New("language detection failed")
	}
}

func errString(buf *[errBufLen]C.char) string {
	if msg := strings.TrimSpace(C.GoString(&buf[0])); msg != "" {
		return msg
	}
	return "unknown tinyasr error"
}
