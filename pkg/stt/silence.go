package stt

import "time"

const (
	// sampleRate is the PCM sample rate expected by tinyasr.
	sampleRate = 16000
	// vadFrameSamples is the number of samples in one Silero VAD chunk (32 ms).
	vadFrameSamples = 512
)

// silenceDetector tracks speech activity and trailing silence after speech.
// Leading silence (before any speech) never triggers a stop.
type silenceDetector struct {
	wait time.Duration

	hasSpeech     bool
	lastSpeechEnd time.Time
}

func newSilenceDetector(wait time.Duration) *silenceDetector {
	return &silenceDetector{wait: wait}
}

// feed records whether the VAD frame ending at frameEnd contains speech and
// reports whether recording should stop after the configured silence wait.
func (d *silenceDetector) feed(speech bool, frameEnd time.Time) bool {
	if speech {
		d.hasSpeech = true
		d.lastSpeechEnd = frameEnd
		return false
	}
	return d.silence(frameEnd)
}

// silence reports whether enough time has passed since the last speech frame.
func (d *silenceDetector) silence(now time.Time) bool {
	if !d.hasSpeech {
		return false
	}
	return now.Sub(d.lastSpeechEnd) >= d.wait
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
