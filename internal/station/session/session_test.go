package session

import (
	"google.golang.org/protobuf/types/known/timestamppb"

	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// hubFake is the server side: handshake, receiving everything the station sends,
// sending a command and a frame down.
type hubFake struct {
	mu        sync.Mutex
	hellos    []*stationv1.Hello
	events    []*stationv1.Event
	telemetry []*stationv1.Telemetry
	frames    []*stationv1.AudioFrame
	gotResult chan *stationv1.CommandResult
	// serverCmd/serverFrame are what the hub sends down on every connection.
	serverCmd   *stationv1.Command
	serverFrame *stationv1.AudioFrame
	// killAfterHellos: after this many complete handshakes, break THIS session
	// (emulating the hub crashing in the middle of work).
	killAfterHellos int
	hellosSeen      int
	killedOnce      bool
}

func (h *hubFake) Connect(ctx context.Context, st stationv1connect.StationServiceConnectServerStream) error {
	// The first uplink message is Hello.
	msg, err := st.Receive()
	if err != nil {
		return err
	}
	hello, ok := msg.Msg.(*stationv1.Uplink_Hello)
	if !ok {
		return connect.NewError(connect.CodeInvalidArgument, "first message is not Hello")
	}
	h.mu.Lock()
	h.hellos = append(h.hellos, hello.Hello)
	h.hellosSeen++
	h.mu.Unlock()
	if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{
		StationName: "Bedroom",
		Room:        "bedroom",
	}}}); err != nil {
		return err
	}
	// Break the session AFTER Welcome: the client got the config, the stream died,
	// it must reconnect and get Welcome again.
	h.mu.Lock()
	kill := h.killAfterHellos > 0 && h.hellosSeen >= h.killAfterHellos && !h.killedOnce
	if kill {
		h.killedOnce = true
	}
	h.mu.Unlock()
	if kill {
		return connect.NewError(connect.CodeUnavailable, "hubFake drop")
	}
	if h.serverCmd != nil {
		if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: h.serverCmd}}); err != nil {
			return err
		}
	}
	if h.serverFrame != nil {
		if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: h.serverFrame}}); err != nil {
			return err
		}
	}
	for {
		msg, err := st.Receive()
		if err != nil {
			return nil // the client closed the stream
		}
		switch m := msg.Msg.(type) {
		case *stationv1.Uplink_Event:
			h.mu.Lock()
			h.events = append(h.events, m.Event)
			h.mu.Unlock()
		case *stationv1.Uplink_Telemetry:
			h.mu.Lock()
			h.telemetry = append(h.telemetry, m.Telemetry)
			h.mu.Unlock()
		case *stationv1.Uplink_Audio:
			h.mu.Lock()
			h.frames = append(h.frames, m.Audio)
			h.mu.Unlock()
		case *stationv1.Uplink_Result:
			select {
			case h.gotResult <- m.Result:
			default:
			}
		}
	}
}

// stationFake is the client Handler: it just records.
type stationFake struct {
	mu       sync.Mutex
	welcomes int
	commands []*stationv1.Command
	frames   []*stationv1.AudioFrame
	shows    []*stationv1.DisplayShow
}

func (s *stationFake) Welcome(w *stationv1.Welcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.welcomes++
}

// Display: the fake just collects frames of display commands.
func (s *stationFake) Display(show *stationv1.DisplayShow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shows = append(s.shows, show)
}

func (h *hubFake) counts() (hellos, events, telemetry, frames int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.hellos), len(h.events), len(h.telemetry), len(h.frames)
}

func (s *stationFake) snapshot() (welcomes, commands, frames int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.welcomes, len(s.commands), len(s.frames)
}

func (s *stationFake) Audio(f *stationv1.AudioFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, f)
}

func (s *stationFake) Command(c *stationv1.Command) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, c)
}

