package leds

import (
	"testing"
	"time"
)

// Scenes are pure functions of time: all checks are deterministic in t
// and do not depend on hardware or timings.

func TestScenesShapeAndNotDone(t *testing.T) {
	base := RGB(0xAABBCC)
	scenes := []Scene{
		NewIdleScene(base), NewListenScene(base), NewThinkingScene(base),
		NewSpeakingScene(base), NewErrorScene(base), NewNotifyScene(base),
		NewOffScene(),
	}
	for _, s := range scenes {
		for _, dt := range []time.Duration{0, 137 * time.Millisecond, time.Second, 1499 * time.Millisecond} {
			colors, done := s.Frame(dt)
			if len(colors) != RingPixels {
				t.Fatalf("%T.Frame(%v): %d colours, want %d", s, dt, len(colors), RingPixels)
			}
			if done {
				t.Fatalf("%T.Frame(%v): done before the end (only Notify ends, at 1.5 s)", s, dt)
			}
		}
	}
	// Notify is the only finite scene
	colors, done := NewNotifyScene(base).Frame(notifyDuration)
	if !done || len(colors) != RingPixels {
		t.Fatalf("Notify.Frame(%v): done=%v, %d colours", notifyDuration, done, len(colors))
	}
}

func TestSceneDeterminism(t *testing.T) {
	scenes := []Scene{
		NewIdleScene(Cyan), NewListenScene(Cyan), NewThinkingScene(Cyan),
		NewSpeakingScene(Cyan), NewErrorScene(Red), NewNotifyScene(Cyan),
		NewOffScene(),
	}
	for _, s := range scenes {
		a, _ := s.Frame(1234 * time.Millisecond)
		b, _ := s.Frame(1234 * time.Millisecond)
		for i := range a {
			if a[i] != b[i] {
				t.Fatalf("%T: frame is not deterministic, segment %d: %#06x ≠ %#06x", s, i, uint32(a[i]), uint32(b[i]))
			}
		}
	}
}

func TestOffScene(t *testing.T) {
	colors, done := NewOffScene().Frame(time.Hour)
	if done {
		t.Fatal("Off never ends")
	}
	for i, c := range colors {
		if c != 0 {
			t.Fatalf("Off: segment %d = %#06x, want black", i, uint32(c))
		}
	}
}

// luma is a rough segment brightness, to compare "fades/brightens".
func luma(colors []RGB) int {
	c := colors[0]
	return int(c.R()) + int(c.G()) + int(c.B())
}

func TestNotifyFlash(t *testing.T) {
	s := NewNotifyScene(RGB(0xFF8000))
	c0, done := s.Frame(0)
	if done || c0[0] != RGB(0xFF8000) {
		t.Fatalf("the flash starts at full colour: %#06x done=%v", uint32(c0[0]), done)
	}
	prev := luma(c0)
	for dt := 100 * time.Millisecond; dt < notifyDuration; dt += 100 * time.Millisecond {
		c, _ := s.Frame(dt)
		if l := luma(c); l > prev {
			t.Fatalf("the flash must only fade: at %v brightness grew %d → %d", dt, prev, l)
		} else {
			prev = l
		}
	}
	cEnd, done := s.Frame(notifyDuration)
	if !done || cEnd[0] != 0 {
		t.Fatalf("after 1.5 s want a black frame and done: %#06x done=%v", uint32(cEnd[0]), done)
	}
}

func TestErrorBlink(t *testing.T) {
	s := NewErrorScene(Red)
	on, _ := s.Frame(0)
	off, _ := s.Frame(300 * time.Millisecond) // the "off" phase
	on2, _ := s.Frame(500 * time.Millisecond) // a new period
	if on[0] != Red {
		t.Fatalf("in the \"on\" phase want %#06x, got %#06x", uint32(Red), uint32(on[0]))
	}
	if off[0] != 0 {
		t.Fatalf("in the \"off\" phase want black, got %#06x", uint32(off[0]))
	}
	if on2[0] != Red {
		t.Fatal("the blink must be periodic")
	}
}

func TestIdleBreathing(t *testing.T) {
	s := NewIdleScene(RGB(0x00FF00))
	lo, _ := s.Frame(0) // the cosine minimum
	hi, _ := s.Frame(idlePeriod / 2)
	gLo, gHi := lo[0].G(), hi[0].G()
	if gLo == 0 || gHi <= gLo {
		t.Fatalf("breathing: the minimum %d must be below the maximum %d", gLo, gHi)
	}
	if gHi < 3*gLo {
		t.Errorf("breathing too shallow: %d → %d", gLo, gHi)
	}
	back, _ := s.Frame(idlePeriod)
	if got := back[0].G(); got != gLo {
		t.Errorf("after a period breathing did not return to the minimum: %d ≠ %d", got, gLo)
	}
}

func TestWaveMotion(t *testing.T) {
	listen := NewListenScene(Cyan).(waveScene)
	c0, _ := listen.Frame(0)
	if c0[0].G() <= c0[12].G() {
		t.Fatalf("the wave must start at segment 0: G(0)=%d G(12)=%d", c0[0].G(), c0[12].G())
	}
	cHalf, _ := listen.Frame(listen.period / 2)
	if cHalf[12].G() <= cHalf[0].G() {
		t.Fatalf("in half a turn the hump must reach segment 12: G(12)=%d G(0)=%d", cHalf[12].G(), cHalf[0].G())
	}
	// Thinking is the same wave, but faster around the circle (design §4.3)
	thinking := NewThinkingScene(Cyan).(waveScene)
	if thinking.period >= listen.period {
		t.Errorf("the Thinking wave (%v) must be faster than Listen (%v)", thinking.period, listen.period)
	}
}

func TestSpeakingPulse(t *testing.T) {
	s := NewSpeakingScene(RGB(0xFF0000))
	lo, _ := s.Frame(0)
	hi, _ := s.Frame(speakPeriod / 2)
	rLo, rHi := lo[0].R(), hi[0].R()
	if rLo >= rHi {
		t.Fatalf("pulsing: the minimum %d must be below the maximum %d", rLo, rHi)
	}
	for i, c := range hi { // all segments pulse together
		if c.R() != rHi {
			t.Fatalf("segment %d pulses out of step: %d ≠ %d", i, c.R(), rHi)
		}
	}
	back, _ := s.Frame(speakPeriod)
	if got := back[0].R(); got != rLo {
		t.Errorf("after a period the pulse did not return to the minimum: %d ≠ %d", got, rLo)
	}
}
