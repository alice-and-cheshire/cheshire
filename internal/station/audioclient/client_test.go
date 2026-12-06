package audioclient

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/ipc"
)

// recorder implements all three Handlers ports and records call names in order.
type recorder struct {
	mu    sync.Mutex
	calls []string
	ready *devicev1.Ready
	stats *stationv1.AudioStats
}

func (r *recorder) add(name string) {
	r.mu.Lock()
	r.calls = append(r.calls, name)
	r.mu.Unlock()
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// handlers puts the recorder in place of all three ports.
func (r *recorder) handlers() Handlers { return Handlers{Link: r, Turn: r, Diag: r} }

func (r *recorder) Connected() { r.add("connected") }
func (r *recorder) Ready(m *devicev1.Ready) {
	r.mu.Lock()
	r.ready = m
	r.mu.Unlock()
	r.add("ready")
}
func (r *recorder) Wake(*stationv1.WakeDetected)                 { r.add("wake") }
func (r *recorder) Listening(*stationv1.ListeningStarted)        { r.add("listening") }
func (r *recorder) UplinkFrame(*stationv1.AudioFrame)            { r.add("frame") }
func (r *recorder) SpeechEnded(*stationv1.SpeechEnded)           { r.add("speech_ended") }
func (r *recorder) PlaybackFinished(*stationv1.PlaybackFinished) { r.add("playback_finished") }
func (r *recorder) VoiceCommand(*stationv1.VoiceCommand)         { r.add("voice_command") }
func (r *recorder) VolumeChanged(*stationv1.VolumeChanged)       { r.add("volume") }
func (r *recorder) Fault(*devicev1.Fault)                        { r.add("fault") }
func (r *recorder) Levels([]byte)                                { r.add("levels") }
func (r *recorder) Stats(m *stationv1.AudioStats) {
	r.mu.Lock()
	r.stats = m
	r.mu.Unlock()
	r.add("stats")
}

// socketPath is a short path: a unix socket on macOS is capped at ~104 bytes, and TempDir is longer.
func socketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "a.sock")
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakeAudiod is a socket server: sends what it is given and collects what it receives.
type fakeAudiod struct {
	srv  *ipc.Server
	mu   sync.Mutex
	got  []*devicev1.ToAudio
	conn net.Conn
	c    *ipc.Conn
}

func startAudiod(t *testing.T, path string) *fakeAudiod {
	t.Helper()
	srv, err := ipc.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAudiod{srv: srv}
	t.Cleanup(func() { _ = srv.Close() })
	go func() {
		c, nc, err := srv.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.c, f.conn = c, nc
		f.mu.Unlock()
		for {
			var m devicev1.ToAudio
			if err := c.ReadMessage(&m); err != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, &m)
			f.mu.Unlock()
		}
	}()
	return f
}

func (f *fakeAudiod) send(t *testing.T, m *devicev1.FromAudio) {
	t.Helper()
	f.mu.Lock()
	c := f.c
	f.mu.Unlock()
	if err := c.WriteMessage(m); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeAudiod) received() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func (f *fakeAudiod) hangUp() {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Listening socket first: otherwise the client manages to reconnect into its
	// backlog between the two Close calls and counts a second disconnect.
	_ = f.srv.Close()
	_ = f.conn.Close()
}

