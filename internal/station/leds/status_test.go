package leds

import (
	"testing"
	"time"
)

func TestMutedSceneIsDimSteadyRed(t *testing.T) {
	s := NewMutedScene()
	a, _ := s.Frame(0)
	b, done := s.Frame(7 * time.Second)
	if done || len(a) != RingPixels {
		t.Fatal("frame shape")
	}
	for i := range a {
		c := a[i]
		if c != b[i] || c.G() != 0 || c.B() != 0 || c.R() == 0 || c.R() > 60 {
			t.Fatalf("segment %d = %#06x: want a steady dim red", i, uint32(c))
		}
	}
	if off, _ := NewOffScene().Frame(0); off[0] == a[0] {
		t.Fatal("mute looks the same as idle")
	}
}

// Ringing moves: frames at different moments differ, and something is always lit brightly.
func TestRingingSceneMovesAndShines(t *testing.T) {
	s := NewRingingScene(Gold)
	a, _ := s.Frame(0)
	b, _ := s.Frame(400 * time.Millisecond)
	same := true
	for i := range a {
		same = same && a[i] == b[i]
	}
	if same {
		t.Fatal("the ring stands still")
	}
	for _, dt := range []time.Duration{0, 333 * time.Millisecond, 1100 * time.Millisecond} {
		colors, _ := s.Frame(dt)
		var bright, dim int
		for _, c := range colors {
			if c.R() > 200 {
				bright++
			}
			if c.R() < 160 {
				dim++
			}
		}
		if bright == 0 || dim == 0 {
			t.Fatalf("t=%v: %d bright, %d dim", dt, bright, dim)
		}
	}
}

// No connection is an amber pulse over the whole ring, neither red nor cyan.
func TestOfflineScenePulsesAmber(t *testing.T) {
	s := NewOfflineScene()
	low, _ := s.Frame(0)
	high, _ := s.Frame(offlinePeriod / 2)
	if high[0].R() < 200 || low[0].R() > 40 || high[0].B() != 0 || high[0].G() < high[0].R()/2 {
		t.Fatalf("pulse %#06x…%#06x", uint32(low[0]), uint32(high[0]))
	}
	for i := range high {
		if high[i] != high[0] {
			t.Fatal("the pulse must cover the whole ring")
		}
	}
	for _, name := range []string{"muted", "ringing", "offline"} {
		if _, ok := SceneByName(name); !ok {
			t.Fatalf("%s not in the registry", name)
		}
	}
}
