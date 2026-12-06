package pairing

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// memStations — an in-memory registry: a backend for the tests.
type memStations struct {
	mu   sync.Mutex
	list []stations.Record
}

func (m *memStations) LoadStations() ([]stations.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list), nil
}

func (m *memStations) SaveStations(list []stations.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = slices.Clone(list)
	return nil
}

func editable(t *testing.T) (*stations.Registry, *stations.Pairings) {
	t.Helper()
	reg, err := stations.NewRegistry("", &memStations{})
	if err != nil {
		t.Fatal(err)
	}
	return reg, stations.NewPairings(reg)
}

// pairsOf — the requests of a new registry (tests that do not need the registry itself).
func pairsOf(t *testing.T) *stations.Pairings {
	t.Helper()
	_, p := editable(t)
	return p
}

// fakeTTS — synthesis that returns pcm (or fails with err) and remembers the text.
type fakeTTS struct {
	pcm     []byte
	err     error
	openErr error
	mu      sync.Mutex
	said    []string
}

func (f *fakeTTS) Session(context.Context) (speech.SynthSession, error) {
	if f.openErr != nil {
		return nil, f.openErr
	}
	return f, nil
}

func (f *fakeTTS) Speak(_ context.Context, text string, onPCM func([]byte) error) error {
	f.mu.Lock()
	f.said = append(f.said, text)
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	return onPCM(f.pcm)
}

func (f *fakeTTS) Close() error { return nil }

// downlinks — what Serve sent to the station.
type downlinks struct {
	mu  sync.Mutex
	got []*stationv1.Downlink
	err error
}

func (d *downlinks) send(m *stationv1.Downlink) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.got = append(d.got, m)
	return d.err
}

func (d *downlinks) snapshot() []*stationv1.Downlink {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.got)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting: " + what)
}

func hello(id string) *stationv1.Hello {
	return &stationv1.Hello{DeviceId: id, Platform: "cucumber", Model: "Board X", FirmwareVersion: "20261206-1", Pairing: true}
}

// The code at once, the code with the voice after it, the token after approval, and the stream ends.
func TestServeApprove(t *testing.T) {
	reg, pairs := editable(t)
	tts := &fakeTTS{pcm: []byte{1, 0, 0xfe, 0xff, 0x2c, 0x01}}
	s := New(quiet(), pairs, tts, nil)
	out := &downlinks{}
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), out.send, hello("NEW-1")) }()

	waitFor(t, "code with the voice", func() bool { return len(out.snapshot()) == 2 })
	first, second := out.snapshot()[0].GetPairing(), out.snapshot()[1].GetPairing()
	if first == nil || second == nil || first.GetCode() != second.GetCode() || len(first.GetCode()) != 6 {
		t.Fatalf("codes: %v / %v", first, second)
	}
	if len(first.GetVoice()) != 0 || first.GetValidFor().AsDuration() <= 9*time.Minute {
		t.Fatalf("first code: %v", first)
	}
	if got := second.GetVoice(); len(got) != 6 || got[0] != 1 || got[2] != 0xFE || got[3] != 0xFF {
		t.Fatalf("code voice: %v", got)
	}
	if f := second.GetVoiceFormat(); f.GetSampleRate() != speech.SynthSampleRate || f.GetCodec() != stationv1.Codec_CODEC_PCM_S16LE {
		t.Fatalf("voice format: %v", f)
	}
	if len(tts.said) != 1 || tts.said[0] != spokenCode(first.GetCode()) {
		t.Fatalf("synthesis said %q", tts.said)
	}
	pending := pairs.List()
	if len(pending) != 1 || pending[0].Model != "Board X" || pending[0].Platform != "cucumber" || pending[0].Firmware != "20261206-1" {
		t.Fatalf("requests: %+v", pending)
	}
	if err := pairs.Approve("NEW-1", first.GetCode(), "Кухня", "kitchen"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Serve after approval: %v", err)
	}
	last := out.snapshot()[2].GetToken()
	if last == nil || last.GetStationName() != "Кухня" || last.GetRoom() != "kitchen" || reg.Auth("NEW-1", last.GetToken()) == nil {
		t.Fatalf("token: %v", last)
	}
	if len(pairs.List()) != 0 {
		t.Fatal("the request remained")
	}
}

