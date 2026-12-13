package hub

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// rawConnect — a station stream with the given token, without the client wrapper.
func rawConnect(t *testing.T, ctx context.Context, addr, token string) stationv1connect.StationServiceConnectClientStream {
	t.Helper()
	svc := stationv1connect.NewStationServiceClient(connect.NewClient(
		connecthttp.NewTransport(h2cClient(), addr, connecthttp.WithGRPC())))
	callCtx, info := connect.NewClientContext(ctx)
	if token != "" {
		info.RequestHeader().Set("authorization", "Bearer "+token)
	}
	stream, err := svc.Connect(callCtx)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func connectCode(err error) connect.Code {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code()
	}
	return 0
}

func TestHandshakeRejections(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	h.loop.live.hello = 100 * time.Millisecond
	addr := serveHub(t, h)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range []struct {
		name  string
		token string
		first *stationv1.Uplink
		want  connect.Code
	}{
		{"wrong token", "wrong", helloUplink(), connect.CodeUnauthenticated},
		{"no token", "", helloUplink(), connect.CodeUnauthenticated},
		{"not Hello", testToken, &stationv1.Uplink{Msg: &stationv1.Uplink_Telemetry{Telemetry: &stationv1.Telemetry{}}}, connect.CodeUnauthenticated},
		{"silent", testToken, nil, connect.CodeDeadlineExceeded},
	} {
		t.Run(c.name, func(t *testing.T) {
			stream := rawConnect(t, ctx, addr, c.token)
			if c.first != nil {
				if err := stream.Send(c.first); err != nil {
					t.Fatal(err)
				}
			} else if err := stream.SendHeaders(); err != nil {
				t.Fatal(err)
			}
			_, err := stream.Receive()
			if got := connectCode(err); got != c.want {
				t.Fatalf("code %v (%v), want %v", got, err, c.want)
			}
			_ = stream.Close()
		})
	}
	if h.c.snapshotSession(testDevice) != nil {
		t.Fatal("a rejected station is among the sessions")
	}
}

// Welcome carries the hub's time and the home's zone: a Mini without a battery has no clock, and
// the display must show the time the hub speaks (issue #6).
func TestWelcomeCarriesServerTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	w := welcome(&stations.Station{Name: "Спальня"}, berlin).GetWelcome()
	if w.GetServerTime() == nil || time.Since(w.GetServerTime().AsTime()) > time.Minute {
		t.Fatalf("server_time: %v", w.GetServerTime())
	}
	if w.GetTimeZone() != "Europe/Berlin" {
		t.Fatalf("time_zone %q", w.GetTimeZone())
	}
	// The process's own zone has no name the station could load.
	for _, loc := range []*time.Location{nil, time.Local} {
		if z := welcome(&stations.Station{}, loc).GetWelcome().GetTimeZone(); z != "" {
			t.Fatalf("time_zone %q for %v", z, loc)
		}
	}
}

func TestDisconnectReason(t *testing.T) {
	for err, want := range map[error]string{
		nil: "eof", errSessionReplaced: "replaced", errUplinkSilence: "uplink_silence",
		errStuckSend: "stuck_send", context.Canceled: "canceled", errors.New("x"): "error",
	} {
		if got := disconnectReason(err); got != want {
			t.Errorf("%v: %s", err, got)
		}
	}
}

