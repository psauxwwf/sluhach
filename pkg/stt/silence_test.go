package stt

import (
	"testing"
	"time"
)

func constantSamples(value float32, n int) []float32 {
	samples := make([]float32, n)
	for i := range samples {
		samples[i] = value
	}
	return samples
}

// feedWindow feeds one detector window and advances synthetic time by its
// duration.
func feedWindow(d *silenceDetector, samples []float32, now *time.Time) bool {
	*now = now.Add(samplesDuration(len(samples)))
	return d.feed(samples, *now)
}

func TestTrimSilence(t *testing.T) {
	const margin = 320 // 20 ms
	speech := constantSamples(0.5, 1600)
	quiet := constantSamples(0.001, 8000)

	got := trimSilence(append(append(append([]float32(nil), quiet...), speech...), quiet...), 0.004, 0.05, margin)
	if len(got) != len(speech)+2*margin {
		t.Fatalf("trimmed length = %d, want %d", len(got), len(speech)+2*margin)
	}
	if got[margin] != 0.5 || got[len(got)-margin-1] != 0.5 {
		t.Fatal("trimmed audio does not contain speech bounds")
	}

	// Noise above the absolute threshold but far below the speech peak is
	// trimmed too.
	noise := constantSamples(0.01, 8000)
	got = trimSilence(append(append(append([]float32(nil), noise...), speech...), noise...), 0.004, 0.05, margin)
	if len(got) != len(speech)+2*margin {
		t.Fatalf("noisy trimmed length = %d, want %d", len(got), len(speech)+2*margin)
	}

	// Audio below the minimum threshold is kept unchanged.
	lowQuiet := constantSamples(0.001, 1000)
	got = trimSilence(lowQuiet, 0.004, 0.05, margin)
	if len(got) != len(lowQuiet) {
		t.Fatalf("quiet length = %d, want %d", len(got), len(lowQuiet))
	}
}

func TestSilenceDetectorLeadingSilenceDoesNotStop(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, time.Second)
	quiet := constantSamples(0.001, silenceWindowSamples)
	now := time.Unix(0, 0)

	for i := range 500 { // 10 seconds of leading silence
		if feedWindow(d, quiet, &now) {
			t.Fatalf("leading silence stopped recording after %d windows", i+1)
		}
	}
	if d.hasSpeech {
		t.Fatal("leading silence marked speech detected")
	}
	if d.feed(nil, now) {
		t.Fatal("empty feed stopped recording")
	}
}

func TestSilenceDetectorStopsAfterSpeechAndWait(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, time.Second)
	speech := constantSamples(0.5, silenceWindowSamples)
	quiet := constantSamples(0.001, silenceWindowSamples)
	now := time.Unix(0, 0)

	if feedWindow(d, speech, &now) {
		t.Fatal("speech window stopped recording")
	}
	for i := range 49 { // 980 ms of silence, just under 1 s
		if feedWindow(d, quiet, &now) {
			t.Fatalf("recording stopped after only %d ms of silence", (i+1)*20)
		}
	}
	if !feedWindow(d, quiet, &now) { // 1000 ms
		t.Fatal("recording did not stop after wait seconds of silence")
	}
}

func TestSilenceDetectorShortPauseResetsTimer(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, time.Second)
	speech := constantSamples(0.5, silenceWindowSamples)
	quiet := constantSamples(0.001, silenceWindowSamples)
	now := time.Unix(0, 0)

	feedWindow(d, speech, &now)
	for i := range 25 { // 500 ms pause
		if feedWindow(d, quiet, &now) {
			t.Fatalf("short pause stopped recording at window %d", i+1)
		}
	}
	if feedWindow(d, speech, &now) {
		t.Fatal("second speech window stopped recording")
	}
	for i := range 49 { // another 980 ms after the second speech
		if feedWindow(d, quiet, &now) {
			t.Fatalf("recording stopped too early after second speech at window %d", i+1)
		}
	}
	if !feedWindow(d, quiet, &now) {
		t.Fatal("recording did not stop after wait seconds following second speech")
	}
}

func TestSilenceDetectorNoiseBelowThresholdIsSilence(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, 100*time.Millisecond)
	noise := constantSamples(defaultSilenceThreshold/2, silenceWindowSamples)
	now := time.Unix(0, 0)

	for i := range 10 {
		if feedWindow(d, noise, &now) {
			t.Fatalf("leading noise stopped recording at window %d", i+1)
		}
	}
	speech := constantSamples(0.5, silenceWindowSamples)
	feedWindow(d, speech, &now)
	for i := range 4 { // 80 ms below wait
		if feedWindow(d, noise, &now) {
			t.Fatalf("noise below threshold stopped recording too early at window %d", i+1)
		}
	}
	if !feedWindow(d, noise, &now) { // 100 ms
		t.Fatal("noise below threshold did not count as silence")
	}
}

func TestSilenceDetectorPartialAndMultipleWindows(t *testing.T) {
	t.Run("partial window speech", func(t *testing.T) {
		d := newSilenceDetector(defaultSilenceThreshold, 100*time.Millisecond)
		now := time.Unix(0, 0)
		if feedWindow(d, constantSamples(0.5, 100), &now) {
			t.Fatal("partial speech window stopped recording")
		}
		if !d.hasSpeech {
			t.Fatal("partial speech window was not detected")
		}
	})

	t.Run("speech and silence in one block", func(t *testing.T) {
		d := newSilenceDetector(defaultSilenceThreshold, time.Second)
		block := append(
			constantSamples(0.5, silenceWindowSamples),
			constantSamples(0.001, 49*silenceWindowSamples)...,
		)
		now := time.Unix(0, 0).Add(samplesDuration(len(block)))
		if d.feed(block, now) {
			t.Fatal("block with 980 ms trailing silence stopped too early")
		}

		d = newSilenceDetector(defaultSilenceThreshold, time.Second)
		block = append(
			constantSamples(0.5, silenceWindowSamples),
			constantSamples(0.001, 50*silenceWindowSamples)...,
		)
		now = time.Unix(0, 0).Add(samplesDuration(len(block)))
		if !d.feed(block, now) {
			t.Fatal("block with 1 s trailing silence did not stop")
		}
	})
}

func TestSilenceDetectorWaitZeroStopsOnFirstSilentWindow(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, 0)
	now := time.Unix(0, 0)
	feedWindow(d, constantSamples(0.5, silenceWindowSamples), &now)
	if !feedWindow(d, constantSamples(0.001, silenceWindowSamples), &now) {
		t.Fatal("wait=0 did not stop on first silent window after speech")
	}
}

func TestSilenceDetectorEmptyFeed(t *testing.T) {
	d := newSilenceDetector(defaultSilenceThreshold, time.Second)
	now := time.Unix(0, 0)
	for range 10 {
		if d.feed(nil, now) || d.feed([]float32{}, now) {
			t.Fatal("empty feed stopped recording")
		}
	}
	if d.hasSpeech {
		t.Fatal("empty feed marked speech detected")
	}
}
