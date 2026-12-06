package leds

import (
	"math"
	"time"
)

// Presets are scenes "for every occasion", not tied to the states of the voice
// cycle: they are turned on by name (SceneByName) from the speaker's environment or
// by a hub directive, and work the same on the Midi (24 fb segments) and on the
// Mini (12 RGB BCT3236 through the 24→12 downsampling in the Mini's Shower).
//
// Random scenes (Fire, Rain, Sparkle) are pure functions of time:
// pseudo-randomness comes from the hash noise noise(i, step), so a frame
// is deterministic and reproducible in tests for any number of calls.

// hsv maps hue 0..1, sat/val 0..1 → a colour; for rainbows and auroras.
func hsv(h, s, v float64) RGB {
	// fast and without libraries: a sector of the HSV wheel
	hi := int(math.Mod(h*6, 6))
	f := h*6 - math.Trunc(h*6)
	p := v * (1 - s)
	q := v * (1 - s*f)
	t := v * (1 - s*(1-f))
	var r, g, b float64
	switch hi {
	case 0:
		r, g, b = v, t, p
	case 1:
		r, g, b = q, v, p
	case 2:
		r, g, b = p, v, t
	case 3:
		r, g, b = p, q, v
	case 4:
		r, g, b = t, p, v
	default:
		r, g, b = v, p, q
	}
	return RGB(uint32(r*255+.5)<<16 | uint32(g*255+.5)<<8 | uint32(b*255+.5))
}

// ── 1. Comet: a running comet with a tail, the flagship "thinking" preset. ──

type cometScene struct {
	base   RGB
	period time.Duration // one turn of the head around the ring
	tail   int           // tail length in pixels
}

// NewCometScene is a comet: a bright head and a fading tail (checked
// by eye on the Mini on 2026-10-26: "beautiful!"). Clockwise, like the stock waves.
func NewCometScene(base RGB) Scene {
	return cometScene{base: base, period: 1400 * time.Millisecond, tail: 6}
}

func (s cometScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	head := int(float64(t)/float64(s.period)*RingPixels) % RingPixels
	// the tail fades geometrically: the head is 1.0, each step ×0.62
	for i := 0; i <= s.tail; i++ {
		k := math.Pow(0.62, float64(i))
		if i == 0 {
			k = 1
		}
		out[(head-i+RingPixels)%RingPixels] = s.base.Scale(k)
	}
	return out, false
}

// ── 2. RainbowSpin: a rainbow spins around the ring. ──

type rainbowScene struct{ period time.Duration }

// NewRainbowSpinScene: the full spectrum goes around the circle in period.
func NewRainbowSpinScene() Scene { return rainbowScene{period: 3 * time.Second} }

func (s rainbowScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	for i := range out {
		h := math.Mod(float64(t)/float64(s.period)+float64(i)/RingPixels, 1)
		out[i] = hsv(h, 0.9, 0.95)
	}
	return out, false
}

// ── 3. Chase: an RGB chase, one pixel runs around the circle, the colour changes
// after each turn (red → green → blue). Taken from a live
// test on the Mini: a light running clockwise, sharp steps, no breathing. ──

type chaseScene struct {
	step   time.Duration // step per pixel
	pause  time.Duration // pause between colour changes
	colors []RGB
}

// NewChaseScene is an RGB chase: three full turns, a colour each.
func NewChaseScene() Scene {
	return chaseScene{
		step:   450 * time.Millisecond,
		pause:  1200 * time.Millisecond,
		colors: []RGB{0xFF0000, 0x00FF00, 0x0000FF},
	}
}

func (s chaseScene) Frame(t time.Duration) ([]RGB, bool) {
	revLen := RingPixels*s.step + s.pause
	inRev := t % revLen
	rev := (t / revLen) % time.Duration(len(s.colors))
	out := make([]RGB, RingPixels)
	if inRev < RingPixels*s.step {
		k := int(inRev/s.step) % RingPixels
		out[k] = s.colors[int(rev%time.Duration(len(s.colors)))]
	}
	return out, false
}

// ── 4. Police: half the ring red, half blue, swapping on each beat. ──

type policeScene struct{ period time.Duration }

// NewPoliceScene: red and blue halves alternating, sharp beats.
func NewPoliceScene() Scene { return policeScene{period: 320 * time.Millisecond} }

func (s policeScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	phase := int(t/s.period)%2 == 0
	for i := range out {
		left := i < RingPixels/2
		if phase == left {
			out[i] = 0xFF0000 // red
		} else {
			out[i] = 0x0028FF // blue, a little deeper than pure
		}
	}
	return out, false
}

// ── 5. Fire: a live campfire, a warm core + random flames. ──

// noise is deterministic hash noise 0..1 from two integers: scenes with
// randomness are pure functions of t (the frame repeats for the same t),
// otherwise rendering twice per tick and tests would see different frames.
func noise(a, b int) float64 {
	x := math.Sin(float64(a)*127.1+float64(b)*311.7) * 43758.5453
	return math.Abs(x - math.Trunc(x))
}

// NewFireScene is a flickering orange campfire over the whole ring.
func NewFireScene() Scene { return fireScene{} }