func newTestServer(t *testing.T, hub *hubFake) string {
	t.Helper()
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, hub)
	mux := http.NewServeMux()
	// gRPC protocol: as in production through nginx (design §5.1, backend-protocol:
	// GRPC).
	connecthttp.Mount(mux, server, connecthttp.WithGRPC())
	srv := newH2CServer(t, mux)
	return srv
}

func TestSessionHandshakeAndFlow(t *testing.T) {
	hub := &hubFake{
		gotResult:   make(chan *stationv1.CommandResult, 4),
		serverCmd:   &stationv1.Command{CommandId: 7, Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{Change: &stationv1.SetVolume_Level{Level: 50}}}},
		serverFrame: &stationv1.AudioFrame{StreamId: 3, Seq: 1, Data: []byte{9, 9}},
	}
	addr := newTestServer(t, hub)

	st := &stationFake{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl, err := Connect(ctx, Config{
		BaseURL:    addr,
		Token:      "device-token",
		Hello:      &stationv1.Hello{DeviceId: "R00000000TEST1", Platform: "cucumber"},
		BackoffMin: 10 * time.Millisecond,
		BackoffMax: 20 * time.Millisecond,
		HTTPClient: h2cClient(),
	}, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()

	waitFor(t, 2*time.Second, func() bool {
		hl, _, _, _ := hub.counts()
		w, _, _ := st.snapshot()
		return hl == 1 && w == 1
	})
	waitFor(t, 2*time.Second, func() bool {
		_, cs, fs := st.snapshot()
		return cs == 1 && fs == 1
	})

	// The station sends an event, telemetry, a frame and a command result.
	if err := cl.Event(&stationv1.Event{Kind: &stationv1.Event_Button{Button: &stationv1.ButtonPressed{Button: "mute"}}}); err != nil {
		t.Fatal(err)
	}
	if err := cl.Telemetry(&stationv1.Telemetry{WifiRssiDbm: -55}); err != nil {
		t.Fatal(err)
	}
	if err := cl.AudioFrame(&stationv1.AudioFrame{StreamId: 3, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := cl.Result(&stationv1.CommandResult{CommandId: 7, Ok: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		hl, ev, tm, fr := hub.counts()
		return ev == 1 && tm == 1 && fr == 1 && hl == 1
	})
	select {
	case r := <-hub.gotResult:
		if r.CommandId != 7 || !r.Ok {
			t.Fatalf("result corrupted: %v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the command result did not reach the hub")
	}
	if st.commands[0].CommandId != 7 {
		t.Fatalf("command corrupted: %v", st.commands[0])
	}
	if id := cl.NextCommandID(); id != 1 {
		t.Fatalf("NextCommandID = %d, want 1", id)
	}
}

func TestSessionReconnect(t *testing.T) {
	// The hub breaks the stream after the first handshake: the client must reconnect
	// and get a second Welcome.
	hub := &hubFake{gotResult: make(chan *stationv1.CommandResult, 4), killAfterHellos: 1}
	addr := newTestServer(t, hub)

	st := &stationFake{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Hello is built for every attempt: audiod's words learned after the first reach the hub with the second.
	var attempts atomic.Int32
	cl, err := Connect(ctx, Config{
		BaseURL: addr,
		Token:   "t",
		HelloFunc: func() *stationv1.Hello {
			n := attempts.Add(1)
			words := []string{"alisa"}
			if n > 1 {
				words = append(words, "yandex")
			}
			return &stationv1.Hello{DeviceId: "X", Capabilities: &stationv1.Capabilities{WakeWords: words}}
		},
		BackoffMin: 10 * time.Millisecond,
		BackoffMax: 20 * time.Millisecond,
		HTTPClient: h2cClient(),
	}, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cl.Reconnects() != 0 {
		t.Fatal("reconnects before start")
	}
	go func() { _ = cl.Run(ctx) }()

	waitFor(t, 5*time.Second, func() bool {
		hl, _, _, _ := hub.counts()
		w, _, _ := st.snapshot()
		return w >= 2 && hl >= 2
	})
	if cl.Reconnects() < 1 {
		t.Fatalf("reconnects %d", cl.Reconnects())
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if got := hub.hellos[1].GetCapabilities().GetWakeWords(); len(got) != 2 {
		t.Fatalf("second Hello: %v", got)
	}
}

// hubScript is a hub that leads each session by a script.
type hubScript struct {
	mu       sync.Mutex
	sessions int
	serve    func(n int, st stationv1connect.StationServiceConnectServerStream) error
}

func (h *hubScript) Connect(_ context.Context, st stationv1connect.StationServiceConnectServerStream) error {
	if _, err := st.Receive(); err != nil {
		return err
	}
	h.mu.Lock()
	h.sessions++
	n := h.sessions
	h.mu.Unlock()
	if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{StationName: "Bedroom"}}}); err != nil {
		return err
	}
	return h.serve(n, st)
}

func (h *hubScript) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions
}

func scriptServer(t *testing.T, hub *hubScript) string {
	t.Helper()
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, hub)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithGRPC())
	return newH2CServer(t, mux)
}

// The live case of November 2026: the backoff was never reset and within a week reached
// the ceiling, while nginx breaks the stream routinely on reload. Each such disconnect meant 10–20 s
// of the speaker hearing nobody. A healthy session must reset the count.
func TestBackoffResetsAfterStableSession(t *testing.T) {
	var gaps []time.Duration
	var lastEnd time.Time
	var mu sync.Mutex
	hub := &hubScript{serve: func(n int, st stationv1connect.StationServiceConnectServerStream) error {
		mu.Lock()
		if !lastEnd.IsZero() {
			gaps = append(gaps, time.Since(lastEnd))
		}
		mu.Unlock()
		// Three short sessions speed up the backoff, the fourth is healthy.
		if n == 4 {
			time.Sleep(150 * time.Millisecond)
		}
		mu.Lock()
		lastEnd = time.Now()
		mu.Unlock()
		return connect.NewError(connect.CodeUnavailable, "GOAWAY")
	}}
	addr := scriptServer(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl, err := Connect(ctx, Config{
		BaseURL:     addr,
		Token:       "t",
		Hello:       &stationv1.Hello{DeviceId: "X"},
		BackoffMin:  40 * time.Millisecond,
		BackoffMax:  320 * time.Millisecond,
		StableAfter: 100 * time.Millisecond,
		HTTPClient:  h2cClient(),
	}, &stationFake{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 5*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gaps) >= 4
	})
	cancel()
	mu.Lock()
	defer mu.Unlock()
	// pauses: 40–80 ms, 80–160 ms, 160–320 ms, after the healthy session 40–80 ms again
	if gaps[3] >= gaps[2] {
		t.Fatalf("the pause was not reset after a healthy session: %v", gaps)
	}
}

// The hub went silent, TCP is alive and there are no errors: the link counts as dead, the speaker moves to
// a new connection.
func TestSilentHubTriggersReconnect(t *testing.T) {
	hub := &hubScript{serve: func(_ int, st stationv1connect.StationServiceConnectServerStream) error {
		for {
			if _, err := st.Receive(); err != nil {
				return err
			}
		}
	}}
	addr := scriptServer(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl, err := Connect(ctx, Config{
		BaseURL:      addr,
		Token:        "t",
		Hello:        &stationv1.Hello{DeviceId: "X"},
		BackoffMin:   5 * time.Millisecond,
		BackoffMax:   10 * time.Millisecond,
		SilenceLimit: 100 * time.Millisecond,
		HTTPClient:   h2cClient(),
	}, &stationFake{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 5*time.Second, func() bool { return hub.count() >= 2 })
}

// The hub repeats Welcome as a keepalive. The handler needs only a new config: otherwise
// every 30 s there is a log line on the speaker and schedules sent to the hub (2557 lines a day).
func TestRepeatedWelcomeIsSilent(t *testing.T) {
	again := func(name string) *stationv1.Downlink {
		return &stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{StationName: name}}}
	}
	hub := &hubScript{serve: func(_ int, st stationv1connect.StationServiceConnectServerStream) error {
		for _, name := range []string{"Bedroom", "Bedroom", "Study", "Study"} {
			if err := st.Send(again(name)); err != nil {
				return err
			}
		}
		if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{StreamId: 1}}}); err != nil {
			return err
		}
		_, err := st.Receive()
		return err
	}}
	addr := scriptServer(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &stationFake{}
	cl, err := Connect(ctx, Config{BaseURL: addr, Token: "t", Hello: &stationv1.Hello{DeviceId: "X"}, HTTPClient: h2cClient()}, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 5*time.Second, func() bool {
		_, _, frames := st.snapshot()
		return frames == 1
	})
	if w, _, _ := st.snapshot(); w != 2 {
		t.Fatalf("Welcome arrived %d times, want 2: the first one and the one with the config change", w)
	}
}