// Without a voice: the code only on the clock, no second message.
func TestServeWithoutVoice(t *testing.T) {
	for name, tts := range map[string]speech.Synthesizer{
		"no synthesis": nil,
		"did not open": &fakeTTS{openErr: errors.New("down")},
		"failed":       &fakeTTS{err: errors.New("boom")},
		"too long":     &fakeTTS{pcm: make([]byte, maxVoice+2)},
		"silence":      &fakeTTS{},
	} {
		t.Run(name, func(t *testing.T) {
			s := New(quiet(), pairsOf(t), tts, nil)
			if pcm := s.voice(context.Background(), "123456"); pcm != nil {
				t.Fatalf("voice: %d bytes", len(pcm))
			}
		})
	}
}

// The stream ends: the station left (ctx), the request was removed by wrong codes, a send failed,
// too many requests, a registry from the environment.
func TestServeEnds(t *testing.T) {
	t.Run("station left", func(t *testing.T) {
		_, pairs := editable(t)
		ctx, cancel := context.WithCancel(context.Background())
		out := &downlinks{}
		done := make(chan error, 1)
		go func() { done <- New(quiet(), pairs, nil, nil).Serve(ctx, out.send, hello("GONE")) }()
		waitFor(t, "code", func() bool { return len(out.snapshot()) == 1 })
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if len(pairs.List()) != 0 {
			t.Fatal("the request of a station that left remained")
		}
	})
	t.Run("wrong codes", func(t *testing.T) {
		_, pairs := editable(t)
		out := &downlinks{}
		done := make(chan error, 1)
		go func() { done <- New(quiet(), pairs, nil, nil).Serve(context.Background(), out.send, hello("BAD")) }()
		waitFor(t, "code", func() bool { return len(out.snapshot()) == 1 })
		for range 5 {
			_ = pairs.Approve("BAD", "------", "", "")
		}
		if err := <-done; connectCode(err) != connect.CodeAborted {
			t.Fatal(err)
		}
	})
	t.Run("send", func(t *testing.T) {
		out := &downlinks{err: errors.New("stream closed")}
		if err := New(quiet(), pairsOf(t), nil, nil).Serve(context.Background(), out.send, hello("X")); err == nil {
			t.Fatal("the send error got lost")
		}
	})
	t.Run("limit", func(t *testing.T) {
		_, pairs := editable(t)
		for i := range 5 {
			if _, err := pairs.Request(stations.Applicant{DeviceID: string(rune('A' + i))}); err != nil {
				t.Fatal(err)
			}
		}
		err := New(quiet(), pairs, nil, nil).Serve(context.Background(), (&downlinks{}).send, hello("F"))
		if connectCode(err) != connect.CodeResourceExhausted {
			t.Fatal(err)
		}
	})
	t.Run("environment", func(t *testing.T) {
		reg, err := stations.ParseRegistry("A:a:r:token-0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		err = New(quiet(), stations.NewPairings(reg), nil, nil).Serve(context.Background(), (&downlinks{}).send, hello("B"))
		if connectCode(err) != connect.CodeUnauthenticated {
			t.Fatal(err)
		}
	})
}

func connectCode(err error) connect.Code {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code()
	}
	return 0
}

func TestSpokenCode(t *testing.T) {
	const want = "Код привязки: ноль один два, три четыре девять. Повторяю: ноль один два, три четыре девять."
	if got := spokenCode("012349"); got != want {
		t.Fatalf("%q", got)
	}
	if peerAddr(context.Background(), nil) != "" {
		t.Fatal("an address without a stream")
	}
}

