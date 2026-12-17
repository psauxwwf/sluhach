package stt

import (
	"math"
	"time"
)

const (
	// sampleRate is the PCM sample rate expected by transcribe.cpp.
	sampleRate = 16000
	// silenceWindowSamples is the analysis window for the speech energy
	// detector (20 ms at 16 kHz).
	silenceWindowSamples = sampleRate / 50
	// defaultSilenceThreshold is the RMS threshold separating speech from
	// background noise. Quiet windows below it are treated as silence.
	defaultSilenceThreshold = 0.02
)

// silenceDetector tracks speech activity and trailing silence in 16 kHz mono
// PCM. Leading silence (before any speech) never triggers a stop; only silence
// after detected speech for at least wait does.
type silenceDetector struct {
	threshold float32
	wait      time.Duration

	hasSpeech     bool
	lastSpeechEnd time.Time
}

func newSilenceDetector(threshold float32, wait time.Duration) *silenceDetector {
	return &silenceDetector{threshold: threshold, wait: wait}
}

// feed processes samples whose last sample was captured at now and reports
// whether recording should stop. Samples are split into short windows and
// classified by RMS energy against the configured threshold. Timestamps are
// derived from now and the sample count so callers and tests can supply
// synthetic time.
func (d *silenceDetector) feed(samples []float32, now time.Time) bool {
	if len(samples) == 0 {
		return false
	}
	blockStart := now.Add(-samplesDuration(len(samples)))
	for start := 0; start < len(samples); start += silenceWindowSamples {
		end := min(start+silenceWindowSamples, len(samples))
		windowEnd := blockStart.Add(samplesDuration(end))
		if windowRMS(samples[start:end]) >= d.threshold {
			d.hasSpeech = true
			d.lastSpeechEnd = windowEnd
			continue
		}
		if !d.hasSpeech {
			continue
		}
		if windowEnd.Sub(d.lastSpeechEnd) >= d.wait {
			return true
		}
	}
	return false
}

// windowRMS returns the root mean square amplitude of a window.
func windowRMS(samples []float32) float32 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, sample := range samples {
		v := float64(sample)
		sum += v * v
	}
	return float32(math.Sqrt(sum / float64(len(samples))))
}

func samplesDuration(n int) time.Duration {
	return time.Duration(n) * time.Second / sampleRate
}

func samplesForDuration(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d/time.Second)*sampleRate +
		int(d%time.Second)*sampleRate/int(time.Second)
}
