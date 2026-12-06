package leds

import (
	"testing"
	"time"
)

func testSpectrum() (*Spectrum, *time.Time) {
	now := time.Unix(1000, 0)
	s := NewSpectrum()
	s.now = func() time.Time { return now }
	return s, &now
}

func TestEqualizerDrawsBandsMirrored(t *testing.T) {
	s, _ := testSpectrum()
	scene := NewEqualizerScene(s, NewOffScene())
	bands := make([]byte, 12)
	bands[0], bands[11] = 255, 255 // bottom and top
	s.Set(bands)
	frame, done := scene.Frame(0)
	if done || len(frame) != RingPixels {
		t.Fatalf("frame: %d pixels, done=%v", len(frame), done)
	}
	for i := range RingPixels / 2 {
		if frame[i] != frame[RingPixels-1-i] {
			t.Fatalf("pixel %d: %06x and the mirrored %06x", i, frame[i], frame[RingPixels-1-i])
		}
	}
	if frame[0].R() != 255 || frame[0].B() != 0 {
		t.Fatalf("low bands must be red: %06x", frame[0])
	}
	if frame[11].B() != 255 || frame[11].G() != 0 {
		t.Fatalf("high bands must be violet: %06x", frame[11])
	}
	if frame[5] != 0 {
		t.Fatalf("a silent band is lit: %06x", frame[5])
	}
}

// The level drives brightness: half the scale is visibly darker than full.
func TestEqualizerBrightnessFollowsLevel(t *testing.T) {
	s, _ := testSpectrum()
	scene := NewEqualizerScene(s, NewOffScene())
	bands := make([]byte, 12)
	bands[0] = 128
	s.Set(bands)
	frame, _ := scene.Frame(0)
	if r := frame[0].R(); r < 50 || r > 100 {
		t.Fatalf("half the scale: red %d", r)
	}
}

// The music stopped: ordinary idle comes back, not a frozen frame.
func TestEqualizerFallsBackWhenStale(t *testing.T) {
	s, now := testSpectrum()
	scene := NewEqualizerScene(s, NewSteadyScene(Cyan))
	idle, _ := scene.Frame(0)
	if idle[0] != Cyan {
		t.Fatalf("idle without levels: %06x", idle[0])
	}
	bands := make([]byte, 12)
	bands[0] = 255
	s.Set(bands)
	if frame, _ := scene.Frame(0); frame[0] == Cyan {
		t.Fatal("levels are there, but idle is shown")
	}
	*now = now.Add(spectrumStale - time.Millisecond)
	if frame, _ := scene.Frame(0); frame[0] == Cyan {
		t.Fatal("idle too early")
	}
	*now = now.Add(2 * time.Millisecond)
	if frame, _ := scene.Frame(0); frame[0] != Cyan {
		t.Fatalf("after the deadline the ring froze: %06x", frame[0])
	}
}

// A frame from someone else's request must not change the bands retroactively.
func TestSpectrumCopiesBands(t *testing.T) {
	s, _ := testSpectrum()
	bands := []byte{1, 2, 3}
	s.Set(bands)
	bands[0] = 99
	if got := s.fresh(); got[0] != 1 {
		t.Fatalf("slice not copied: %v", got)
	}
}

func TestEqualizerSurvivesOddBandCount(t *testing.T) {
	s, _ := testSpectrum()
	scene := NewEqualizerScene(s, NewOffScene())
	for _, n := range []int{1, 5, 40} {
		s.Set(make([]byte, n))
		if frame, _ := scene.Frame(0); len(frame) != RingPixels {
			t.Fatalf("%d bands: %d pixels", n, len(frame))
		}
	}
}

// Answer colours: different to the eye, alive over time, none of them black or going out completely.
func TestMoodScenes(t *testing.T) {
	names := []string{"joy", "joke", "tender", "sad", "alarm", "success", "wonder", "cold"}
	seen := map[RGB]string{}
	for _, name := range names {
		s, ok := SceneByName(name)
		if !ok {
			t.Fatalf("%s: not in the registry", name)
		}
		first, done := s.Frame(0)
		if done || len(first) != RingPixels {
			t.Fatalf("%s: frame %d, done=%v", name, len(first), done)
		}
		later, _ := s.Frame(700 * time.Millisecond)
		same := true
		for i := range first {
			same = same && first[i] == later[i]
			if first[i] == 0 && name != "joke" {
				t.Fatalf("%s: pixel %d is black", name, i)
			}
		}
		if same {
			t.Fatalf("%s: the frame does not change", name)
		}
		if other, dup := seen[later[0]]; dup {
			t.Fatalf("%s and %s look the same", name, other)
		}
		seen[later[0]] = name
	}
}

func TestMoodSceneMixesBothColors(t *testing.T) {
	frame, _ := NewMoodScene(0xFF0000, 0x0000FF, time.Second, time.Second).Frame(500 * time.Millisecond)
	red, blue := false, false
	for _, c := range frame {
		red = red || (c.R() > 200 && c.B() < 40)
		blue = blue || (c.B() > 200 && c.R() < 40)
	}
	if !red || !blue {
		t.Fatalf("both colours must be on the ring: %06x", frame)
	}
}
