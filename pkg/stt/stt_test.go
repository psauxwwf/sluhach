package stt

import (
	"bytes"
	"testing"
)

func TestInt16ToBytes(t *testing.T) {
	tests := []struct {
		name string
		in   []int16
		want []byte
	}{
		{name: "empty", in: nil, want: []byte{}},
		{name: "zero", in: []int16{0}, want: []byte{0x00, 0x00}},
		{name: "one", in: []int16{1}, want: []byte{0x01, 0x00}},
		{name: "minus one", in: []int16{-1}, want: []byte{0xff, 0xff}},
		{name: "multiple", in: []int16{256, -256}, want: []byte{0x00, 0x01, 0x00, 0xff}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := int16ToBytes(tt.in)
			if !bytes.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