type fireScene struct{}

func (s fireScene) Frame(t time.Duration) ([]RGB, bool) {
	const tick = 33 * time.Millisecond
	step := int(t / tick)
	out := make([]RGB, RingPixels)
	for i := range out {
		// two octaves of noise: a fast flicker over a slow pulsation
		v := 0.6*noise(i, step) + 0.4*noise(i*7, step/2)
		out[i] = RGB(uint32(255*v+.5)<<16 | uint32(120*v*v+.5)<<8)
	}
	return out, false
}

// ── 6. Aurora: slow hue waves, the northern lights. ──

type auroraScene struct{ period time.Duration }

// NewAuroraScene: three soft colour humps crawl around the ring,
// less saturated than the rainbow: calm ambient.
func NewAuroraScene() Scene { return auroraScene{period: 14 * time.Second} }

func (s auroraScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	pos := float64(t) / float64(s.period)
	for i := range out {
		ph := float64(i) / RingPixels
		h := math.Mod(pos+ph*3, 1) // three hue waves around the circle
		k := 0.15 + 0.75*(0.5+0.5*math.Sin(2*math.Pi*(pos*2+ph)))
		out[i] = hsv(h, 0.65, k)
	}
	return out, false
}

// ── 7. Blink: a sharp on/off in one colour (not the error blink, just
// a beat). The error blinkScene has its own timings, hence a separate preset. ──

type toggleScene struct {
	base RGB
	on   time.Duration
	off  time.Duration
}

// NewBlinkScene is a sharp beat: the colour on/off.
func NewBlinkScene(base RGB) Scene {
	return toggleScene{base: base, on: 700 * time.Millisecond, off: 500 * time.Millisecond}
}

func (s toggleScene) Frame(t time.Duration) ([]RGB, bool) {
	if (t/(s.on+s.off))%2 == 0 && t%(s.on+s.off) < s.on {
		return fill(s.base, 1), false
	}
	return fill(s.base, 0), false
}

// ── 8. Pulse: an impulse spreads from a point and fades. ──

type pulseScene struct {
	base   RGB
	period time.Duration
}

// NewPulseScene is an expanding ring of light: the start and the end
// of each impulse are visible, the wait between them is dark.
func NewPulseScene(base RGB) Scene {
	return pulseScene{base: base, period: 2200 * time.Millisecond}
}

func (s pulseScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	// phase 0..1: at 0.5 the light has reached the edge and gone out
	ph := float64(t%s.period) / float64(s.period)
	radius := ph / 0.5 // 0..1 over the active half
	for i := range out {
		d := math.Abs(ringDist(float64(i)/RingPixels, 0)) // from the "zero" pixel
		if ph < 0.5 && d < radius {
			// the impulse front is brighter, the trail a little weaker
			edge := 1 - (radius-d)/0.25
			k := 0.35 + 0.65*math.Max(0, edge)
			out[i] = s.base.Scale(k)
		}
	}
	return out, false
}

// ── 9. Rain: random drops, a pixel flares and fades. A pure
// function of t: a drop born at step birth lives while step-birth < its lifetime. ──

const rainTick = 90 * time.Millisecond

// NewRainScene: rare drops on a dark ring: a flare and a fade.
func NewRainScene() Scene { return rainScene{} }

type rainScene struct{}

func (s rainScene) Frame(t time.Duration) ([]RGB, bool) {
	step := int(t / rainTick)
	out := make([]RGB, RingPixels)
	// drops live ≤ 14 steps: a window back over the steps
	for ds := 0; ds <= step && ds < 14; ds++ {
		birth := step - ds
		if noise(birth, 1) > 1.0/3 { // ~1/3 of steps spawn a drop
			continue
		}
		px := int(noise(birth, 2) * RingPixels)
		life := 1 - float64(ds)*(0.07+0.06*noise(birth, 3)) // fade speed
		if life > 0 {
			out[px] = RGB(0x9FD8FF).Scale(life * life) // a cold drop
		}
	}
	return out, false
}

// ── 10. Sparkle: white sparks on a deep background. A pure function of t. ──

const sparkleTick = 70 * time.Millisecond

// NewSparkleScene: random white twinkling dots.
func NewSparkleScene() Scene { return sparkleScene{} }

type sparkleScene struct{}

func (s sparkleScene) Frame(t time.Duration) ([]RGB, bool) {
	step := int(t / sparkleTick)
	out := fill(0x101828, 1) // deep blue-violet background
	for ds := 0; ds <= step && ds < 12; ds++ {
		birth := step - ds
		if noise(birth, 5) > 0.5 { // ~1/2 of steps spawn a spark
			continue
		}
		px := int(noise(birth, 6) * RingPixels)
		life := 1 - float64(ds)*0.09
		if life <= 0 {
			continue
		}
		// a sharp flare and a quick decay, over the background
		k := life * life
		r := uint32(16 + 239*k)
		g := uint32(24 + 231*k)
		b := uint32(40 + 215*k)
		out[px] = RGB(r<<16 | g<<8 | b)
	}
	return out, false
}