func TestSendBeforeWelcomeFails(t *testing.T) {
	cl, err := Connect(context.Background(), Config{BaseURL: "http://127.0.0.1:1", Hello: &stationv1.Hello{}}, &stationFake{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cl.Connected() {
		t.Fatal("Connected without a hub")
	}
	if err := cl.Telemetry(&stationv1.Telemetry{}); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Send without a hub: %v", err)
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the condition did not happen in time")
}

// A hub pulse with a different server_time is not a new config: otherwise the station reset the turn.
func TestSameWelcomeIgnoresServerTime(t *testing.T) {
	a := &stationv1.Welcome{StationName: "Bedroom", ServerTime: timestamppb.New(time.Unix(1, 0))}
	b := &stationv1.Welcome{StationName: "Bedroom", ServerTime: timestamppb.New(time.Unix(2, 0))}
	if !sameWelcome(a, b) {
		t.Fatal("a different server_time is not a new Welcome")
	}
	if sameWelcome(a, &stationv1.Welcome{StationName: "Study"}) {
		t.Fatal("a different name is a new Welcome")
	}
	if a.ServerTime == nil {
		t.Fatal("the comparison spoiled the source message")
	}
}

// Every Welcome's server_time reaches Config.ServerTime, the pulses too, while the handler sees
// only the first one: the station follows the hub's clock between config changes (issue #6).
func TestServerTimeOfEveryPulse(t *testing.T) {
	base := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	pulse := func(i int) *stationv1.Downlink {
		return &stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{
			StationName: "Bedroom", ServerTime: timestamppb.New(base.Add(time.Duration(i) * 30 * time.Second)),
		}}}
	}
	hub := &hubScript{serve: func(_ int, st stationv1connect.StationServiceConnectServerStream) error {
		for i := range 3 {
			if err := st.Send(pulse(i)); err != nil {
				return err
			}
		}
		if err := st.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{StreamId: 1}}}); err != nil {
			return err
		}
		_, err := st.Receive()
		return err
	}}
	addr := scriptServer(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var seen []time.Time
	st := &stationFake{}
	cl, err := Connect(ctx, Config{BaseURL: addr, Token: "t", Hello: &stationv1.Hello{DeviceId: "X"}, HTTPClient: h2cClient(),
		ServerTime: func(t time.Time) { mu.Lock(); seen = append(seen, t); mu.Unlock() }}, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 5*time.Second, func() bool {
		_, _, frames := st.snapshot()
		return frames == 1
	})
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || !seen[2].Equal(base.Add(time.Minute)) {
		t.Fatalf("server times %v", seen)
	}
	if w, _, _ := st.snapshot(); w != 1 {
		t.Fatalf("Welcome handler called %d times, want 1", w)
	}
}
