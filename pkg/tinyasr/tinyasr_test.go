package tinyasr

import (
	"encoding/json"
	"testing"
)

func TestSegmentJSON(t *testing.T) {
	var segments []Segment
	data := `[{"text":"Hello,","start":0.1,"end":0.5},{"text":"world.","start":0.6,"end":1.0}]`
	if err := json.Unmarshal([]byte(data), &segments); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(segments) != 2 || segments[0].Text != "Hello," || segments[1].Text != "world." {
		t.Fatalf("segments = %+v", segments)
	}
	if segments[0].Start != 0.1 || segments[1].End != 1.0 {
		t.Fatalf("timestamps = %+v", segments)
	}
}
