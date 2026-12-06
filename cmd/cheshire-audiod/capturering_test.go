package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

// ringSource is a chunk source: each chunk carries its number in the first sample.
type ringSource struct {
	seq      atomic.Int32
	interval time.Duration
	readErr  atomic.Pointer[error]
	reads    atomic.Int32
	reading  atomic.Bool
	reopened atomic.Int32
	overlap  atomic.Bool
}

func (s *ringSource) Read(pcm []int16) error {
	s.reading.Store(true)
	defer s.reading.Store(false)
	s.reads.Add(1)
	if s.interval > 0 {
		time.Sleep(s.interval)
	}
	if p := s.readErr.Load(); p != nil {
		return *p
	}
	pcm[0] = int16(s.seq.Add(1))
	return nil
}

func (s *ringSource) Reopen() error {
	if s.reading.Load() {
		s.overlap.Store(true)
	}
	s.reopened.Add(1)
	return nil
}

func (s *ringSource) Xruns() uint64 { return 7 }

func startRing(t *testing.T, src captureFace, depth int) *captureRing {
	t.Helper()
	r := newCaptureRing(slog.Default(), src, 4, depth)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r.start(ctx)
	return r
}

func TestRingKeepsOrderWhenEngineKeepsUp(t *testing.T) {
	src := &ringSource{interval: time.Millisecond}
	r := startRing(t, src, 8)
	pcm := make([]int16, 4)
	for want := int16(1); want <= 50; want++ {
		if err := r.Read(pcm); err != nil {
			t.Fatal(err)
		}
		if pcm[0] != want {
			t.Fatalf("chunk %d, want %d", pcm[0], want)
		}
	}
	if st := r.stats(); st.lost != 0 || st.xruns != 7 {
		t.Fatalf("stats %+v", st)
	}
}

// The main property: the engine hung for a tick, but reading from the driver did not stop. That
// stop is exactly what gave the overrun on the Mini.
func TestRingReadsOnWhileEngineIsBusy(t *testing.T) {
	src := &ringSource{interval: time.Millisecond}
	r := startRing(t, src, 4)
	deadline := time.Now().Add(5 * time.Second)
	for src.reads.Load() < 40 {
		if time.Now().After(deadline) {
			t.Fatalf("reading stopped at %d without the engine", src.reads.Load())
		}
		time.Sleep(time.Millisecond)
	}
	if r.stats().lost == 0 {
		t.Fatal("a ring of 4 chunks pushed nothing out in 40 reads")
	}
}

// Old chunks are pushed out: the engine catches up with fresh audio and sees no reordering.
func TestRingDropsOldestAndStaysInOrder(t *testing.T) {
	src := &ringSource{interval: time.Millisecond}
	r := startRing(t, src, 4)
	time.Sleep(50 * time.Millisecond)
	pcm := make([]int16, 4)
	var prev int16
	for range 20 {
		if err := r.Read(pcm); err != nil {
			t.Fatal(err)
		}
		if pcm[0] <= prev {
			t.Fatalf("chunk %d after %d", pcm[0], prev)
		}
		prev = pcm[0]
	}
	if prev < 20 {
		t.Fatalf("the engine got stale audio: the last chunk is %d", prev)
	}
}

func TestRingPassesReadErrorWithoutSpinning(t *testing.T) {
	src := &ringSource{}
	boom := errors.New("snd_pcm_readi: failure")
	src.readErr.Store(&boom)
	r := startRing(t, src, 4)
	pcm := make([]int16, 4)
	if err := r.Read(pcm); !errors.Is(err, boom) {
		t.Fatalf("error %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	// A 50 ms pause between attempts: without it there would be hundreds of thousands of reads here.
	if n := src.reads.Load(); n > 10 {
		t.Fatalf("%d reads in 100 ms with a constant error", n)
	}
}

func TestRingReopensBetweenReads(t *testing.T) {
	src := &ringSource{interval: 2 * time.Millisecond}
	r := startRing(t, src, 4)
	for range 5 {
		if err := r.Reopen(); err != nil {
			t.Fatal(err)
		}
	}
	if src.reopened.Load() != 5 {
		t.Fatalf("%d reopens", src.reopened.Load())
	}
	if src.overlap.Load() {
		t.Fatal("Reopen overlapped Read: ALSA is single-threaded on a descriptor")
	}
}

// readOnlySource is a source without Reopen.
type readOnlySource struct{ s *ringSource }

func (r readOnlySource) Read(pcm []int16) error { return r.s.Read(pcm) }

func TestRingReopenWithoutSupport(t *testing.T) {
	r := startRing(t, readOnlySource{&ringSource{interval: time.Millisecond}}, 2)
	if err := r.Reopen(); !errors.Is(err, errNoReopen) {
		t.Fatalf("error %v", err)
	}
}

func TestRingReadWakesOnStop(t *testing.T) {
	fake := newFakeCapture() // no feed: the read hangs, as on a dead PDM
	t.Cleanup(func() { close(fake.done) })
	r := newCaptureRing(slog.Default(), fake, 4, 2)
	ctx, cancel := context.WithCancel(context.Background())
	r.start(ctx)
	done := make(chan error, 1)
	go func() { done <- r.Read(make([]int16, 4)) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not wake up after the stop")
	}
}

func TestRingBacklogShowsLag(t *testing.T) {
	src := &ringSource{interval: time.Millisecond}
	r := startRing(t, src, 8)
	time.Sleep(30 * time.Millisecond)
	if st := r.stats(); st.backlog < 2 {
		t.Fatalf("queue %d with the engine stalled", st.backlog)
	}
	pcm := make([]int16, 4)
	for range 40 {
		_ = r.Read(pcm)
	}
	r.stats()
	for range 40 {
		_ = r.Read(pcm)
	}
	if st := r.stats(); st.backlog > 4 {
		t.Fatalf("queue %d while the engine keeps up", st.backlog)
	}
}
