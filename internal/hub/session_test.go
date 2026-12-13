package hub

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/station/session"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	xhttp2 "golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/protobuf/proto"
)

// openRawStream — a station stream without the client wrapper: a station that reads and sends
// nothing unless asked.
func openRawStream(t *testing.T, ctx context.Context, addr string) (stationv1connect.StationServiceConnectClientStream, *http.Client) {
	t.Helper()
	// A small receive window: a station that does not read hits it at once, not after a gigabyte
	// in the client's buffer.
	proto := &http.Protocols{}
	proto.SetUnencryptedHTTP2(true)
	hc := &http.Client{Transport: &http.Transport{
		Protocols: proto,
		HTTP2:     &http.HTTP2Config{MaxReceiveBufferPerStream: 256 << 10, MaxReceiveBufferPerConnection: 1 << 20},
	}}
	svc := stationv1connect.NewStationServiceClient(connect.NewClient(
		connecthttp.NewTransport(hc, addr, connecthttp.WithGRPC())))
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("authorization", "Bearer "+testToken)
	stream, err := svc.Connect(callCtx)
	if err != nil {
		t.Fatal(err)
	}
	return stream, hc
}

func helloUplink() *stationv1.Uplink {
	return &stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: &stationv1.Hello{DeviceId: testDevice}}}
}

// A live case on 2026-11-02 08:18:52: the Spotify goroutine held a session snapshot and sent a
// frame after the Connect handler had already returned; http2 panics ("Write called after Handler
// finished"), the whole hub went down, and the sound on every station with it. Frames after the
// session ends must simply be an error.
func TestSendAfterDisconnectIsAnError(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	addr := serveHub(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connectStation(t, ctx, addr, &recordingStation{})

	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil })
	sess := h.c.snapshotSession(testDevice)

	// A writer like Spotify's: a session snapshot and frames from its own goroutine.
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		frame := &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
			StreamId: 3000, Data: make([]byte, 3840),
		}}}
		for {
			select {
			case <-stop:
				return
			default:
				_ = sess.send(frame)
				time.Sleep(time.Millisecond)
			}
		}
	}()

	time.Sleep(50 * time.Millisecond)
	cancel() // the station left
	waitFor(t, "session removed", func() bool { return h.c.snapshotSession(testDevice) == nil })
	time.Sleep(100 * time.Millisecond) // frames after the handler's end
	close(stop)
	<-finished
}

// Keepalive writes to the same stream as everyone else: bypassing the mutex, envelopes got mixed
// (-race catches it at once; in production it was "write envelope: short write").
func TestKeepaliveDoesNotRaceWithWriters(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.keepalive = time.Millisecond
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &recordingStation{}
	connectStation(t, ctx, addr, st)
	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil })
	sess := h.c.snapshotSession(testDevice)
	for i := range 200 {
		if err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
			StreamId: 3000, Seq: uint32(i), Data: make([]byte, 512),
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "all frames", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return len(st.frames) == 200
	})
}

