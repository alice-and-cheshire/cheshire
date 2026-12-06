package alarm

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/ringtone"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

// fakeOut is audiod without a socket: what was announced, how much sound was sent, what was removed.
type fakeOut struct {
	mu      sync.Mutex
	playErr error
	plays   []*stationv1.PlayStream
	frames  []*stationv1.AudioFrame
	stops   []*stationv1.StopStream
}

func (f *fakeOut) Play(p *stationv1.PlayStream) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.playErr != nil {
		return f.playErr
	}
	f.plays = append(f.plays, p)
	return nil
}
func (f *fakeOut) Frame(fr *stationv1.AudioFrame) {
	f.mu.Lock()
	f.frames = append(f.frames, fr)
	f.mu.Unlock()
}
func (f *fakeOut) Stop(s *stationv1.StopStream) {
	f.mu.Lock()
	f.stops = append(f.stops, s)
	f.mu.Unlock()
}

// samplesOf counts the samples in the frames of stream.
func (f *fakeOut) samplesOf(stream uint32) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, fr := range f.frames {
		if fr.StreamId == stream {
			n += len(fr.Data) / 2
		}
	}
	return n
}

func peak(data []byte) float64 {
	p := 0.0
	for i := 0; i+1 < len(data); i += 2 {
		p = math.Max(p, math.Abs(float64(int16(binary.LittleEndian.Uint16(data[i:])))))
	}
	return p
}

type stopped struct {
	ring Ring
	out  Outcome
}

var t0 = time.Date(2026, 11, 29, 7, 0, 0, 0, time.UTC)

func newTest(t *testing.T) (*Controller, *fakeOut, *[]stopped) {
	t.Helper()
	out := &fakeOut{}
	var got []stopped
	var mu sync.Mutex
	c := New(Config{Out: out, OnStopped: func(r Ring, o Outcome) { mu.Lock(); got = append(got, stopped{r, o}); mu.Unlock() }})
	return c, out, &got
}

func ring(id, kind string) Ring {
	return Ring{Rec: timers.Record{ID: id, Kind: kind, Label: "паста"}}
}

// run calls Pump every 40 ms from from to to (like the tick of Run).
func run(c *Controller, from, to time.Time) {
	for now := from; !now.After(to); now = now.Add(40 * time.Millisecond) {
		c.Pump(now)
	}
}

func TestEnvelope(t *testing.T) {
	e := DefaultEnvelope
	for _, tc := range []struct {
		at   time.Duration
		want float64
	}{{-time.Second, 0.3}, {0, 0.3}, {15 * time.Second, 0.65}, {30 * time.Second, 1}, {time.Hour, 1}} {
		if got := e.Gain(tc.at); math.Abs(got-tc.want) > 1e-9 {
			t.Fatalf("Gain(%v) = %v, want %v", tc.at, got, tc.want)
		}
	}
	if (Envelope{}).Gain(0) != 1 {
		t.Fatal("no fade-in means full right away")
	}
	if CapFor(timers.KindAlarm) != 10*time.Minute || CapFor(timers.KindTimer) != time.Minute || CapFor(timers.KindReminder) != time.Minute {
		t.Fatal("ceilings")
	}
}

// Sound goes in real time with a small headroom, on the ALERT channel, and grows from 30% to full.
func TestRingStreamsAndRamps(t *testing.T) {
	c, out, _ := newTest(t)
	c.Start(ring("t1", timers.KindTimer), t0)
	if len(out.plays) != 1 || out.plays[0].Channel != stationv1.Channel_CHANNEL_ALERT ||
		out.plays[0].Format.SampleRate != ringtone.Rate || out.plays[0].Format.Channels != 1 {
		t.Fatalf("announcement %v", out.plays)
	}
	stream := out.plays[0].StreamId
	run(c, t0, t0.Add(10*time.Second))
	got := out.samplesOf(stream)
	// 10 s + 240 ms headroom + 80 ms opening silence, to within a frame
	want := int((10*time.Second + 240*time.Millisecond + 80*time.Millisecond) * ringtone.Rate / time.Second)
	if got < want-960 || got > want+960 {
		t.Fatalf("sent %d samples in 10 s, want ~%d", got, want)
	}
	// the volume grows: the peak of the first second is below the peak after 30 s
	out.mu.Lock()
	var early float64
	for _, fr := range out.frames[:30] {
		early = math.Max(early, peak(fr.Data))
	}
	out.mu.Unlock()
	run(c, t0.Add(10*time.Second), t0.Add(35*time.Second))
	out.mu.Lock()
	var late float64
	for _, fr := range out.frames[len(out.frames)-40:] {
		late = math.Max(late, peak(fr.Data))
	}
	out.mu.Unlock()
	full := 0.5 * 32767
	if early > 0.36*full || late < 0.95*full {
		t.Fatalf("fade-in: start %v, after 30 s %v (full %v)", early, late, full)
	}
	if _, ok := c.Current(); !ok || !c.Ringing() {
		t.Fatal("the ring is gone")
	}
}

