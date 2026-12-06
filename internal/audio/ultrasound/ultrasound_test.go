package ultrasound

import (
	"errors"
	"math"
	"math/rand"
	"testing"
)

// chunk: 4 microphones of 3072 frames @96 kHz: speech 1 kHz… 4 kHz, noise and tones.
func chunk(tones map[float64]float64, noise float64) []float32 {
	const n, mics, rate = 3072, 4, 96000.0
	r := rand.New(rand.NewSource(7))
	out := make([]float32, n*mics)
	for i := range n {
		for ch := range mics {
			v := 0.1*math.Sin(2*math.Pi*3000*float64(i)/rate) + noise*r.NormFloat64()
			for f, a := range tones {
				v += a * math.Sin(2*math.Pi*f*float64(i)/rate+float64(ch))
			}
			out[i*mics+ch] = float32(v)
		}
	}
	return out
}

func TestToneAboveSpeechBand(t *testing.T) {
	m, err := New(96000, 3072)
	if err != nil {
		t.Fatal(err)
	}
	if m.Size() != 2048 || m.BinHz() != 46.875 {
		t.Fatalf("window %d, bin %v", m.Size(), m.BinHz())
	}
	r, err := m.Analyze(chunk(map[float64]float64{20500: 0.01}, 1e-4), 4)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Tone || math.Abs(float64(r.PeakHz)-20500) > 50 {
		t.Fatalf("20.5 kHz tone: %+v", r)
	}
	// the tone's band is clearly above the others, and all are below speech
	if !(r.BandDB[0] > r.BandDB[1]+20 && r.BandDB[0] < 0) {
		t.Fatalf("bands %v", r.BandDB)
	}
}

func TestNoToneInWhiteNoise(t *testing.T) {
	m, _ := New(96000, 3072)
	r, err := m.Analyze(chunk(nil, 0.01), 4)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tone {
		t.Fatalf("tone in white noise: %+v", r)
	}
	// white noise: the 30-45 kHz band is wider than 18-23 kHz and has more energy
	if r.BandDB[2] <= r.BandDB[0] {
		t.Fatalf("noise bands %v", r.BandDB)
	}
}

func TestRejectsLowRateAndShortChunk(t *testing.T) {
	if _, err := New(48000, 256); !errors.Is(err, ErrRate) {
		t.Fatalf("48 kHz: %v", err)
	}
	m, _ := New(96000, 3072)
	if _, err := m.Analyze(make([]float32, 100), 4); err == nil {
		t.Fatal("short chunk")
	}
}

func BenchmarkAnalyze4Mics(b *testing.B) {
	m, _ := New(96000, 3072)
	c := chunk(map[float64]float64{21000: 0.01}, 1e-3)
	for b.Loop() {
		_, _ = m.Analyze(c, 4)
	}
}