// The station reconnected: the old session is killed, and its end does not remove the new one.
func TestReconnectReplacesZombie(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	addr := serveHub(t, h)

	first := &recordingStation{}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	connectStation(t, ctx1, addr, first)
	waitFor(t, "first session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	old := h.c.snapshotSession(testDevice)

	second := &recordingStation{}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	connectStation(t, ctx2, addr, second)
	waitFor(t, "second session", func() bool {
		s := h.c.snapshotSession(testDevice)
		return s != nil && s != old
	})
	// the first client has not left yet, but the zombie ends by itself and does not touch the new one
	waitFor(t, "old one closed", func() bool { return old.send(&stationv1.Downlink{}) != nil })
	time.Sleep(50 * time.Millisecond)
	if h.c.snapshotSession(testDevice) == nil {
		t.Fatal("the zombie's end removed the live session")
	}
}

// The station died silently: no telemetry, no RST. The session is removed by itself.
func TestSilentStationIsDropped(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.uplinkSilence = 100 * time.Millisecond
	h.loop.live.every = 20 * time.Millisecond
	addr := serveHub(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, cl := openRawStream(t, ctx, addr)
	defer cl.CloseIdleConnections()
	if err := stream.Send(helloUplink()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	waitFor(t, "silent station removed", func() bool { return h.c.snapshotSession(testDevice) == nil })
}

// A write is stuck on the flow control of a station that does not read. The session must end by
// itself, and the Send in flight must wake up: HTTP/2 does not react to cancelling the context.
func TestStuckSendIsAborted(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.stuckSend = 100 * time.Millisecond
	h.loop.live.every = 20 * time.Millisecond
	addr := serveHub(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, cl := openRawStream(t, ctx, addr)
	defer cl.CloseIdleConnections()
	if err := stream.Send(helloUplink()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	sess := h.c.snapshotSession(testDevice)

	// the station does not read (nobody calls Receive): the window runs out and the write stalls
	errc := make(chan error, 1)
	var sent atomic.Int64
	go func() {
		frame := &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
			StreamId: 3000, Data: make([]byte, 1<<20),
		}}}
		for {
			if err := sess.send(frame); err != nil {
				errc <- err
				return
			}
			sent.Add(1)
		}
	}()
	select {
	case err := <-errc:
		t.Logf("write woken: %v", err)
	case <-time.After(30 * time.Second): // under -race the client's window does not fill at once
		t.Fatalf("the stuck write was not woken: %d frames, write in flight %v, closed %v",
			sent.Load(), sess.stuck(time.Now(), 0), sess.closed.Load())
	}
	waitFor(t, "session removed", func() bool { return h.c.snapshotSession(testDevice) == nil })
}

// nginx announces a 2^31 window, so behind it a write stalls not on flow control but on TCP:
// RST_STREAM does not overtake it, and the server's write timeout must wake it. The client here is
// nginx without nginx: a huge window, and the socket is not read any further.
func TestTCPStallIsAborted(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.stuckSend = 100 * time.Millisecond
	h.loop.live.every = 20 * time.Millisecond
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithGRPC())
	http2Server := NewHTTP2Server()
	http2Server.WriteByteTimeout = 300 * time.Millisecond
	addr := newH2CServerWith(t, http2Server, WithStreamControl(mux))

	conn, err := net.Dial("tcp", strings.TrimPrefix(addr, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.(*net.TCPConn).SetReadBuffer(64 << 10)
	if _, err := conn.Write([]byte(xhttp2.ClientPreface)); err != nil {
		t.Fatal(err)
	}
	fr := xhttp2.NewFramer(conn, conn)
	if err := fr.WriteSettings(xhttp2.Setting{ID: xhttp2.SettingInitialWindowSize, Val: 0x7fffffff}); err != nil {
		t.Fatal(err)
	}
	if err := fr.WriteWindowUpdate(0, 0x7fff0000); err != nil {
		t.Fatal(err)
	}
	var hb bytes.Buffer
	enc := hpack.NewEncoder(&hb)
	for _, f := range [][2]string{
		{":method", "POST"}, {":scheme", "http"}, {":authority", "hub"},
		{":path", stationv1connect.StationServiceConnectProcedure},
		{"content-type", "application/grpc"}, {"te", "trailers"},
		{"authorization", "Bearer " + testToken},
	} {
		if err := enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fr.WriteHeaders(xhttp2.HeadersFrameParam{StreamID: 1, BlockFragment: hb.Bytes(), EndHeaders: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := proto.Marshal(helloUplink())
	if err != nil {
		t.Fatal(err)
	}
	envelope := append([]byte{0}, binary.BigEndian.AppendUint32(nil, uint32(len(raw)))...)
	if err := fr.WriteData(1, false, append(envelope, raw...)); err != nil {
		t.Fatal(err)
	}
	// the socket is not read any further
	waitFor(t, "session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	sess := h.c.snapshotSession(testDevice)

	errc := make(chan error, 1)
	go func() {
		frame := &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
			StreamId: 3000, Data: make([]byte, 256<<10),
		}}}
		for {
			if err := sess.send(frame); err != nil {
				errc <- err
				return
			}
		}
	}()
	select {
	case err := <-errc:
		t.Logf("write woken: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("a write stalled on TCP was not woken")
	}
	waitFor(t, "session removed", func() bool { return h.c.snapshotSession(testDevice) == nil })
}

// fakeHA — an HA face that remembers station availability in order.
type fakeHA struct {
	haNop
	mu    sync.Mutex
	avail []string
}

func (f *fakeHA) Announce(string, hamqtt.DeviceInfo) {
	f.mu.Lock()
	f.avail = append(f.avail, "online")
	f.mu.Unlock()
}

func (f *fakeHA) Offline(string) {
	f.mu.Lock()
	f.avail = append(f.avail, "offline")
	f.mu.Unlock()
}

func availability(f *fakeHA) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.avail...)
}

// The zombie ends when the station is already connected through a new session: its offline would
// land on top of online, and the live speaker would stay unavailable in HA.
func TestZombieDoesNotMarkStationOffline(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	ha := &fakeHA{}
	h.c.ha = faceOf(ha)
	addr := serveHub(t, h)

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	connectStation(t, ctx1, addr, &recordingStation{})
	waitFor(t, "first session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	old := h.c.snapshotSession(testDevice)

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	connectStation(t, ctx2, addr, &recordingStation{})
	waitFor(t, "second session", func() bool {
		s := h.c.snapshotSession(testDevice)
		return s != nil && s != old
	})
	waitFor(t, "old one closed", func() bool { return old.closed.Load() })
	time.Sleep(50 * time.Millisecond)
	got := availability(ha)
	if len(got) == 0 || got[len(got)-1] != "online" {
		t.Fatalf("availability in HA: %v", got)
	}
}

// But a station really leaving is visible in HA.
func TestDisconnectMarksStationOffline(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	ha := &fakeHA{}
	h.c.ha = faceOf(ha)
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connectStation(t, ctx, addr, &recordingStation{})
	waitFor(t, "session", func() bool { return h.c.snapshotSession(testDevice) != nil })
	cancel()
	waitFor(t, "session removed", func() bool { return h.c.snapshotSession(testDevice) == nil })
	got := availability(ha)
	if len(got) == 0 || got[len(got)-1] != "offline" {
		t.Fatalf("availability in HA: %v", got)
	}
}

// The pulse is not a new Welcome: the station gets the config once per session, otherwise
// cheshired dropped the turn every 30 s and the ring went dark before the answer (2026-11-29).
func TestKeepaliveIsNotANewWelcome(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.keepalive = 5 * time.Millisecond
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &recordingStation{}
	connectStation(t, ctx, addr, st)
	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil })
	time.Sleep(100 * time.Millisecond) // ~20 pulses
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.welcomes != 1 {
		t.Fatalf("the station got Welcome %d times, want 1", st.welcomes)
	}
}

// Every pulse carries the hub's clock of the moment, not the connect time: the station's clock
// display follows it between reconnects (issue #6), and it is still one Welcome for the station.
func TestKeepaliveCarriesFreshServerTime(t *testing.T) {
	h := newTestHub(discardLog(), Config{SpeachesURL: "http://stt.invalid", TTSURL: "ws://tts.invalid"}, testRegistry(t))
	h.loop.live.keepalive = 5 * time.Millisecond
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	times := map[time.Time]bool{}
	st := &recordingStation{}
	cl, err := session.Connect(ctx, session.Config{
		BaseURL: addr, Token: testToken, Hello: &stationv1.Hello{DeviceId: testDevice, BootId: "boot-1"},
		HTTPClient: h2cClient(), BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond,
		ServerTime: func(t time.Time) { mu.Lock(); times[t] = true; mu.Unlock() },
	}, st, discardLog())
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, "fresh server_time in pulses", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(times) >= 3
	})
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.welcomes != 1 {
		t.Fatalf("the station got Welcome %d times, want 1", st.welcomes)
	}
}
