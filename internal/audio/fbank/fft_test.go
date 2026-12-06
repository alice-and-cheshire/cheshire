package fbank

import (
	"math"
	"testing"
	"time"
)

func TestHammingAndFFTAgainstNaiveDFT(t *testing.T) {
	cfg := rnntConfig()
	cfg.FrameLength = time.Millisecond
	cfg.FrameShift = time.Millisecond
	cfg.NumBins = 4
	cfg.Preemphasis = 0
	cfg.Dither = 0
	cfg.RemoveDC = false

	tests := []struct {
		name string
		pcm  []int16
	}{
		{name: "impulse", pcm: func() []int16 {
			pcm := make([]int16, 16)
			pcm[3] = 1000
			return pcm
		}()},
		{name: "sine", pcm: func() []int16 {
			pcm := make([]int16, 16)
			for i := range pcm {
				pcm[i] = int16(math.Round(10000 * math.Sin(2*math.Pi*2*float64(i)/16)))
			}
			return pcm
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := mustNew(t, cfg)
			c.prepareFrame(tt.pcm)
			if tt.name == "impulse" {
				for i, value := range c.re[:c.frameSize] {
					want := 0.0
					if i == 3 {
						want = 1000 * (0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(c.frameSize-1)))
					}
					if math.Abs(value-want) > 1e-12 {
						t.Fatalf("windowed impulse at %d = %v, want %v", i, value, want)
					}
				}
			}

			wantRe, wantIm := naiveDFT(c.re)
			c.fft.transform(c.re, c.im)
			for k := 0; k < c.fftSize; k++ {
				if math.Abs(c.re[k]-wantRe[k]) > 1e-8 || math.Abs(c.im[k]-wantIm[k]) > 1e-8 {
					t.Fatalf("bin %d = (%g, %g), naive DFT = (%g, %g)", k, c.re[k], c.im[k], wantRe[k], wantIm[k])
				}
			}
		})
	}
}

func TestFFTPadsToPowerOfTwo(t *testing.T) {
	cfg := rnntConfig()
	cfg.Preemphasis = 0
	cfg.Dither = 0
	cfg.RemoveDC = false
	c := mustNew(t, cfg)
	pcm := testSignal(c.frameSize)
	c.prepareFrame(pcm)
	for i := c.frameSize; i < c.fftSize; i++ {
		if c.re[i] != 0 || c.im[i] != 0 {
			t.Fatalf("padding at %d is nonzero", i)
		}
	}
	wantRe, wantIm := naiveDFT(c.re)
	c.fft.transform(c.re, c.im)
	for k := range wantRe {
		if math.Abs(c.re[k]-wantRe[k]) > 1e-7 || math.Abs(c.im[k]-wantIm[k]) > 1e-7 {
			t.Fatalf("padded FFT bin %d differs from naive DFT", k)
		}
	}
}

func naiveDFT(input []float64) ([]float64, []float64) {
	n := len(input)
	re := make([]float64, n)
	im := make([]float64, n)
	for k := 0; k < n; k++ {
		for j, sample := range input {
			angle := -2 * math.Pi * float64(j*k) / float64(n)
			re[k] += sample * math.Cos(angle)
			im[k] += sample * math.Sin(angle)
		}
	}
	return re, im
}
