package stt

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gordonklaus/portaudio"
)

const (
	// framesPerBuffer is the number of samples per PortAudio callback
	// (0.5 s at 16 kHz).
	framesPerBuffer = 8000
	// captureQueueSize bounds the number of buffered audio chunks between the
	// PortAudio callback thread and the recording loop (about 32 s).
	captureQueueSize = 64
)

// audioChunk is a block of mono 16 kHz float32 PCM. at is the capture time of
// the end of the chunk.
type audioChunk struct {
	samples []float32
	at      time.Time
}

// audioCapture is a source of 16 kHz mono float32 PCM chunks.
type audioCapture interface {
	// Start begins capture and delivers chunks to emit. emit may be called
	// from an audio callback thread and must not block for long. Stop is
	// idempotent and releases all resources.
	Start(emit func(audioChunk)) error
	// Stop stops capture and releases resources.
	Stop() error
}

// InputDevice describes a capture device exposed by PortAudio.
type InputDevice struct {
	// Index is the PortAudio device index.
	Index int
	// Name is the device name.
	Name string
	// HostAPI is the PortAudio host API name.
	HostAPI string
	// Default reports whether this is the system default input device.
	Default bool
}

// Inputs lists available audio input devices. The default device is listed
// separately through the Default flag. Devices may be selected by index or
// name.
func Inputs() ([]InputDevice, error) {
	silenceAlsaErrors()
	if err := portaudio.Initialize(); err != nil {
		return nil, fmt.Errorf("initialize portaudio: %w", err)
	}
	defer func() { _ = portaudio.Terminate() }()
	devices, err := portaudio.Devices()
	if err != nil {
		return nil, fmt.Errorf("list portaudio devices: %w", err)
	}
	defaultDevice, _ := portaudio.DefaultInputDevice()
	inputs := make([]InputDevice, 0, len(devices))
	for _, device := range devices {
		if device.MaxInputChannels <= 0 {
			continue
		}
		info := InputDevice{
			Index:   device.Index,
			Name:    device.Name,
			HostAPI: device.HostApi.Name,
		}
		if defaultDevice != nil && device.Index == defaultDevice.Index {
			info.Default = true
		}
		inputs = append(inputs, info)
	}
	return inputs, nil
}

// portaudioCapture captures audio from a microphone via PortAudio. An empty
// input selects the system default input device.
type portaudioCapture struct {
	input       string
	stream      *portaudio.Stream
	initialized bool
}

func (c *portaudioCapture) Start(emit func(audioChunk)) error {
	silenceAlsaErrors()
	if err := portaudio.Initialize(); err != nil {
		return fmt.Errorf("initialize portaudio: %w", err)
	}
	c.initialized = true

	callback := func(in []int16) {
		// Only convert and forward in the callback; no recognition calls or
		// blocking work happen here.
		emit(audioChunk{
			samples: int16ToFloat32(in),
			at:      time.Now(),
		})
	}
	var (
		stream *portaudio.Stream
		err    error
	)
	if strings.TrimSpace(c.input) == "" {
		stream, err = portaudio.OpenDefaultStream(1, 0, sampleRate, framesPerBuffer, callback)
	} else {
		stream, err = openInputStream(c.input, callback)
	}
	if err != nil {
		_ = c.terminate()
		return fmt.Errorf("open audio stream: %w", err)
	}
	c.stream = stream

	if err := stream.Start(); err != nil {
		_ = stream.Close()
		c.stream = nil
		_ = c.terminate()
		return fmt.Errorf("start audio stream: %w", err)
	}
	return nil
}

func (c *portaudioCapture) Stop() error {
	var errs []error
	if c.stream != nil {
		if err := c.stream.Stop(); err != nil {
			errs = append(errs, err)
		}
		if err := c.stream.Close(); err != nil {
			errs = append(errs, err)
		}
		c.stream = nil
	}
	if c.initialized {
		if err := c.terminate(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *portaudioCapture) terminate() error {
	defer func() { c.initialized = false }()
	if err := portaudio.Terminate(); err != nil {
		return fmt.Errorf("terminate portaudio: %w", err)
	}
	return nil
}

func openInputStream(input string, callback func([]int16)) (*portaudio.Stream, error) {
	devices, err := portaudio.Devices()
	if err != nil {
		return nil, fmt.Errorf("list portaudio devices: %w", err)
	}
	device, err := resolveInputDevice(devices, input)
	if err != nil {
		return nil, err
	}
	return portaudio.OpenStream(portaudio.StreamParameters{
		Input: portaudio.StreamDeviceParameters{
			Device:   device,
			Channels: 1,
			Latency:  device.DefaultHighInputLatency,
		},
		SampleRate:      sampleRate,
		FramesPerBuffer: framesPerBuffer,
	}, callback)
}

// resolveInputDevice finds an input device by PortAudio index or by name.
// Name matching is case-insensitive: an exact name wins, otherwise a unique
// substring match is accepted.
func resolveInputDevice(devices []*portaudio.DeviceInfo, spec string) (*portaudio.DeviceInfo, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("input device must not be empty")
	}
	if index, err := strconv.Atoi(spec); err == nil {
		if index < 0 || index >= len(devices) {
			return nil, fmt.Errorf("input device index %d out of range; available inputs: %s", index, availableInputs(devices))
		}
		device := devices[index]
		if device.MaxInputChannels <= 0 {
			return nil, fmt.Errorf("input device index %d (%s) has no input channels; available inputs: %s", index, device.Name, availableInputs(devices))
		}
		return device, nil
	}

	inputs := make([]*portaudio.DeviceInfo, 0, len(devices))
	for _, device := range devices {
		if device.MaxInputChannels > 0 {
			inputs = append(inputs, device)
		}
	}
	var exact []*portaudio.DeviceInfo
	for _, device := range inputs {
		if strings.EqualFold(strings.TrimSpace(device.Name), spec) {
			exact = append(exact, device)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		return nil, fmt.Errorf("input device %q is ambiguous; matches: %s", spec, formatDevices(exact))
	}

	lower := strings.ToLower(spec)
	var partial []*portaudio.DeviceInfo
	for _, device := range inputs {
		if strings.Contains(strings.ToLower(device.Name), lower) {
			partial = append(partial, device)
		}
	}
	switch len(partial) {
	case 1:
		return partial[0], nil
	case 0:
		return nil, fmt.Errorf("input device %q not found; available inputs: %s", spec, availableInputs(devices))
	default:
		return nil, fmt.Errorf("input device %q is ambiguous; matches: %s", spec, formatDevices(partial))
	}
}

func availableInputs(devices []*portaudio.DeviceInfo) string {
	inputs := make([]*portaudio.DeviceInfo, 0, len(devices))
	for _, device := range devices {
		if device.MaxInputChannels > 0 {
			inputs = append(inputs, device)
		}
	}
	if len(inputs) == 0 {
		return "(none)"
	}
	return formatDevices(inputs)
}

func formatDevices(devices []*portaudio.DeviceInfo) string {
	parts := make([]string, 0, len(devices))
	for _, device := range devices {
		parts = append(parts, fmt.Sprintf("%d: %s", device.Index, device.Name))
	}
	return strings.Join(parts, ", ")
}

// int16ToFloat32 converts signed 16-bit PCM samples to float32 in [-1, 1].
func int16ToFloat32(in []int16) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v) / 32768.0
	}
	return out
}