func TestEventsReachHAAndStation(t *testing.T) {
	m := &scriptModel{reply: answering("ок")}
	tts := newFakeTTS(t)
	var mu sync.Mutex
	var cmds []string
	env := newReplyEnvMusic(t, "", tts.url, m, &fakeMusic{voiceCmd: func(_, c string) {
		mu.Lock()
		cmds = append(cmds, c)
		mu.Unlock()
	}})
	ha := &recordingHA{}
	env.h.c.mu.Lock()
	env.h.c.ha = faceOf(ha)
	env.h.c.mu.Unlock()
	events := []*stationv1.Event{
		{Kind: &stationv1.Event_Volume{Volume: &stationv1.VolumeChanged{Level: 35, Muted: true}}},
		{Kind: &stationv1.Event_Button{Button: &stationv1.ButtonPressed{Button: "action", Gesture: stationv1.Gesture_GESTURE_LONG}}},
		{Kind: &stationv1.Event_State{State: &stationv1.StateChanged{State: stationv1.State_STATE_SPEAKING}}},
		{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{Command: "listen"}}},
		{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{Command: "next"}}},
		{Kind: &stationv1.Event_TimerFired{TimerFired: &stationv1.TimerFired{Kind: "alarm"}}},
		{Kind: &stationv1.Event_Stopwatch{Stopwatch: &stationv1.StopwatchStopped{ElapsedSeconds: 65}}},
	}
	for _, ev := range events {
		if err := env.cl.Event(ev); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "events", func() bool {
		ha.mu.Lock()
		defer ha.mu.Unlock()
		return ha.volume == "35/true" && ha.button == "action_long" && ha.fired == "alarm"
	})
	waitFor(t, "listen on the remote's word", func() bool { return env.station.count(isListen) == 1 })
	waitFor(t, "media command", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(cmds) == 1 && cmds[0] == "next"
	})
	// alarm and stopwatch: two phrases in turn
	waitFor(t, "alarm announcement", func() bool { return tts.spoken.Load() >= 1 })
	env.playbackFinished(t, false)
	waitFor(t, "stopwatch announcement", func() bool { return tts.spoken.Load() == 2 })
	ov := env.h.overview()
	st := ov.Stations[0]
	if st.State != "speaking" || st.Volume == nil || *st.Volume != 35 || st.Muted == nil || !*st.Muted {
		t.Fatalf("station in the overview: %+v", st)
	}
}

type recordingHA struct {
	haNop
	mu                    sync.Mutex
	volume, button, fired string
}

func (r *recordingHA) Volume(_ string, level uint32, muted bool) {
	r.mu.Lock()
	r.volume = strings.Join([]string{itoa(int(level)), boolString(muted)}, "/")
	r.mu.Unlock()
}

func (r *recordingHA) Button(_, button, gesture string) {
	r.mu.Lock()
	r.button = button + "_" + gesture
	r.mu.Unlock()
}

func (r *recordingHA) ScheduleFired(_, kind, _ string) {
	r.mu.Lock()
	r.fired = kind
	r.mu.Unlock()
}

func itoa(n int) string { return strconv.Itoa(n) }

func boolString(b bool) string { return strconv.FormatBool(b) }

// The station's WARN/ERROR go into the UI log ring.
func TestStationLogsRing(t *testing.T) {
	env := newReplyEnv(t, "", "", &scriptModel{reply: answering("ок")})
	conn := &stationConn{h: env.h.connParts(), sess: env.h.c.snapshotSession(testDevice), ctx: context.Background()}
	conn.onLogs(&stationv1.LogBatch{Lines: []*stationv1.LogLine{
		{Process: "cheshired", Level: "warn", Text: "wifi slow"},
		{Process: "cheshire-audiod", Level: "error", Text: "xrun"},
	}})
	all := env.h.logs.newest(10, "", false)
	if len(all) != 2 || all[0].Text != "xrun" || all[0].Level != "ERROR" || all[0].Station != "Спальня" {
		t.Fatalf("logs: %+v", all)
	}
	if got := env.h.logs.newest(10, "", true); len(got) != 1 {
		t.Fatalf("ERROR only: %+v", got)
	}
	if got := env.h.logs.newest(10, "OTHER", false); len(got) != 0 {
		t.Fatalf("another station: %+v", got)
	}
}

func TestLogRingWraps(t *testing.T) {
	var r logRing
	for i := range stationLogsKeep + 5 {
		r.add(uiapi.LogLine{Text: itoa(i), Level: "WARN"})
	}
	got := r.newest(stationLogsKeep+10, "", false)
	if len(got) != stationLogsKeep || got[0].Text != itoa(stationLogsKeep+4) {
		t.Fatalf("ring: %d, first %q", len(got), got[0].Text)
	}
}

// The hub offers a bundle to a station that has just connected right away, on Connect
// (internal/hub/updates decides whether it is newer than its firmware).
func TestConnectOffersUpdateImmediately(t *testing.T) {
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	h.upd = &fakeUpdates{version: "20261129-1"}
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &recordingStation{}
	connectWithHello(t, ctx, addr, &stationv1.Hello{DeviceId: testDevice, FirmwareVersion: "20261101-1"}, st)
	waitFor(t, "update offer", func() bool {
		return st.count(func(c *stationv1.Command) bool { return c.GetUpdate() != nil }) == 1
	})
	sess := h.c.snapshotSession(testDevice)
	if sess.lastOffer().IsZero() || len(h.UpdateSessions()) != 1 || h.UpdateSessions()[0].Firmware() != "20261101-1" {
		t.Fatal("offer time not remembered, or the session is not visible to distribution")
	}
}
