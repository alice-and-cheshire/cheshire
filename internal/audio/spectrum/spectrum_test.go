package spectrum

import (
	"math"
	"testing"
)

const testRate = 48000

// tone is a 20 ms stereo sine frame; phase continues between frames.
func tone(hz, amp float64, phase *float64) []int16 {
	const frames = testRate / 50
	pcm := make([]int16, frames*2)
	for i := range frames {
		v := int16(amp * 32767 * math.Sin(*phase))
		*phase += 2 * math.Pi * hz / testRate
		pcm[2*i], pcm[2*i+1] = v, v
	}
	return pcm
}

// settle plays several seconds of one tone and returns the last levels.
func settle(a *Analyzer, hz, amp float64, ticks int) []byte {
	var phase float64
	var last []byte
	for range ticks {
		if b := a.Feed(tone(hz, amp, &phase)); b != nil {
			last = b
		}
	}
	return last
}

func loudest(b []byte) int {
	best := 0
	for i, v := range b {
		if v > b[best] {
			best = i
		}
	}
	return best
}

// A low tone lights the low bands, a high one the high bands, and the rest stay dark.
func TestToneLightsItsBand(t *testing.T) {
	prev := -1
	for _, hz := range []float64{70, 200, 1000, 3000, 9000} {
		b := settle(New(testRate), hz, 0.8, 100)
		if b == nil {
			t.Fatalf("%v Hz: no levels", hz)
		}
		top := loudest(b)
		if b[top] < 240 {
			t.Fatalf("%v Hz: peak %d: %v", hz, b[top], b)
		}
		if top <= prev {
			t.Fatalf("%v Hz: band %d not above the previous %d", hz, top, prev)
		}
		prev = top
		for i, v := range b {
			if (i < top-2 || i > top+2) && v > 60 {
				t.Fatalf("%v Hz: band %d lit at %d: %v", hz, i, v, b)
			}
		}
	}
}

// A quiet track and a loud one look the same: the top of the scale follows the music.
func TestLevelFollowsTrackNotVolume(t *testing.T) {
	loud := settle(New(testRate), 1000, 0.9, 100)
	quiet := settle(New(testRate), 1000, 0.05, 100)
	if loudest(loud) != loudest(quiet) || quiet[loudest(quiet)] < 240 {
		t.Fatalf("loud %v, quiet %v", loud, quiet)
	}
}

// Frame rate: 25 a second with a 20 ms output period.
func TestHop(t *testing.T) {
	a := New(testRate)
	var phase float64
	n := 0
	for range 500 { // 10 s
		if a.Feed(tone(1000, 0.5, &phase)) != nil {
			n++
		}
	}
	if n < 240 || n > 250 {
		t.Fatalf("frames in 10 s: %d", n)
	}
}

// Silence: first a smooth fade, then no levels at all, and the ring goes back to rest.
func TestSilenceFadesThenStops(t *testing.T) {
	a := New(testRate)
	settle(a, 1000, 0.8, 100)
	silence := make([]int16, testRate/50*2)
	var levels [][]byte
	for range 100 {
		levels = append(levels, a.Feed(silence))
	}
	// The 43 ms window clears of the tone in two analysis frames, but the ring must fade noticeably slower.
	// An analysis frame falls on every second output period, nil between them is normal.
	fading := 0
	for _, b := range levels {
		if b != nil {
			fading++
		}
	}
	if fading < 5 {
		t.Fatalf("fades in %d frames: too abrupt", fading)
	}
	if levels[len(levels)-1] != nil {
		t.Fatalf("levels still coming after 2 s of silence: %v", levels[len(levels)-1])
	}
}

// Noise at the decoder level does not count as music.
func TestNoiseBelowGate(t *testing.T) {
	a := New(testRate)
	var phase float64
	for range 100 {
		if b := a.Feed(tone(1000, 0.0002, &phase)); b != nil {
			t.Fatalf("lit at −74 dB: %v", b)
		}
	}
}

func TestResetForgetsTrack(t *testing.T) {
	a := New(testRate)
	settle(a, 1000, 0.8, 100)
	a.Reset()
	if a.peak != gateDB || a.filled != 0 {
		t.Fatalf("after reset peak %v, window %d", a.peak, a.filled)
	}
	var phase float64
	if b := a.Feed(tone(1000, 0.8, &phase)); b != nil {
		t.Fatalf("window not full, yet there are levels: %v", b)
	}
}

func BenchmarkAnalyze(b *testing.B) {
	a := New(testRate)
	settle(a, 1000, 0.5, 60)
	b.ReportAllocs()
	for b.Loop() {
		a.analyze()
	}
}
