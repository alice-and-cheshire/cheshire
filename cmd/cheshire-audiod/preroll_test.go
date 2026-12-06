package main

import (
	"slices"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
)

// ramp returns n speech samples with the values from, from+1, …, in the engine's float32 scale (±1).
func ramp(from, n int) []float32 {
	s := make([]float32, n)
	for i := range s {
		s[i] = float32(from+i) / 32767
	}
	return s
}

func ints(from, n int) []int16 {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(from + i)
	}
	return s
}

// The preroll PCM between turns is the last PrerollMs (16 samples per ms) in order; a turn
// takes them, and the ring starts anew.
func TestPrerollPCMKeepsLastWindow(t *testing.T) {
	e := &engine{cfg: turn.Config{PrerollMs: 1}}
	if got := e.takePrerollPCM(); got != nil {
		t.Fatalf("empty ring: %v", got)
	}
	e.pushPrerollPCM(ramp(100, 10))
	if got := e.takePrerollPCM(); !slices.Equal(got, ints(100, 10)) {
		t.Fatalf("incomplete window: %v", got)
	}
	if got := e.takePrerollPCM(); got != nil {
		t.Fatalf("after take: %v", got)
	}
	for i := 0; i < 40; i += 7 {
		e.pushPrerollPCM(ramp(i, min(7, 40-i)))
	}
	got := e.takePrerollPCM()
	if !slices.Equal(got, ints(24, 16)) {
		t.Fatalf("window of 16 out of 40: %v", got)
	}
	// What was handed to a turn does not change with the following samples.
	e.pushPrerollPCM(ramp(1000, 40))
	if !slices.Equal(got, ints(24, 16)) {
		t.Fatalf("what was handed to the turn got corrupted: %v", got)
	}
	// A window larger than the whole frame.
	_ = e.takePrerollPCM()
	e.pushPrerollPCM(ramp(0, 100))
	if got := e.takePrerollPCM(); !slices.Equal(got, ints(84, 16)) {
		t.Fatalf("frame larger than the window: %v", got)
	}
}

// A new PrerollMs (Control from the hub) applies from the next frame; loud samples
// saturate instead of wrapping around.
func TestPrerollPCMResizeAndClamp(t *testing.T) {
	e := &engine{cfg: turn.Config{PrerollMs: 2}}
	e.pushPrerollPCM(ramp(0, 40))
	e.cfg.PrerollMs = 1
	e.pushPrerollPCM(ramp(40, 1))
	if got := e.takePrerollPCM(); !slices.Equal(got, ints(25, 16)) {
		t.Fatalf("after shrinking the window: %v", got)
	}
	e.pushPrerollPCM(ramp(0, 10))
	e.cfg.PrerollMs = 2
	e.pushPrerollPCM(ramp(10, 30))
	if got := e.takePrerollPCM(); !slices.Equal(got, ints(8, 32)) {
		t.Fatalf("after growing the window: %v", got)
	}
	e.pushPrerollPCM([]float32{2, -2})
	if got := e.takePrerollPCM(); !slices.Equal(got, []int16{32767, -32768}) {
		t.Fatalf("saturation: %v", got)
	}
}

// A tick between turns writes to the ring without allocations and without shifting the window.
func TestPrerollPCMPushAllocs(t *testing.T) {
	e := &engine{cfg: turn.Config{PrerollMs: turn.DefaultPrerollMs}}
	tick := ramp(0, 160)
	e.pushPrerollPCM(tick)
	if a := testing.AllocsPerRun(200, func() { e.pushPrerollPCM(tick) }); a != 0 {
		t.Fatalf("%.1f allocations per tick", a)
	}
}