func TestEventsReachTypedHandler(t *testing.T) {
	path := socketPath(t)
	aud := startAudiod(t, path)
	cl := New(path, quiet())
	rec := &recorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cl.Run(ctx, rec.handlers())
	waitFor(t, "connect", cl.Connected)
	waitFor(t, "accept", func() bool { aud.mu.Lock(); defer aud.mu.Unlock(); return aud.c != nil })

	msgs := []*devicev1.FromAudio{
		{Msg: &devicev1.FromAudio_Ready{Ready: &devicev1.Ready{WakeWords: []string{"alisa", "yandex"}}}},
		{Msg: &devicev1.FromAudio_Wake{Wake: &stationv1.WakeDetected{TurnId: 1}}},
		{Msg: &devicev1.FromAudio_Listening{Listening: &stationv1.ListeningStarted{}}},
		{Msg: &devicev1.FromAudio_Frame{Frame: &stationv1.AudioFrame{}}},
		{Msg: &devicev1.FromAudio_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{}}},
		{Msg: &devicev1.FromAudio_PlaybackFinished{PlaybackFinished: &stationv1.PlaybackFinished{}}},
		{Msg: &devicev1.FromAudio_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{}}},
		{Msg: &devicev1.FromAudio_VolumeChanged{VolumeChanged: &stationv1.VolumeChanged{}}},
		{Msg: &devicev1.FromAudio_Fault{Fault: &devicev1.Fault{}}},
		{Msg: &devicev1.FromAudio_Levels{Levels: &devicev1.Levels{Bands: []byte{1}}}},
		{Msg: &devicev1.FromAudio_Stats{Stats: &stationv1.AudioStats{Xruns: 7}}},
	}
	for _, m := range msgs {
		aud.send(t, m)
	}
	want := []string{"connected", "ready", "wake", "listening", "frame", "speech_ended", "playback_finished",
		"voice_command", "volume", "fault", "levels", "stats"}
	waitFor(t, "all events", func() bool { return len(rec.got()) == len(want) })
	for i, name := range rec.got() {
		if name != want[i] {
			t.Fatalf("event %d: %s, want %s (%v)", i, name, want[i], rec.got())
		}
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.ready.GetWakeWords()) != 2 || rec.stats.GetXruns() != 7 {
		t.Fatalf("content lost: %v %v", rec.ready, rec.stats)
	}
}

// Play into nowhere is an error, not ok: the hub must not wait for the end of a stream that does not exist.
func TestPlayWithoutAudiodFails(t *testing.T) {
	cl := New(socketPath(t), quiet())
	if err := cl.Play(&stationv1.PlayStream{StreamId: 1}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Play without audiod: %v", err)
	}
	// Everything else piles up until connected: the hub's configuration arrives before audiod.
	cl.SetMute(true)
	if len(cl.sendCh) != 1 {
		t.Fatalf("queued %d", len(cl.sendCh))
	}
}

func TestPlayQueueFull(t *testing.T) {
	cl := New(socketPath(t), quiet())
	cl.connected.Store(true) // the socket exists, but nobody reads
	for range queueSize {
		cl.Frame(&stationv1.AudioFrame{})
	}
	if err := cl.Play(&stationv1.PlayStream{StreamId: 1}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Play into a full queue: %v", err)
	}
}

func TestQueuedCommandsReachAudiodAndDisconnectsCounted(t *testing.T) {
	path := socketPath(t)
	cl := New(path, quiet())
	cl.SetVolume(40) // before connecting
	aud := startAudiod(t, path)
	rec := &recorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cl.Run(ctx, rec.handlers())
	waitFor(t, "command before connecting", func() bool { return aud.received() == 1 })
	if err := cl.Play(&stationv1.PlayStream{StreamId: 5}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "play", func() bool { return aud.received() == 2 })

	aud.hangUp()
	waitFor(t, "disconnect", func() bool { return !cl.Connected() })
	waitFor(t, "counter", func() bool { return cl.Disconnects() == 1 })

	// audiod is up again: the client reconnects by itself, and Handlers.Link learns about it
	startAudiod(t, path)
	waitFor(t, "reconnect", cl.Connected)
	waitFor(t, "second Connected", func() bool {
		n := 0
		for _, c := range rec.got() {
			if c == "connected" {
				n++
			}
		}
		return n == 2
	})
}

func TestConfigureMapsMaxUtterance(t *testing.T) {
	cl := New(socketPath(t), quiet())
	cl.Configure(&stationv1.StationConfig{})
	m := <-cl.sendCh
	if m.GetConfig().GetWakeEngine() != devicev1.WakeEngine_WAKE_ENGINE_YANDEX_SPOTTER || m.GetConfig().GetMaxUtteranceMs() != 0 {
		t.Fatalf("config: %v", m)
	}
}
