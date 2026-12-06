package music

import (
	"context"
	"encoding/binary"
	"io"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// gatedDownlink — a network that stops accepting writes for a while. Frames that came during such a
// pause must not be silently dropped: on the speaker that is a hole.
type gatedDownlink struct {
	mu      sync.Mutex
	gate    chan struct{}
	started chan struct{}
	seqs    []uint32
}

func newGatedDownlink() *gatedDownlink {
	return &gatedDownlink{started: make(chan struct{}, 1)}
}

func (g *gatedDownlink) Send(dn *stationv1.Downlink) error {
	a := dn.GetAudio()
	if a == nil {
		return nil
	}
	g.mu.Lock()
	gate := g.gate
	g.mu.Unlock()
	if gate != nil {
		select {
		case g.started <- struct{}{}:
		default:
		}
		<-gate
	}
	g.mu.Lock()
	g.seqs = append(g.seqs, binary.LittleEndian.Uint32(a.Data))
	g.mu.Unlock()
	return nil
}

func (g *gatedDownlink) Kill(error) {}

func (g *gatedDownlink) block() {
	g.mu.Lock()
	g.gate = make(chan struct{})
	g.mu.Unlock()
}

func (g *gatedDownlink) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.seqs)
}

func (g *gatedDownlink) sequences() []uint32 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]uint32(nil), g.seqs...)
}

// A live case on 2026-11-22: Wi-Fi broke the send pace, and while a pending send had not finished,
// the loop dropped fresh frames. After the network recovered, the music went on with a hole. The
// frames queue must cushion such a pause.
func TestSpotifyQueuesFramesWhileSendIsStuck(t *testing.T) {
	stream := newGatedDownlink()
	s := newTestSpotify(&fakeStations{online: stream}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newPump(s, bundleKey{station: testDevice, account: defaultAccount}, "Спальня").run(ctx, pr)
	}()
	go func() {
		frame := make([]byte, 3840)
		for marker := uint32(0); ; marker++ {
			binary.LittleEndian.PutUint32(frame, marker)
			if _, err := pw.Write(frame); err != nil {
				return
			}
		}
	}()
	defer func() { _ = pw.Close() }()

	waitFor(t, "warm-up sent", func() bool { return stream.count() >= primeFrames })
	stream.block()
	select {
	case <-stream.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the next send did not stall")
	}
	// While the write is stuck, the source manages to give a few frames. The old code dropped them;
	// now they must stay in the queue.
	time.Sleep(150 * time.Millisecond)
	close(stream.gate)
	after := stream.count()
	waitFor(t, "the feed recovered", func() bool { return stream.count() >= after+20 })

	cancel()
	_ = pw.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("streamPCM did not stop")
	}

	seqs := stream.sequences()
	if len(seqs) < 20 {
		t.Fatalf("too few frames: %d", len(seqs))
	}
	for i, seq := range seqs {
		if seq != uint32(i) {
			t.Fatalf("frame %d has seq=%d: the network pause dropped sound", i, seq)
		}
	}
}

// pumpEnv — a pump without a FIFO reader: the test itself does what the run loop would do.
type pumpEnv struct {
	p     *pump
	st    *recordingStation
	now   time.Time
	ctx   context.Context
	frame []byte
}

func newPumpEnv(t *testing.T) *pumpEnv {
	t.Helper()
	st := &recordingStation{}
	s := newTestSpotify(&fakeStations{online: st}, nil)
	e := &pumpEnv{st: st, now: time.Unix(1000, 0), ctx: context.Background(), frame: make([]byte, frameBytes)}
	e.p = newPump(s, bundleKey{station: testDevice, account: defaultAccount}, "Спальня")
	e.p.now = func() time.Time { return e.now }
	return e
}

// feed — n frames; after each it waits for the send, like the loop.
func (e *pumpEnv) feed(n int) {
	for range n {
		e.p.onFrame(e.ctx, e.frame)
		if e.p.pending != nil {
			e.p.onResult(e.ctx, <-e.p.pending)
		}
	}
}

func TestPumpPrimesThenStreamsWithOwnSeq(t *testing.T) {
	e := newPumpEnv(t)
	e.feed(primeFrames - 1)
	if e.st.plays() != 0 || e.p.state != statePrime {
		t.Fatal("the stream opened before a full warm-up")
	}
	e.feed(1)
	if e.st.plays() != 1 || e.p.state != stateSent || len(e.st.frames()) != primeFrames {
		t.Fatalf("start: play %d, %d frames, %v", e.st.plays(), len(e.st.frames()), e.p.state)
	}
	e.feed(3)
	for i, f := range e.st.frames() {
		if f.Seq != uint32(i) {
			t.Fatalf("frame %d: seq %d", i, f.Seq)
		}
	}
	if got := e.p.stats.sent.Load(); got != primeFrames+3 {
		t.Fatalf("%d sent", got)
	}
}

// A music pause longer than stuckAfter: the speaker took the stream down, the next frame opens a new one with seq 0.
func TestPumpIdleResetsStream(t *testing.T) {
	e := newPumpEnv(t)
	e.feed(primeFrames)
	e.now = e.now.Add(idleReset + time.Second)
	e.p.onTick(e.ctx)
	if e.p.state != statePrime {
		t.Fatalf("after idling %v", e.p.state)
	}
	e.feed(primeFrames)
	frames := e.st.frames()
	if e.st.plays() != 2 || frames[len(frames)-primeFrames].Seq != 0 {
		t.Fatal("the new stream did not open from zero")
	}
}