// Ceiling: a timer gets a minute, an alarm ten, then AlarmStopped{by: timeout}.
func TestCapStopsWithTimeout(t *testing.T) {
	c, out, got := newTest(t)
	c.Start(ring("t1", timers.KindTimer), t0)
	run(c, t0, t0.Add(59*time.Second))
	if len(*got) != 0 {
		t.Fatal("too early")
	}
	c.Pump(t0.Add(time.Minute))
	if len(*got) != 1 || (*got)[0].out.By != ByTimeout || (*got)[0].ring.Rec.ID != "t1" || c.Ringing() {
		t.Fatalf("after a minute %v", *got)
	}
	if len(out.stops) != 1 || out.stops[0].StreamId != out.plays[0].StreamId {
		t.Fatalf("stream not removed: %v", out.stops)
	}
	n := len(out.frames)
	c.Pump(t0.Add(61 * time.Second))
	if len(out.frames) != n {
		t.Fatal("sound after the end")
	}

	c.Start(ring("a1", timers.KindAlarm), t0)
	c.Pump(t0.Add(9 * time.Minute))
	if len(*got) != 1 {
		t.Fatal("the alarm went quiet before 10 minutes")
	}
	c.Pump(t0.Add(10 * time.Minute))
	if len(*got) != 2 || (*got)[1].out.By != ByTimeout {
		t.Fatalf("alarm: %v", *got)
	}
}

// Stop and "snooze": by id or the current one; another id does not touch the ring.
func TestStopAndSnooze(t *testing.T) {
	c, out, got := newTest(t)
	c.Start(ring("a1", timers.KindAlarm), t0)
	if c.Stop("other", ByHub) || c.Snooze("other", ByHub, 0) {
		t.Fatal("stopped someone else's ring")
	}
	if !c.Snooze("", ByButton, 0) {
		t.Fatal("not snoozed")
	}
	if o := (*got)[0].out; o.By != ByButton || o.Snooze != DefaultSnooze || !o.Snoozed() {
		t.Fatalf("outcome %+v", o)
	}
	if c.Stop("", ByVoice) {
		t.Fatal("stopped silence")
	}
	c.Start(Ring{Rec: timers.Record{ID: "a1", Kind: timers.KindAlarm}, Snoozed: true}, t0.Add(9*time.Minute))
	if !c.Stop("a1", ByVoice) || (*got)[1].out.By != ByVoice || (*got)[1].out.Snoozed() || !(*got)[1].ring.Snoozed {
		t.Fatalf("stop by voice: %v", *got)
	}
	if len(out.stops) != 2 {
		t.Fatalf("streams removed %d times", len(out.stops))
	}
	c.Start(ring("a2", timers.KindAlarm), t0)
	c.Snooze("a2", ByHub, 5*time.Minute)
	if (*got)[2].out.Snooze != 5*time.Minute {
		t.Fatal("duration from the hub's command")
	}
}

// A new ring replaces the one in progress: the old one is ended, the new one sounds in its own stream.
func TestNewRingSupersedes(t *testing.T) {
	c, out, got := newTest(t)
	c.Start(ring("t1", timers.KindTimer), t0)
	c.Start(ring("a1", timers.KindAlarm), t0.Add(time.Second))
	if len(*got) != 1 || (*got)[0].ring.Rec.ID != "t1" {
		t.Fatalf("replaced: %v", *got)
	}
	if cur, _ := c.Current(); cur.Rec.ID != "a1" || len(out.plays) != 2 || out.plays[0].StreamId == out.plays[1].StreamId {
		t.Fatal("the new ring is not in a new stream")
	}
}

