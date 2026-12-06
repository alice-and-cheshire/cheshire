package leds

import (
	"math"
	"time"
)

// Scene is a scene from design.md §4.3: a pure function of the time since entering the scene.
// A scene knows nothing about brightness and the framebuffer: the renderer computes t,
// applies the brightness multiplier and writes the frame. So scenes are deterministic
// and tested without hardware.
type Scene interface {
	// Frame returns the frame's colours (24 of them); done=true means the scene
	// has ended (the NewNotifyScene flash): the renderer keeps
	// showing the last frame until the scene changes.
	Frame(t time.Duration) (colors []RGB, done bool)
}

// fill paints all 24 segments one colour with factor k.
func fill(base RGB, k float64) []RGB {
	c := base.Scale(k)
	out := make([]RGB, RingPixels)
	for i := range out {
		out[i] = c
	}
	return out
}

// breath goes 0→1→0 over the period, a cosine with soft edges (the basis of "breathing"
// and pulsing).
func breath(t, period time.Duration) float64 {
	return 0.5 - 0.5*math.Cos(2*math.Pi*float64(t)/float64(period))
}

// ── Idle: a quiet "breathing" of the whole ring, like the stock firmware at rest. ──

// The parameters were picked by eye to match the stock firmware: slow (4 s), shallow
// (5%..35% of the base colour), so it does not dazzle in the dark.
type idleScene struct{ base RGB }

const idlePeriod = 4 * time.Second

// NewIdleScene is idle: a slow breathing in the colour base.
func NewIdleScene(base RGB) Scene { return idleScene{base} }

func (s idleScene) Frame(t time.Duration) ([]RGB, bool) {
	return fill(s.base, 0.05+0.30*breath(t, idlePeriod)), false
}

// ── Listen / Thinking: a hump of light running around the circle. ──

// waveScene is one wave for two scenes: Listen is soft and wide,
// Thinking is the same but faster and narrower. The assistant's voice "travels" around the ring,
// and the difference in speed reads with peripheral vision without looking closely.
type waveScene struct {
	base   RGB
	period time.Duration // a full turn of the hump around the ring
	width  float64       // the fraction of the ring the hump takes
	floor  float64       // constant light outside the hump
}

// NewListenScene is listening: a soft running wave (a slow wide hump).
func NewListenScene(base RGB) Scene {
	return waveScene{base: base, period: 2 * time.Second, width: 0.45, floor: 0.08}
}

// NewThinkingScene is thinking: the wave goes faster around and narrower.
// NewSteadyScene is a steady glow: the station heard the wake word and is listening.
func NewSteadyScene(base RGB) Scene { return steadyScene{base} }

type steadyScene struct{ base RGB }

func (s steadyScene) Frame(t time.Duration) ([]RGB, bool) {
	c := make([]RGB, RingPixels)
	for i := range c {
		c[i] = s.base
	}
	return c, false
}

func NewThinkingScene(base RGB) Scene {
	return waveScene{base: base, period: 700 * time.Millisecond, width: 0.28, floor: 0.06}
}

func (s waveScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	pos := float64(t) / float64(s.period) // how many turns the hump has made
	for i := range out {
		d := ringDist(float64(i)/float64(RingPixels), pos)
		k := s.floor + (1-s.floor)*waveBump(d, s.width)
		out[i] = s.base.Scale(k)
	}
	return out, false
}

// ringDist is the distance around the ring between phases a and b, reduced
// to the range -0.5..0.5 (the shortest way around the circle).
func ringDist(a, b float64) float64 {
	d := math.Mod(a-b, 1)
	if d < 0 {
		d += 1
	}
	if d > 0.5 {
		d -= 1
	}
	return d
}

// waveBump is the hump's profile: 1 in the centre, 0 beyond width,
// a cosine without kinks (the LED ring would draw sharp edges as a staircase).
func waveBump(d, width float64) float64 {
	x := math.Abs(d) / (width / 2)
	if x >= 1 {
		return 0
	}
	return 0.5 + 0.5*math.Cos(math.Pi*x)
}

// ── Speaking: the whole ring pulses in time with speech. ──

// The "fast attack, slow decay" asymmetry is left for later: without
// the audio amplitude on the speaker it is just decoration anyway; an honest binding
// to the envelope is for audiod later.
type speakingScene struct{ base RGB }

const speakPeriod = 1100 * time.Millisecond

// NewSpeakingScene is speaking: the whole ring pulses.
func NewSpeakingScene(base RGB) Scene { return speakingScene{base} }

func (s speakingScene) Frame(t time.Duration) ([]RGB, bool) {
	return fill(s.base, 0.10+0.75*breath(t, speakPeriod)), false
}

// ── Error: a sharp red blink, read instantly. ──

type blinkScene struct{ base RGB }

const (
	blinkOn  = 250 * time.Millisecond
	blinkOff = 250 * time.Millisecond
)

// NewErrorScene is an error: base turns on and off every quarter of a second.
// Pass the red yourself (leds.Red): the scene constructors are uniform.
func NewErrorScene(base RGB) Scene { return blinkScene{base} }

func (s blinkScene) Frame(t time.Duration) ([]RGB, bool) {
	k := 0.0
	if t%(blinkOn+blinkOff) < blinkOn {
		k = 1
	}
	return fill(s.base, k), false
}

// ── Notify: a one-off flash fading over ~1.5 s. ──

type flashScene struct{ base RGB }

const notifyDuration = 1500 * time.Millisecond

// NewNotifyScene is a notification: an instant flash in the colour base,
// a quadratic fade over 1.5 s, then done (the renderer keeps
// the last, black frame until the scene changes).
func NewNotifyScene(base RGB) Scene { return flashScene{base} }

func (s flashScene) Frame(t time.Duration) ([]RGB, bool) {
	x := float64(t) / float64(notifyDuration)
	if x >= 1 {
		return fill(s.base, 0), true
	}
	k := (1 - x) * (1 - x) // square: a noticeable start, a soft tail
	return fill(s.base, k), false
}

// ── Off: darkness. ──

type offScene struct{}

// NewOffScene is darkness: a black frame that never ends.
func NewOffScene() Scene { return offScene{} }

func (offScene) Frame(time.Duration) ([]RGB, bool) { return fill(0, 0), false }