// The stop word: the stream is dropped, 2 s of frames go to waste, then the warm-up again.
func TestPumpKickHoldsStart(t *testing.T) {
	e := newPumpEnv(t)
	e.feed(primeFrames)
	e.p.onKick(e.ctx)
	if e.p.state != stateHold {
		t.Fatalf("after kick %v", e.p.state)
	}
	e.feed(primeFrames * 2)
	if e.st.plays() != 1 {
		t.Fatal("the stream opened during the freeze: \"stop twice\"")
	}
	e.now = e.now.Add(holdAfterKick + time.Millisecond)
	e.feed(primeFrames)
	if e.st.plays() != 2 {
		t.Fatal("the stream did not open after the freeze")
	}
}

// A send stuck longer than stallReset: the stream is dead, the next warm-up opens a new one.
func TestPumpStalledSendResets(t *testing.T) {
	e := newPumpEnv(t)
	e.feed(primeFrames)
	e.p.onFrame(e.ctx, e.frame)
	stuck := e.p.pending
	e.now = e.now.Add(stallReset + time.Second)
	e.p.onTick(e.ctx)
	if e.p.pending != nil || e.p.state != statePrime {
		t.Fatalf("the stall was not reset: %v", e.p.state)
	}
	if err := <-stuck; err != nil { // the goroutine got there by itself
		t.Logf("stuck send: %v", err)
	}
	if e.p.stats.restarts.Load() != 1 {
		t.Fatal("the restart was not counted")
	}
}

// The third send error in a row kills the session; an unsent warm-up does not count.
func TestPumpKillsSessionAfterThreeFailures(t *testing.T) {
	e := newPumpEnv(t)
	e.st.fail = io.ErrClosedPipe
	for range 3 {
		e.feed(primeFrames)
	}
	if e.st.killed != 1 {
		t.Fatalf("session killed %d times", e.st.killed)
	}
	if got := e.p.stats.sent.Load(); got != 0 {
		t.Fatalf("failed frames counted as sent: %d", got)
	}
}

// twoStations — two online stations "a" and "b", each writing its own.
type twoStations struct{ a, b *recordingStation }

func (t twoStations) List() []StationInfo {
	return []StationInfo{{DeviceID: "a", Name: "Спальня"}, {DeviceID: "b", Name: "Кухня"}}
}
func (t twoStations) Online(id string) Station {
	switch id {
	case "a":
		return t.a
	case "b":
		return t.b
	}
	return nil
}
func (twoStations) TurnDevice(context.Context) string { return "" }
func (twoStations) TurnPerson(context.Context) string { return "" }
func (twoStations) Person(string) (string, bool)      { return "", false }

func (r *recordingStation) stops() []uint32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []uint32
	for _, m := range r.msgs {
		if st := m.GetCommand().GetStop(); st != nil {
			out = append(out, st.GetStreamId())
		}
	}
	return out
}

// A personal bundle plays where it was called: «включи на кухне» closes the stream in the bedroom at
// once and opens a new one in the kitchen; without a direction the sound goes nowhere.
func TestPersonalPumpFollowsRoute(t *testing.T) {
	st := twoStations{a: &recordingStation{}, b: &recordingStation{}}
	s := newTestSpotify(&fakeStations{}, nil)
	s.stations = st
	e := &pumpEnv{now: time.Unix(1000, 0), ctx: context.Background(), frame: make([]byte, frameBytes)}
	e.p = newPump(s, bundleKey{account: "acc-tasya"}, "Cheshire · Тася")
	e.p.now = func() time.Time { return e.now }

	e.feed(primeFrames)
	if st.a.plays()+st.b.plays() != 0 {
		t.Fatal("sound without a direction went to a station")
	}
	s.setRoute("acc-tasya", "a")
	e.feed(primeFrames + 2)
	if st.a.plays() != 1 || e.p.station != "a" {
		t.Fatalf("bedroom: play %d", st.a.plays())
	}
	first := e.p.streamID
	s.setRoute("acc-tasya", "b")
	e.feed(primeFrames)
	if got := st.a.stops(); len(got) != 1 || got[0] != first {
		t.Fatalf("the stream in the bedroom was not closed: %v", got)
	}
	if st.b.plays() != 1 || e.p.station != "b" {
		t.Fatalf("kitchen: play %d", st.b.plays())
	}
}

// Someone else's music sounds in the station: this account's pump is silent, and its open stream is closed.
func TestPumpYieldsToOwner(t *testing.T) {
	e := newPumpEnv(t)
	e.feed(primeFrames + 1)
	e.p.s.claimForPlay(testDevice, "acc-tasya")
	e.feed(primeFrames * 2)
	if got := e.st.stops(); len(got) != 1 || e.st.plays() != 1 || e.p.state != statePrime {
		t.Fatalf("did not yield: stops %v plays %d %v", got, e.st.plays(), e.p.state)
	}
}
