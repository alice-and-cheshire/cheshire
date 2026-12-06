package speechout

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// errTTSDown — synthesis is down.
var errTTSDown = errors.New("tts: dial: connection refused")

// fakeTTS — synthesis: every phrase is three frames of 480 samples (like the hub's fake), or err.
type fakeTTS struct {
	err    error
	name   string
	spoken atomic.Int32
}

func (f *fakeTTS) Provider() string { return f.name }

func (f *fakeTTS) Session(context.Context) (speech.SynthSession, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f, nil
}

func (f *fakeTTS) Speak(_ context.Context, _ string, onPCM func([]byte) error) error {
	f.spoken.Add(1)
	for range 3 {
		if err := onPCM(make([]byte, 960)); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeTTS) Close() error { return nil }

// fakeSTT — recognition: what was "heard" and how many times it was asked.
type fakeSTT struct {
	heard string
	err   error
	name  string
	calls atomic.Int32
}

func (f *fakeSTT) Provider() string { return f.name }

func (f *fakeSTT) Transcribe(context.Context, io.Reader) (string, error) {
	f.calls.Add(1)
	return f.heard, f.err
}

// fakeSession — the station being spoken to: everything sent and the live stream drops.
type fakeSession struct {
	st     *stations.Station
	live   *Live
	closed bool

	mu    sync.Mutex
	sent  []*stationv1.Downlink
	stops int
}

func newFakeSession() *fakeSession {
	return &fakeSession{st: &stations.Station{DeviceID: "STATION-1", Name: "Спальня"}, live: NewLive()}
}

func (s *fakeSession) Station() *stations.Station { return s.st }
func (s *fakeSession) Live() *Live                { return s.live }

func (s *fakeSession) Send(dn *stationv1.Downlink) error {
	if s.closed {
		return ErrSessionClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, dn)
	return nil
}

func (s *fakeSession) StopTTS() {
	s.mu.Lock()
	s.stops++
	s.mu.Unlock()
}

// played — the live stream's sound in order; last — whether there was a last marker.
func (s *fakeSession) played() (pcm []byte, last bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dn := range s.sent {
		if a := dn.GetAudio(); a != nil && a.GetStreamId() == StreamID {
			pcm = append(pcm, a.GetData()...)
			last = last || a.GetLast()
		}
	}
	return pcm, last
}

// newOut — the hub's speech with this synthesis and recognition, the phrase cache in dir (empty — memory).
func newOut(t *testing.T, tts speech.Synthesizer, stt speech.Transcriber, dir string, phrases ...string) *Out {
	t.Helper()
	return New(Config{Log: discardLog(), Tracer: func() trace.Tracer { return otel.Tracer("test") }, STT: stt, TTS: tts,
		PhraseDir: dir, Voice: "voice-a", Phrases: phrases})
}