// A second stream with the same device_id (a stranger who knows the id, or a reconnect) does not
// learn the first one's code: it has its own, the first stream ends, approval by the first code
// fails, and by the second one the token goes to the second stream.
func TestServeSameDeviceNewCode(t *testing.T) {
	_, pairs := editable(t)
	s := New(quiet(), pairs, nil, nil)
	first, second := &downlinks{}, &downlinks{}
	done1, done2 := make(chan error, 1), make(chan error, 1)
	go func() { done1 <- s.Serve(context.Background(), first.send, hello("TWIN")) }()
	waitFor(t, "first one's code", func() bool { return len(first.snapshot()) == 1 })
	go func() { done2 <- s.Serve(context.Background(), second.send, hello("TWIN")) }()
	waitFor(t, "second one's code", func() bool { return len(second.snapshot()) == 1 })
	code1, code2 := first.snapshot()[0].GetPairing().GetCode(), second.snapshot()[0].GetPairing().GetCode()
	if code1 == code2 {
		t.Fatal("the second stream got the first one's code")
	}
	if err := <-done1; connectCode(err) != connect.CodeAborted {
		t.Fatalf("first stream: %v", err)
	}
	if err := pairs.Approve("TWIN", code1, "", ""); !errors.Is(err, stations.ErrBadCode) {
		t.Fatalf("approval by the first one's code: %v", err)
	}
	if err := pairs.Approve("TWIN", code2, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := <-done2; err != nil || second.snapshot()[len(second.snapshot())-1].GetToken() == nil {
		t.Fatalf("second stream: %v", err)
	}
	if n := len(first.snapshot()); n != 1 {
		t.Fatalf("%d messages went to the first stream", n)
	}
}

// Code syntheses at once are at most maxSynth: an extra one waits and, without a free slot until
// ctx ends, stays without a voice.
func TestVoiceBounded(t *testing.T) {
	s := New(quiet(), pairsOf(t), &fakeTTS{pcm: []byte{1, 0}}, nil)
	for range maxSynth {
		s.synth <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if pcm := s.voice(ctx, "123456"); pcm != nil {
		t.Fatal("a synthesis beyond maxSynth")
	}
	<-s.synth
	if pcm := s.voice(context.Background(), "123456"); len(pcm) != 2 {
		t.Fatal("the freed slot was not taken")
	}
	if len(s.synth) != maxSynth-1 {
		t.Fatal("the synthesis slot was not returned")
	}
}

// Hello fields from a station without a token are clipped: they are kept in memory, logged and shown.
func TestServeClipsHello(t *testing.T) {
	_, pairs := editable(t)
	h := hello("LONG")
	h.Model = strings.Repeat("я", 10_000)
	h.Platform, h.FirmwareVersion = strings.Repeat("p", 65), strings.Repeat("f", 64)
	ctx, cancel := context.WithCancel(context.Background())
	out := &downlinks{}
	done := make(chan error, 1)
	go func() { done <- New(quiet(), pairs, nil, nil).Serve(ctx, out.send, h) }()
	waitFor(t, "code", func() bool { return len(out.snapshot()) == 1 })
	got := pairs.List()[0]
	cancel()
	<-done
	if got.Model != strings.Repeat("я", maxHelloField) || len(got.Platform) != maxHelloField || len(got.Firmware) != 64 {
		t.Fatalf("fields: %d %d %d", len([]rune(got.Model)), len(got.Platform), len(got.Firmware))
	}
}

// The pulse: the code goes out again, without the voice, while the request waits.
func TestServeKeepalive(t *testing.T) {
	s := New(quiet(), pairsOf(t), nil, nil)
	s.keepalive = 10 * time.Millisecond
	out := &downlinks{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, out.send, hello("PULSE")) }()
	waitFor(t, "three codes", func() bool { return len(out.snapshot()) >= 3 })
	cancel()
	<-done
	for _, m := range out.snapshot() {
		if m.GetPairing() == nil || len(m.GetPairing().GetVoice()) != 0 || m.GetPairing().GetCode() != out.snapshot()[0].GetPairing().GetCode() {
			t.Fatalf("pulse: %v", m)
		}
	}
}
