// Package vad is the noise floor for detecting speech by loudness. Shared by the station and the hub: both
// decide whether a phrase has ended, and both make the same mistakes in estimating the floor.
package vad

import (
	"math"
	"time"
)

const (
	// floorFall is the time constant of the fall: a pause between words immediately shows what
	// is really making noise in the room.
	floorFall = 100 * time.Millisecond
	// floorDoubling: the floor grows no faster than this: it barely moves during a phrase, while a new
	// constant noise (vacuum cleaner, TV) is caught up within ten seconds or so.
	floorDoubling = 4 * time.Second
	// floorLowest: it does not fall below this; multiplication cannot grow from zero.
	floorLowest = 1.0
)

// NextFloor is the noise floor after a stretch of sound of length dt with this RMS. The floor is the lower envelope:
// it falls quickly towards quiet and creeps slowly towards loud. A moving average followed the speech
// itself: «Алиса» raised the floor from 5-9 to 100-300 in the same quiet room (live logs
// 2026-11-06, threshold after the word 160-480), and a phrase quieter than that word counted as silence.
func NextFloor(prev, rms float64, dt time.Duration) float64 {
	if rms < prev {
		k := 1 - math.Exp(-dt.Seconds()/floorFall.Seconds())
		return math.Max(prev+(rms-prev)*k, floorLowest)
	}
	grown := prev * math.Pow(2, dt.Seconds()/floorDoubling.Seconds())
	return math.Max(math.Min(rms, grown), floorLowest)
}
