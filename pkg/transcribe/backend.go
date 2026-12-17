package transcribe

import (
	"fmt"
	"strings"
)

// Backend selects the compute backend requested from transcribe.cpp.
type Backend string

const (
	// BackendAuto lets transcribe.cpp probe available GPU devices and fall
	// back to CPU when no GPU initializes.
	BackendAuto Backend = "auto"
	// BackendCPU uses only the CPU backend (no GPU or host-memory
	// accelerators). This is the default when Init is not called explicitly.
	BackendCPU Backend = "cpu"
	// BackendVulkan requires the Vulkan backend.
	BackendVulkan Backend = "vulkan"
	// BackendCUDA requires the NVIDIA CUDA backend.
	BackendCUDA Backend = "cuda"
	// BackendMetal requires the Apple Metal backend.
	BackendMetal Backend = "metal"
)

// ParseBackend parses a backend name. Matching is case-insensitive and
// surrounding whitespace is ignored; the empty string and unknown names
// return an error.
func ParseBackend(s string) (Backend, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case string(BackendAuto):
		return BackendAuto, nil
	case string(BackendCPU):
		return BackendCPU, nil
	case string(BackendVulkan):
		return BackendVulkan, nil
	case string(BackendCUDA):
		return BackendCUDA, nil
	case string(BackendMetal):
		return BackendMetal, nil
	default:
		return "", fmt.Errorf("unknown backend %q (want auto, cpu, vulkan, cuda, or metal)", s)
	}
}
