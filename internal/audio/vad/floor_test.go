package vad

import (
	"testing"
	"time"
)

const period = 32 * time.Millisecond

// run plays this much time of sound with this RMS.
func run(floor, rms float64, d time.Duration) float64 {
	for t := time.Duration(0); t < d; t += period {
		floor = NextFloor(floor, rms, period)
	}
	return floor
}

// Live case: a quiet bedroom (RMS 5-9), «Алиса» at 400. The threshold after the word must not
// end up above the following words.
func TestWakeWordDoesNotRaiseFloor(t *testing.T) {
	floor := run(200, 6, 2*time.Second)
	if floor > 7 {
		t.Fatalf("the floor did not reach the room's silence: %.1f", floor)
	}
	floor = run(floor, 400, 700*time.Millisecond)
	if floor > 8 {
		t.Fatalf("the word raised the floor: %.1f", floor)
	}
}

// A continuous phrase without pauses moves the floor little, and the first pause brings it back.
func TestPhraseBarelyMovesFloor(t *testing.T) {
	floor := run(6, 150, 3*time.Second)
	if floor > 11 {
		t.Fatalf("a 3 s phrase raised the floor: %.1f", floor)
	}
	floor = run(floor, 6, 300*time.Millisecond)
	if floor > 7 {
		t.Fatalf("the pause did not bring the floor back: %.1f", floor)
	}
}

// The floor catches up with a new constant noise: otherwise the noise would count as speech forever.
func TestFloorCatchesUpWithSteadyNoise(t *testing.T) {
	floor := run(6, 100, 20*time.Second)
	if floor != 100 {
		t.Fatalf("the floor did not catch up with the noise in 20 s: %.1f", floor)
	}
}

// A zero period (digital silence) does not drive the floor to zero, where multiplication cannot get out.
func TestFloorRecoversFromSilence(t *testing.T) {
	floor := run(6, 0, time.Second)
	if floor < 1 {
		t.Fatalf("the floor fell below the minimum: %.3f", floor)
	}
	if run(floor, 50, 30*time.Second) != 50 {
		t.Fatal("after digital silence the floor does not grow")
	}
}
