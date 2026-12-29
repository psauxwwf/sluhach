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

func feedFrame(d *silenceDetector, speech bool, now *time.Time) bool {
	*now = now.Add(samplesDuration(vadFrameSamples))
	return d.feed(speech, *now)
}

func TestSamplesForDuration(t *testing.T) {
	if got := samplesForDuration(0); got != 0 {
		t.Fatalf("samplesForDuration(0) = %d", got)
	}
	if got := samplesForDuration(time.Second); got != sampleRate {
		t.Fatalf("samplesForDuration(1s) = %d, want %d", got, sampleRate)
	}
	if got := samplesForDuration(1500 * time.Millisecond); got != sampleRate*3/2 {
		t.Fatalf("samplesForDuration(1.5s) = %d", got)
	}
	if got := samplesDuration(sampleRate); got != time.Second {
		t.Fatalf("samplesDuration(16000) = %v, want 1s", got)
	}
}

func TestSilenceDetectorLeadingSilenceDoesNotStop(t *testing.T) {
	d := newSilenceDetector(time.Second)
	now := time.Unix(0, 0)

	for i := range 500 { // 16 seconds of leading silence
		if feedFrame(d, false, &now) {
			t.Fatalf("leading silence stopped recording after %d frames", i+1)
		}
	}
	if d.hasSpeech {
		t.Fatal("leading silence marked speech detected")
	}
}

func TestSilenceDetectorStopsAfterSpeechAndWait(t *testing.T) {
	d := newSilenceDetector(time.Second)
	now := time.Unix(0, 0)

	if feedFrame(d, true, &now) {
		t.Fatal("speech frame stopped recording")
	}
	if !d.hasSpeech {
		t.Fatal("speech frame was not detected")
	}
	for range 31 { // 992 ms of silence, just under 1 s
		if feedFrame(d, false, &now) {
			t.Fatal("recording stopped before wait seconds of silence")
		}
	}
	if !feedFrame(d, false, &now) { // 1024 ms
		t.Fatal("recording did not stop after wait seconds of silence")
	}
}

func TestSilenceDetectorShortPauseResetsTimer(t *testing.T) {
	d := newSilenceDetector(time.Second)
	now := time.Unix(0, 0)

	feedFrame(d, true, &now)
	for range 15 { // 480 ms pause
		if feedFrame(d, false, &now) {
			t.Fatal("short pause stopped recording")
		}
	}
	if feedFrame(d, true, &now) {
		t.Fatal("second speech frame stopped recording")
	}
	for range 31 { // 992 ms after the second speech
		if feedFrame(d, false, &now) {
			t.Fatal("recording stopped too early after second speech")
		}
	}
	if !feedFrame(d, false, &now) {
		t.Fatal("recording did not stop after wait seconds following second speech")
	}
}

func TestSilenceDetectorWaitZeroStopsOnFirstSilentFrame(t *testing.T) {
	d := newSilenceDetector(0)
	now := time.Unix(0, 0)
	feedFrame(d, true, &now)
	if !feedFrame(d, false, &now) {
		t.Fatal("wait=0 did not stop on first silent frame after speech")
	}
}

func TestSilenceDetectorSilenceCheckForPartialFrame(t *testing.T) {
	d := newSilenceDetector(time.Second)
	now := time.Unix(0, 0)
	feedFrame(d, true, &now)
	if d.silence(now.Add(999 * time.Millisecond)) {
		t.Fatal("silence check stopped before wait")
	}
	if !d.silence(now.Add(time.Second)) {
		t.Fatal("silence check did not stop at wait")
	}
	if newSilenceDetector(time.Second).silence(now.Add(time.Hour)) {
		t.Fatal("silence check stopped without speech")
	}
}
