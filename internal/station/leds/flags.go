package leds

import (
	"math"
	"time"
)

// Pride presets: flags are stripes around the ring + a soft travelling wave
// of brightness, so the canvas "breathes" without losing the colours' readability. Stripes
// go from the "top" pixel 0 clockwise, the same on Midi and Mini.
// The colours are the canonical flag stripes (top→bottom → around the ring).

// flagScene is an arbitrary flag: stripes are spread over 24 pixels
// in equal arcs, with a slow brightness wave of 0.78..1.0 on top.
type flagScene struct {
	stripes []RGB
	period  time.Duration // the brightness wave goes around the ring
}

// NewFlagScene returns a flag scene from stripes (1..24 colours).
func NewFlagScene(stripes ...RGB) Scene {
	if len(stripes) == 0 {
		return NewOffScene()
	}
	return flagScene{stripes: stripes, period: 8 * time.Second}
}

func (s flagScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	for i := range out {
		out[i] = s.stripes[i*len(s.stripes)/RingPixels]
	}
	pos := float64(t) / float64(s.period)
	for i := range out {
		k := 0.78 + 0.22*(0.5+0.5*math.Sin(2*math.Pi*(pos+float64(i)/RingPixels)))
		out[i] = out[i].Scale(k)
	}
	return out, false
}

// Canonical flag stripes (hex values commonly used by the communities).
var (
	prideStripes = []RGB{0xE40303, 0xFF8C00, 0xFFED00, 0x008026, 0x24408E, 0x732982}
	transStripes = []RGB{0x5BCEFA, 0xF5A9B8, 0xFFFFFF, 0xF5A9B8, 0x5BCEFA}
	biStripes    = []RGB{0xD60270, 0x9B4F96, 0x0033A0}
	panStripes   = []RGB{0xFF218C, 0xFFD800, 0x21B1FF}
	enbyStripes  = []RGB{0xFFF430, 0xFFFFFF, 0x9C59D1, 0x2C2C2C}
	aceStripes   = []RGB{0x000000, 0xA3A3A3, 0xFFFFFF, 0x800080}
	fluidStripes = []RGB{0xFF76A3, 0xFFFFFF, 0xBF1932, 0x000000, 0x3E97D1}
	lesbStripes  = []RGB{0xD62900, 0xFF9B55, 0xFFFFFF, 0xD461A6, 0xA50062, 0x873EFF}
)

// NewPrideScene is the six-colour rainbow canvas.
func NewPrideScene() Scene { return NewFlagScene(prideStripes...) }

// NewTransScene is the trans flag: blue-pink-white-pink-blue.
func NewTransScene() Scene { return NewFlagScene(transStripes...) }

// NewBiScene is the bisexual flag.
func NewBiScene() Scene { return NewFlagScene(biStripes...) }

// NewPanScene is the pansexual flag.
func NewPanScene() Scene { return NewFlagScene(panStripes...) }

// NewEnbyScene is the non-binary flag.
func NewEnbyScene() Scene { return NewFlagScene(enbyStripes...) }

// NewAceScene is the asexual flag.
func NewAceScene() Scene { return NewFlagScene(aceStripes...) }

// NewFluidScene is the genderfluid flag.
func NewFluidScene() Scene { return NewFlagScene(fluidStripes...) }

// NewLesbianScene is the lesbian flag (the community's orange-pink palette).
func NewLesbianScene() Scene { return NewFlagScene(lesbStripes...) }
