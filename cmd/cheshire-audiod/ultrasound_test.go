package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/ultrasound"
)

// fakeMeter is a meter without an FFT: returns readings in turn.
type fakeMeter struct {
	mu       sync.Mutex
	readings []ultrasound.Reading
	err      error
	calls    int
	gotLen   int
}

func (f *fakeMeter) Analyze(mics []float32, micsN int) (ultrasound.Reading, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.gotLen = len(mics)
	if f.err != nil {
		return ultrasound.Reading{}, f.err
	}
	r := f.readings[(f.calls-1)%len(f.readings)]
	return r, nil
}

func (f *fakeMeter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// A chunk is taken every ~100 ms; the window is the average bands, the most pronounced tone, the tone count.
func TestUltrasoundTapWindow(t *testing.T) {
	m := &fakeMeter{readings: []ultrasound.Reading{
		{BandDB: [3]float32{-40, -50, -60}},
		{BandDB: [3]float32{-20, -50, -60}, PeakHz: 21000, ProminenceDB: 30, Tone: true},
		{BandDB: [3]float32{-30, -50, -60}, PeakHz: 19000, ProminenceDB: 18, Tone: true},
	}}
	tap := newUltrasoundTap(m, 4, 12, 32*time.Millisecond, slog.New(slog.DiscardHandler))
	if tap.every != 3 {
		t.Fatalf("every %d-th tick", tap.every)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tap.run(ctx)
	mics := make([]float32, 12)
	for range 9 { // 9 ticks → 3 chunks
		tap.push(mics)
		time.Sleep(time.Millisecond)
	}
	deadline := time.Now().Add(2 * time.Second)
	for m.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond)
	w, ok := tap.window()
	if !ok || m.count() != 3 || m.gotLen != 12 {
		t.Fatalf("window %v, %d calls", ok, m.count())
	}
	if w.bandDB != [3]float32{-30, -50, -60} || w.peakHz != 21000 || w.tones != 2 {
		t.Fatalf("window %+v", w)
	}
	// the new window is empty, tones accumulate since start
	if w, _ := tap.window(); w.peakHz != 0 || w.tones != 2 || w.bandDB != [3]float32{} {
		t.Fatalf("reset %+v", w)
	}
	tap.wake() // a trace line: must not break anything without a trace log
}

// The meter thread stalls: the audio thread does not wait, and telemetry turns off.
func TestUltrasoundTapNeverBlocksAndDisables(t *testing.T) {
	tap := newUltrasoundTap(&fakeMeter{readings: []ultrasound.Reading{{}}}, 4, 12, 32*time.Millisecond, slog.New(slog.DiscardHandler))
	began := time.Now()
	for range 30 {
		tap.push(make([]float32, 12))
	}
	if time.Since(began) > 50*time.Millisecond {
		t.Fatal("push waited for the meter thread")
	}
	if _, ok := tap.window(); ok || !tap.disabled.Load() {
		t.Fatal("a lagging meter was not turned off")
	}
	var nilTap *ultrasoundTap
	nilTap.push(nil)
	nilTap.wake()
	if _, ok := nilTap.window(); ok {
		t.Fatal("nil")
	}
}

func TestUltrasoundTapAnalysisError(t *testing.T) {
	m := &fakeMeter{err: errors.New("fft")}
	tap := newUltrasoundTap(m, 4, 12, 32*time.Millisecond, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tap.run(ctx)
	for range 3 {
		tap.push(make([]float32, 12))
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tap.disabled.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !tap.disabled.Load() {
		t.Fatal("an analysis error did not turn telemetry off")
	}
}

func TestBuildUltrasound(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	if m, st := buildUltrasound(log, true, 96000, 3072); m == nil || st.State != stationv1.ModelState_MODEL_STATE_ACTIVE ||
		st.Name != "ultrasound" || st.Family != "ultrasound" {
		t.Fatalf("Midi: %v", st)
	}
	if m, st := buildUltrasound(log, true, 48000, 256); m != nil || st.State != stationv1.ModelState_MODEL_STATE_ABSENT || st.Detail != "capture rate 48000" {
		t.Fatalf("Mini: %v", st)
	}
	if m, st := buildUltrasound(log, false, 96000, 3072); m != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED {
		t.Fatalf("off: %v", st)
	}
	if !profile(platformMidi).UltrasoundTelemetry || profile(platformMini).UltrasoundTelemetry {
		t.Fatal("profiles")
	}
}
