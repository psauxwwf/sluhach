package service

import (
	"testing"
	"time"

	"sluhach/pkg/transcribe"
)

func TestOptionsValidate(t *testing.T) {
	tests := []struct {
		name    string
		opts    Options
		wantErr bool
	}{
		{
			name: "valid",
			opts: Options{ModelDir: "/models", Model: "model-a", IdleTimeout: time.Minute},
		},
		{
			name:    "empty model dir",
			opts:    Options{Model: "model-a", IdleTimeout: time.Minute},
			wantErr: true,
		},
		{
			name:    "empty model",
			opts:    Options{ModelDir: "/models", IdleTimeout: time.Minute},
			wantErr: true,
		},
		{
			name: "valid backend",
			opts: Options{ModelDir: "/models", Model: "model-a", IdleTimeout: time.Minute, Backend: transcribe.BackendVulkan},
		},
		{
			name:    "invalid backend",
			opts:    Options{ModelDir: "/models", Model: "model-a", IdleTimeout: time.Minute, Backend: transcribe.Backend("opencl")},
			wantErr: true,
		},
		{
			name:    "zero timeout",
			opts:    Options{ModelDir: "/models", Model: "model-a"},
			wantErr: true,
		},
		{
			name:    "negative timeout",
			opts:    Options{ModelDir: "/models", Model: "model-a", IdleTimeout: -time.Second},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.opts.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