// While the speaker listens or talks, the ring is quiet; afterwards the volume comes back.
func TestDucking(t *testing.T) {
	c, out, _ := newTest(t)
	c.Start(ring("a1", timers.KindAlarm), t0)
	run(c, t0, t0.Add(40*time.Second))
	loud := 0.0
	out.mu.Lock()
	for _, fr := range out.frames[len(out.frames)-50:] {
		loud = math.Max(loud, peak(fr.Data))
	}
	out.mu.Unlock()
	c.SetDucked(true)
	from := len(out.frames)
	run(c, t0.Add(40*time.Second), t0.Add(45*time.Second))
	quiet := 0.0
	out.mu.Lock()
	for _, fr := range out.frames[from+2:] { // the first frame slides down smoothly
		quiet = math.Max(quiet, peak(fr.Data))
	}
	out.mu.Unlock()
	if quiet > loud*(defaultDuckGain+0.01) || quiet == 0 {
		t.Fatalf("ducking: %v versus %v", quiet, loud)
	}
	c.SetDucked(false)
	run(c, t0.Add(45*time.Second), t0.Add(50*time.Second))
	out.mu.Lock()
	back := 0.0
	for _, fr := range out.frames[len(out.frames)-50:] {
		back = math.Max(back, peak(fr.Data))
	}
	out.mu.Unlock()
	if back < 0.95*loud {
		t.Fatalf("the volume did not come back: %v of %v", back, loud)
	}
}

// audiod did not accept the stream: retry once a second; reconnected: a new stream.
func TestAnnounceRetryAndReconnect(t *testing.T) {
	c, out, _ := newTest(t)
	out.playErr = errors.New("audiod not connected")
	c.Start(ring("t1", timers.KindTimer), t0)
	run(c, t0, t0.Add(900*time.Millisecond))
	if len(out.frames) != 0 {
		t.Fatal("frames without a stream")
	}
	out.mu.Lock()
	out.playErr = nil
	out.mu.Unlock()
	c.Pump(t0.Add(1100 * time.Millisecond))
	if len(out.plays) != 1 || len(out.frames) == 0 {
		t.Fatal("not announced after a refusal")
	}
	first := out.plays[0].StreamId
	c.Reconnected()
	c.Pump(t0.Add(1200 * time.Millisecond))
	if len(out.plays) != 2 || out.plays[1].StreamId == first {
		t.Fatalf("after reconnect %v", out.plays)
	}
	// the process stalled for 5 s: the sound is not caught up in a burst
	n := out.samplesOf(out.plays[1].StreamId)
	c.Pump(t0.Add(6200 * time.Millisecond))
	if sent := out.samplesOf(out.plays[1].StreamId) - n; sent > int(1500*time.Millisecond*ringtone.Rate/time.Second) {
		t.Fatalf("after the stall %d samples were sent", sent)
	}
}

// End of stream from audiod: removed by someone else means the hub stopped it, the watchdog means re-announce.
func TestStreamFinished(t *testing.T) {
	c, out, got := newTest(t)
	c.Start(ring("t1", timers.KindTimer), t0)
	stream := out.plays[0].StreamId
	if c.StreamFinished(stream+100, true, false) {
		t.Fatal("another stream taken for the ring")
	}
	if !c.StreamFinished(stream, true, true) || len(*got) != 0 {
		t.Fatal("watchdog: the ring must go on")
	}
	c.Pump(t0.Add(40 * time.Millisecond))
	if len(out.plays) != 2 {
		t.Fatal("not re-announced after the watchdog")
	}
	if !c.StreamFinished(out.plays[1].StreamId, true, false) || len(*got) != 1 || (*got)[0].out.By != ByHub {
		t.Fatalf("removed by the hub: %v", *got)
	}
	if len(out.stops) != 0 {
		t.Fatal("no need to remove a removed stream again")
	}
}

func TestRunPumpsUntilCancelled(t *testing.T) {
	c, out, _ := newTest(t)
	c.Start(ring("t1", timers.KindTimer), time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	time.Sleep(150 * time.Millisecond)
	cancel()
	<-done
	if out.samplesOf(out.plays[0].StreamId) <= int(320*time.Millisecond*ringtone.Rate/time.Second) {
		t.Fatal("Run did not send sound")
	}
}
