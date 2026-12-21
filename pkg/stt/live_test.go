package stt

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sluhach/pkg/transcribe"
)

// recordingSink collects the segments emitted by RecognizeLive.
type recordingSink struct {
	mu     sync.Mutex
	texts  []string
	called bool
}

func (s *recordingSink) call(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.called = true
	s.texts = append(s.texts, text)
}

func (s *recordingSink) result() (bool, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.called, append([]string(nil), s.texts...)
}

func TestRecognizeLiveKeepsNextPhraseStart(t *testing.T) {
	const chunkDuration = 70 * time.Millisecond
	chunkSamples := samplesForDuration(chunkDuration)
	speech := constantSamples(0.5, chunkSamples)
	silence := constantSamples(0.0, chunkSamples)

	var chunks []audioChunk
	var end time.Duration
	// Continuous speech splits at the 3 s max phrase boundary in the middle
	// of a chunk; the next phrase starts before that chunk ends.
	for end < 3290*time.Millisecond {
		end += chunkDuration
		chunks = append(chunks, audioChunk{
			samples: speech,
			at:      time.Unix(0, 0).Add(end),
		})
	}
	// Silence commits the second phrase and stops recording after wait.
	for end < 4340*time.Millisecond {
		end += chunkDuration
		chunks = append(chunks, audioChunk{
			samples: silence,
			at:      time.Unix(0, 0).Add(end),
		})
	}

	capture := &fakeCapture{chunks: chunks}
	session := &fakeSession{texts: []string{"first", "second"}}
	s := NewWithBackend("", "")
	s.newCapture = func(string) audioCapture { return capture }
	s.capabilities = func(*transcribe.Model) (transcribe.Capabilities, error) {
		return transcribe.Capabilities{}, nil
	}
	s.newSession = func(*transcribe.Model) (transcriptionSession, error) {
		return session, nil
	}

	sink := &recordingSink{}
	got, err := s.RecognizeLive(context.Background(), &transcribe.Model{}, RecognizeOptions{
		Wait: 1,
	}, sink.call)
	if err != nil {
		t.Fatalf("RecognizeLive error = %v", err)
	}
	if got != "first second" {
		t.Fatalf("RecognizeLive text = %q, want %q", got, "first second")
	}
	wantSizes := []int{
		samplesForDuration(3 * time.Second),
		samplesForDuration(440 * time.Millisecond),
	}
	gotSizes := session.callSizes()
	if len(gotSizes) != len(wantSizes) {
		t.Fatalf("transcribe call sizes = %v, want %v", gotSizes, wantSizes)
	}
	for i := range wantSizes {
		if gotSizes[i] != wantSizes[i] {
			t.Fatalf("transcribe call sizes = %v, want %v", gotSizes, wantSizes)
		}
	}
}

func TestRecognizeLive(t *testing.T) {
	const (
		chunkSamples = 800
	)
	speech := constantSamples(0.5, chunkSamples)
	silence := constantSamples(0.0, chunkSamples)

	tests := []struct {
		name        string
		chunks      []audioChunk
		texts       []string
		sessionErr  error
		want        string
		wantPhrases []string
	}{
		{
			name: "single phrase recognized on stop",
			chunks: []audioChunk{
				{samples: speech, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
				{samples: silence, at: time.Unix(0, 0).Add(1 * time.Second)},
			},
			texts:       []string{"hello"},
			want:        "hello",
			wantPhrases: []string{"hello"},
		},
		{
			name: "two phrases committed on pauses",
			chunks: []audioChunk{
				{samples: speech, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
				{samples: silence, at: time.Unix(0, 0).Add(700 * time.Millisecond)},
				{samples: speech, at: time.Unix(0, 0).Add(1500 * time.Millisecond)},
			},
			texts:       []string{"hello", "world"},
			want:        "hello world",
			wantPhrases: []string{"hello", "world"},
		},
		{
			name: "quiet speech commits on pause",
			chunks: []audioChunk{
				{samples: constantSamples(0.006, chunkSamples), at: time.Unix(0, 0).Add(50 * time.Millisecond)},
				{samples: silence, at: time.Unix(0, 0).Add(700 * time.Millisecond)},
			},
			texts:       []string{"quiet"},
			want:        "quiet",
			wantPhrases: []string{"quiet"},
		},
		{
			name: "continuous speech splits at max phrase",
			chunks: []audioChunk{
				{
					samples: constantSamples(0.5, samplesForDuration(2900*time.Millisecond)),
					at:      time.Unix(0, 0).Add(2900 * time.Millisecond),
				},
				{
					samples: constantSamples(0.5, samplesForDuration(500*time.Millisecond)),
					at:      time.Unix(0, 0).Add(3400 * time.Millisecond),
				},
			},
			texts:       []string{"long", "phrase"},
			want:        "long phrase",
			wantPhrases: []string{"long", "phrase"},
		},
		{
			name: "leading silence emits nothing",
			chunks: []audioChunk{
				{samples: silence, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
				{samples: speech, at: time.Unix(0, 0).Add(150 * time.Millisecond)},
			},
			texts:       []string{"hello"},
			want:        "hello",
			wantPhrases: []string{"hello"},
		},
		{
			name: "transcription failure is not reported as text",
			chunks: []audioChunk{
				{samples: speech, at: time.Unix(0, 0).Add(50 * time.Millisecond)},
				{samples: silence, at: time.Unix(0, 0).Add(1 * time.Second)},
			},
			sessionErr: errors.New("decode failed"),
			texts:      []string{"hello"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			startedCh := make(chan struct{})
			go func() {
				<-startedCh
				cancel(ErrStopRequested)
			}()
			capture := &fakeCapture{chunks: tt.chunks, startedCh: startedCh}
			session := &fakeSession{texts: tt.texts, err: tt.sessionErr}
			s := NewWithBackend("", "")
			s.newCapture = func(string) audioCapture { return capture }
			s.capabilities = func(*transcribe.Model) (transcribe.Capabilities, error) {
				return transcribe.Capabilities{}, nil
			}
			s.newSession = func(*transcribe.Model) (transcriptionSession, error) {
				return session, nil
			}
			s.maxDuration = 5 * time.Second

			sink := &recordingSink{}
			got, err := s.RecognizeLive(ctx, &transcribe.Model{}, RecognizeOptions{
				Wait: 1,
			}, sink.call)
			if err != nil {
				t.Fatalf("RecognizeLive error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("RecognizeLive text = %q, want %q", got, tt.want)
			}
			called, phrases := sink.result()
			if len(tt.wantPhrases) > 0 && !called {
				t.Fatal("sink was not called")
			}
			if strings.Join(phrases, " ") != strings.Join(tt.wantPhrases, " ") {
				t.Fatalf("sink phrases = %v, want %v", phrases, tt.wantPhrases)
			}
			if started, stopped, _ := capture.state(); !started || !stopped {
				t.Fatalf("capture started=%v stopped=%v", started, stopped)
			}
		})
	}
}
