package hub

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/quiet"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/station/session"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	xhttp2 "golang.org/x/net/http2"
)

// Test harness: a real hub behind h2c, a real station client. Sessions live on the protocol
// (HTTP/2, connect envelopes): a fake stream would not have caught what took the hub down in
// production.

const (
	testDevice = "TESTSTATION"
	testToken  = "test-token"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newTestHub — New with registry reg and speech clients at the config's addresses: STT and TTS are
// required hub dependencies (main sets them), and tests still name the fakes' addresses
// (SpeachesURL, TTSURL) and get the same clients New built itself before plan step 4.
func newTestHub(log *slog.Logger, cfg Config, reg *stations.Registry) *Hub {
	return newTestHubWith(log, cfg, Deps{Stations: reg})
}

// newTestHubWith — the same with its own dependencies; empty STT and TTS mean clients at cfg's addresses.
func newTestHubWith(log *slog.Logger, cfg Config, d Deps) *Hub {
	if d.Router == nil {
		d.Router = newTestRouter(log, cfg, d)
	}
	return New(log, cfg, withTestSpeech(cfg, d))
}

// newTestRouter — the agent's tool target, as main builds it before the agent and the hub.
func newTestRouter(log *slog.Logger, cfg Config, d Deps) *TurnRouter {
	return NewTurnRouter(log, cfg, withTestSpeech(cfg, d))
}

// withTestSpeech — d with speech clients at cfg's addresses where it has none, and quiet, as main
// builds it.
func withTestSpeech(cfg Config, d Deps) Deps {
	if d.Quiet == nil {
		d.Quiet = testQuiet(cfg, d)
	}
	if d.STT == nil {
		d.STT = speech.NewSpeaches(cfg.SpeachesURL, cfg.SpeachesModel, "")
	}
	if d.TTS == nil {
		d.TTS = speech.NewTTS(cfg.TTSURL, cfg.TTSVoice).Synthesizer()
	}
	return d
}

// setTurnJournal — where else turns go and where the UI reads them from, as for a hub with a
// database: a store that accepts turns (turnlog.Recorder) also writes them. nil — as before.
func (h *Hub) setTurnJournal(sink TurnSink, store turnlog.Store) {
	if sink != nil {
		h.turn.turns.sink = sink
	}
	if store != nil {
		h.turn.turns.store = store
		h.turn.turns.recorder, _ = store.(turnlog.Recorder)
	}
}

// uiHandler — the web interface over this hub, as main builds it.
func (h *Hub) uiHandler() http.Handler { return uiapi.Handler(h.log, h.metrics, h.UI()) }

// overview — what GET /ui/api/overview returns.
func (h *Hub) overview() uiapi.Overview { return h.UI().Read.Overview() }

// setAgent — the agent after New: tests need it on top of an already built hub (main passes it in
// Deps.Agent).
func (h *Hub) setAgent(a TurnAgent) { h.turn.agent = a }

// turnRouter — the agent's tool target over this hub's stations, as for a hub built with Deps.Router.
func (h *Hub) turnRouter() *TurnRouter {
	return &TurnRouter{h.stationServices}
}

// testQuiet — quiet (internal/hub/quiet) over the hub's session layer, as in main.
func testQuiet(cfg Config, d Deps) func(QuietHost) Quiet {
	return func(host QuietHost) Quiet {
		sched := map[string]quiet.Window{}
		for k, w := range cfg.DNDSchedule {
			sched[k] = quiet.Window{From: w.From, To: w.To}
		}
		q := quiet.New(quiet.Config{Log: discardLog(), Stations: d.Stations, VolumeCap: cfg.DNDVolume, Schedule: sched,
			Music: d.Music}, host)
		return Quiet{DND: q, Noise: q, Sleep: q}
	}
}

// fakeMusic — the hub's music in tests: the stop word and the remote's words.
type fakeMusic struct {
	mediaStopped func(deviceID string, streamID uint32, starved bool)
	voiceCmd     func(deviceID, command string)
}

func (f *fakeMusic) OnMediaStopped(deviceID string, streamID uint32, starved bool) {
	if f.mediaStopped != nil {
		f.mediaStopped(deviceID, streamID, starved)
	}
}

func (f *fakeMusic) OnVoiceCommand(deviceID, command string) {
	if f.voiceCmd != nil {
		f.voiceCmd(deviceID, command)
	}
}

// serveHub starts the hub and returns its address. The stream wrapper is as in production
// (cmd/cheshire-hub), otherwise the tests do not check the real session path.
func serveHub(t *testing.T, h *Hub) string {
	t.Helper()
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithGRPC(), StationReadLimit())
	return newH2CServer(t, WithStreamControl(mux))
}

