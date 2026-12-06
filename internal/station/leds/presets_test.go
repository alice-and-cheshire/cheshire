package leds

import (
	"testing"
	"time"
)

// Every preset must return 24 colours in every frame, not panic
// at any t and be deterministic (the same t → the same frame).
func TestPresetsFrames(t *testing.T) {
	names := []string{
		"comet", "rainbow", "chase", "police", "fire", "aurora",
		"blink", "pulse", "rain", "sparkle",
		"pride", "trans", "bi", "pan", "enby", "ace", "fluid", "lesbian",
		"off", "idle", "steady", "listen", "thinking", "speaking", "error",
	}
	for _, name := range names {
		s, ok := SceneByName(name)
		if !ok {
			t.Errorf("%s: not in the registry", name)
			continue
		}
		for _, dt := range []time.Duration{0, 150 * time.Millisecond, 3 * time.Second} {
			c1, done := s.Frame(dt)
			c2, _ := s.Frame(dt)
			if len(c1) != RingPixels {
				t.Errorf("%s @%v: %d pixels, expected %d", name, dt, len(c1), RingPixels)
			}
			for i := range c1 {
				if c1[i] != c2[i] {
					t.Errorf("%s @%v: not deterministic (pixel %d)", name, dt, i)
					break
				}
			}
			if done {
				t.Errorf("%s: a preset must not finish (done=true)", name)
			}
		}
	}
}

func TestPresetsListSorted(t *testing.T) {
	names := Presets()
	if len(names) < 25 {
		t.Fatalf("only %d scenes in the registry", len(names))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Fatalf("Presets() is not sorted: %v", names)
		}
	}
}

func TestSceneByNameUnknown(t *testing.T) {
	if s, ok := SceneByName("nope"); ok || s != nil {
		t.Fatal("an unknown name must give false")
	}
}

// Comet: the head is brighter than the tail, the tail trails behind the head (against the motion).
func TestCometShape(t *testing.T) {
	s := NewCometScene(White)
	c, _ := s.Frame(0)
	// the head is pixel 0 at t=0, the tail 23,22,17.. fades (trails back)
	if c[0] != White {
		t.Fatalf("head = %v, expected white", c[0])
	}
	prev := c[0].R()
	for i := 1; i <= 6; i++ {
		px := c[(0-i+RingPixels)%RingPixels]
		if px.R() >= prev {
			t.Fatalf("the tail does not fade: step %d = %d (before it %d)", i, px.R(), prev)
		}
		prev = px.R()
	}
	if c[8] != 0 {
		t.Fatalf("outside the tail it must be dark: %v", c[8])
	}
}

// Chase: one pixel at a time, the colour changes after a turn.
func TestChaseSinglePixel(t *testing.T) {
	s := NewChaseScene()
	zero := time.Duration(0)
	c, _ := s.Frame(zero)
	lit := 0
	for _, px := range c {
		if px != 0 {
			lit++
		}
	}
	if lit != 1 {
		t.Fatalf("%d lit in the frame, expected 1", lit)
	}
	if c[0] != 0xFF0000 {
		t.Fatalf("the first turn must be red: %v", c[0])
	}
	// after a full turn and the pause: green (a turn of 24*450ms + a 1.2s pause)
	afterRev := 24*450*time.Millisecond + 1200*time.Millisecond + 5*time.Millisecond
	c2, _ := s.Frame(afterRev)
	if c2[0] != 0x00FF00 {
		t.Fatalf("the second turn must be green from pixel zero: %v", c2[0])
	}
	// in the pause between turns it is dark
	pause := 24*450*time.Millisecond + 800*time.Millisecond
	c3, _ := s.Frame(pause)
	for _, px := range c3 {
		if px != 0 {
			t.Fatalf("it must be dark in the pause: %v", px)
		}
	}
}

// Police: the halves swap every 320 ms.
func TestPolicePhases(t *testing.T) {
	s := NewPoliceScene()
	c1, _ := s.Frame(0)
	c2, _ := s.Frame(320 * time.Millisecond)
	if c1[0] == c2[0] || c1[RingPixels-1] == c2[RingPixels-1] {
		t.Fatal("police phases must invert every half beat")
	}
	if c1[0] == c1[RingPixels-1] {
		t.Fatal("the red and blue halves in one phase are not equal")
	}
}

// Blink: sharp edges, no intermediate values.
func TestBlinkOnOff(t *testing.T) {
	s := NewBlinkScene(White)
	on, _ := s.Frame(0)
	off, _ := s.Frame(750 * time.Millisecond)
	if on[0] == 0 || off[0] != 0 {
		t.Fatalf("blink: on=%v off=%v", on[0], off[0])
	}
}

// Flags: stripes are spread out and all channels are alive (not black).
func TestFlagStripes(t *testing.T) {
	s := NewPrideScene()
	c, _ := s.Frame(0)
	seen := map[RGB]bool{}
	for _, px := range c {
		seen[px] = true
	}
	if len(seen) < 6 {
		t.Fatalf("pride: %d unique stripes, expected 6", len(seen))
	}
	// the brightness wave must not take a stripe to zero
	anyDark := true
	for _, px := range c {
		if px.R()+px.G()+px.B() > 0 {
			anyDark = false
		}
	}
	if anyDark {
		t.Fatal("all pixels of the flag are turned off by the wave")
	}
}
