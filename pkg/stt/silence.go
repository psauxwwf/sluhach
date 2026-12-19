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

// trimSilence cuts leading and trailing samples whose RMS stays below the
// speech threshold, keeping margin samples around the first and last speech
// window. The threshold is at least minThreshold and rises to relativeThreshold
// of the loudest window to ignore steady background noise. If the whole input
// is quieter than minThreshold it is returned unchanged.
func trimSilence(samples []float32, minThreshold, relativeThreshold float32, margin int) []float32 {
	if len(samples) == 0 {
		return samples
	}
	var maxRMS float32
	for start := 0; start < len(samples); start += silenceWindowSamples {
		end := min(start+silenceWindowSamples, len(samples))
		if rms := windowRMS(samples[start:end]); rms > maxRMS {
			maxRMS = rms
		}
	}
	if maxRMS < minThreshold {
		return samples
	}
	threshold := max(minThreshold, maxRMS*relativeThreshold)
	first, last := -1, -1
	for start := 0; start < len(samples); start += silenceWindowSamples {
		end := min(start+silenceWindowSamples, len(samples))
		if windowRMS(samples[start:end]) >= threshold {
			if first < 0 {
				first = start
			}
			last = end
		}
	}
	if first < 0 {
		return samples
	}
	start := max(first-margin, 0)
	end := min(last+margin, len(samples))
	return samples[start:end]
}

func samplesForDuration(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d/time.Second)*sampleRate +
		int(d%time.Second)*sampleRate/int(time.Second)
}