// newH2CServer — h2c with prior knowledge, like nginx-private → hub in production
// (backend-protocol: GRPC).
func newH2CServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	return newH2CServerWith(t, NewHTTP2Server(), handler)
}

func newH2CServerWith(t *testing.T, http2Server *xhttp2.Server, handler http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go http2Server.ServeConn(conn, &xhttp2.ServeConnOpts{Handler: handler})
		}
	}()
	return "http://" + ln.Addr().String()
}

func h2cClient() *http.Client {
	proto := &http.Protocols{}
	proto.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{Protocols: proto}}
}

// recordingStation — the station client's handler: collects everything the hub sent.
type recordingStation struct {
	mu       sync.Mutex
	welcomes int
	commands []*stationv1.Command
	frames   []*stationv1.AudioFrame
	shows    []*stationv1.DisplayShow
	// order — frames and commands in order of arrival: "play", "frame", "last", "stop", …
	order []string
}

func (s *recordingStation) sequence() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

func (s *recordingStation) Welcome(*stationv1.Welcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.welcomes++
}

func (s *recordingStation) Audio(f *stationv1.AudioFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, f)
	switch {
	case f.Last:
		s.order = append(s.order, "last")
	case f.StreamId == speechout.StreamID:
		s.order = append(s.order, "frame")
	}
}

func (s *recordingStation) Command(c *stationv1.Command) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, c)
	switch c.Kind.(type) {
	case *stationv1.Command_Play:
		s.order = append(s.order, "play")
	case *stationv1.Command_Stop:
		s.order = append(s.order, "stop")
	}
}

func (s *recordingStation) Display(d *stationv1.DisplayShow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shows = append(s.shows, d)
}

// connectStation — the station client; cancelling ctx = the station went offline.
func connectStation(t *testing.T, ctx context.Context, addr string, st session.Handler) *session.Client {
	t.Helper()
	return connectStationAs(t, ctx, addr, testDevice, st)
}

func connectStationAs(t *testing.T, ctx context.Context, addr, device string, st session.Handler) *session.Client {
	t.Helper()
	return connectWithHello(t, ctx, addr, &stationv1.Hello{
		DeviceId: device, BootId: "boot-1", FirmwareVersion: "test",
		Capabilities: &stationv1.Capabilities{ClockDisplay: true},
	}, st)
}

func connectWithHello(t *testing.T, ctx context.Context, addr string, hello *stationv1.Hello, st session.Handler) *session.Client {
	t.Helper()
	cl, err := session.Connect(ctx, session.Config{
		BaseURL:    addr,
		Token:      testToken,
		Hello:      hello,
		BackoffMin: 10 * time.Millisecond,
		BackoffMax: 20 * time.Millisecond,
		HTTPClient: h2cClient(),
	}, st, discardLog())
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	return cl
}

func testRegistry(t *testing.T) *stations.Registry {
	t.Helper()
	reg, err := stations.ParseRegistry(testDevice + ":Спальня:bedroom:" + testToken)
	if err != nil {
		t.Fatal(err)
	}
	return reg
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
	t.Fatalf("timed out waiting: %s", what)
}
