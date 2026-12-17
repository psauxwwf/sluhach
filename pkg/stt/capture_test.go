package stt

import (
	"strings"
	"testing"

	"github.com/gordonklaus/portaudio"
)

func testInputDevices() []*portaudio.DeviceInfo {
	return []*portaudio.DeviceInfo{
		{Index: 0, Name: "HDMI", MaxInputChannels: 0, MaxOutputChannels: 2},
		{Index: 1, Name: "default", MaxInputChannels: 128, MaxOutputChannels: 128},
		{Index: 2, Name: "Starship/Matisse HD Audio Controller Analog Stereo", MaxInputChannels: 2},
		{Index: 3, Name: "Nothing Ear (3)", MaxInputChannels: 2},
		{Index: 4, Name: "Nothing Ear (3)", MaxInputChannels: 1},
		{Index: 5, Name: "Default", MaxInputChannels: 1},
	}
}

func TestResolveInputDevice(t *testing.T) {
	devices := testInputDevices()
	tests := []struct {
		name      string
		spec      string
		wantIndex int
		wantErr   string
	}{
		{name: "index", spec: "3", wantIndex: 3},
		{name: "exact name", spec: "Starship/Matisse HD Audio Controller Analog Stereo", wantIndex: 2},
		{name: "exact case insensitive", spec: "starship/matisse hd audio controller analog stereo", wantIndex: 2},
		{name: "substring unique", spec: "Starship/Matisse", wantIndex: 2},
		{name: "trimmed", spec: "  default  ", wantErr: "ambiguous"},
		{name: "index output only", spec: "0", wantErr: "no input channels"},
		{name: "index out of range", spec: "9", wantErr: "out of range"},
		{name: "not found", spec: "Built-in Mic", wantErr: "not found"},
		{name: "ambiguous substring", spec: "Nothing", wantErr: "ambiguous"},
		{name: "empty", spec: "  ", wantErr: "must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveInputDevice(devices, tt.spec)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Index != tt.wantIndex {
				t.Fatalf("resolved index = %d, want %d", got.Index, tt.wantIndex)
			}
		})
	}
}

func TestResolveInputDeviceUniqueExact(t *testing.T) {
	devices := []*portaudio.DeviceInfo{
		{Index: 1, Name: "default", MaxInputChannels: 2},
		{Index: 2, Name: "Default", MaxInputChannels: 2},
	}
	// Both names match case-insensitively: report ambiguity instead of
	// silently choosing an unrelated device.
	if _, err := resolveInputDevice(devices, "default"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("err = %v, want ambiguous", err)
	}
}
