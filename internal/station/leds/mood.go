package leds

import (
	"math"
	"time"
)

// moodScene is the colour of an answer: two shades drift around the ring, and all of it breathes. A solid fill would
// read from a distance as one lamp, while here you can see the ring is alive.
type moodScene struct {
	a, b        RGB
	spin, pulse time.Duration
}

// NewMoodScene is the colour of an answer: shades a and b take turns around the ring over spin, breathing over pulse.
func NewMoodScene(a, b RGB, spin, pulse time.Duration) Scene {
	return moodScene{a: a, b: b, spin: spin, pulse: pulse}
}

func (s moodScene) Frame(t time.Duration) ([]RGB, bool) {
	k := 0.35 + 0.65*breath(t, s.pulse)
	out := make([]RGB, RingPixels)
	for i := range out {
		phase := float64(i)/RingPixels - float64(t)/float64(s.spin)
		out[i] = blend(s.a, s.b, 0.5+0.5*math.Cos(2*math.Pi*phase)).Scale(k)
	}
	return out, false
}

// blend returns the colour between a (x=0) and b (x=1).
func blend(a, b RGB, x float64) RGB {
	mix := func(p, q uint8) uint32 { return uint32(float64(p)*(1-x) + float64(q)*x + 0.5) }
	return RGB(mix(a.R(), b.R())<<16 | mix(a.G(), b.G())<<8 | mix(a.B(), b.B()))
}
