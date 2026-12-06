// Package fbank computes streaming log-power Mel filterbanks whose processing chain matches Kaldi.
//
// Each frame goes through Gaussian dither, DC removal, pre-emphasis, a Hamming
// window, zero padding to a power of two, the power spectrum and a triangular
// Mel bank from 0 Hz to Nyquist. The logarithm is natural. VTLN is not supported;
// the frame energy is neither computed nor appended to the features.
//
// Alice's RNNT needs 16 kHz, a 20 ms window, a 10 ms hop, 80 bands,
// pre-emphasis 0.97, RemoveDC and SnipEdges. ECAPA needs a 40 ms window and a 24 ms hop.
// With SnipEdges frames are built from real samples only, without center padding.
package fbank

import (
	"fmt"
	"math"
	"math/rand"
	"time"
)

const (
	// The float32 epsilon Kaldi uses to floor the energy before the logarithm.
	logEpsilon = 1.1920928955078125e-7
	ditherSeed = 1
)

// Config sets the parameters of one mono int16 PCM channel. The rate is in Hz;
// durations are rounded to the nearest whole number of samples. A zero Dither
// turns the noise off; SnipEdges turns window centering off.
type Config struct {
	SampleRate  int
	FrameLength time.Duration
	FrameShift  time.Duration
	NumBins     int
	Preemphasis float64
	Dither      float64
	RemoveDC    bool
	SnipEdges   bool
}

// Computer keeps the PCM tail between PushPCM calls. It is not thread-safe:
// one feature stream must be processed by one Computer.
type Computer struct {
	cfg        Config
	frameSize  int
	frameShift int
	fftSize    int

	window  []float64
	filters []melFilter
	fft     fftPlan

	frame []int16
	work  []float64
	re    []float64
	im    []float64
	power []float64

	// samples[0] has the absolute index start, total is the number of all samples
	// received. Absolute positions express both window modes the same way.
	samples   []int16
	start     int64
	total     int64
	nextFrame int64

	rng *rand.Rand
}

// New checks the configuration and builds the window, FFT plan and Mel filters up front.
func New(cfg Config) (*Computer, error) {
	if cfg.SampleRate <= 0 {
		return nil, fmt.Errorf("fbank: SampleRate must be positive")
	}
	if cfg.NumBins <= 0 {
		return nil, fmt.Errorf("fbank: NumBins must be positive")
	}
	if math.IsNaN(cfg.Preemphasis) || math.IsInf(cfg.Preemphasis, 0) || cfg.Preemphasis < 0 || cfg.Preemphasis > 1 {
		return nil, fmt.Errorf("fbank: Preemphasis must be in [0, 1]")
	}
	if math.IsNaN(cfg.Dither) || math.IsInf(cfg.Dither, 0) || cfg.Dither < 0 {
		return nil, fmt.Errorf("fbank: Dither must be finite and non-negative")
	}

	frameSize, err := durationSamples(cfg.SampleRate, cfg.FrameLength)
	if err != nil {
		return nil, fmt.Errorf("fbank: FrameLength: %w", err)
	}
	frameShift, err := durationSamples(cfg.SampleRate, cfg.FrameShift)
	if err != nil {
		return nil, fmt.Errorf("fbank: FrameShift: %w", err)
	}

	fftSize := 1
	maxInt := int(^uint(0) >> 1)
	for fftSize < frameSize {
		if fftSize > maxInt/2 {
			return nil, fmt.Errorf("fbank: FFT size too large")
		}
		fftSize <<= 1
	}
	if cfg.NumBins > fftSize/2 {
		return nil, fmt.Errorf("fbank: NumBins=%d exceeds the %d positive FFT frequencies", cfg.NumBins, fftSize/2)
	}

	c := &Computer{
		cfg:        cfg,
		frameSize:  frameSize,
		frameShift: frameShift,
		fftSize:    fftSize,
		window:     make([]float64, frameSize),
		frame:      make([]int16, frameSize),
		work:       make([]float64, frameSize),
		re:         make([]float64, fftSize),
		im:         make([]float64, fftSize),
		power:      make([]float64, fftSize/2+1),
		fft:        newFFTPlan(fftSize),
	}
	if frameSize == 1 {
		c.window[0] = 1
	} else {
		for i := range c.window {
			// Kaldi's Hamming exactly, not the similar-looking symmetric Hann window.
			c.window[i] = 0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(frameSize-1))
		}
	}
	c.filters = newMelFilters(cfg.SampleRate, fftSize, cfg.NumBins)
	c.rng = rand.New(rand.NewSource(ditherSeed))
	return c, nil
}

// PushPCM appends mono PCM and returns every frame there is enough data for.
// The incomplete tail is kept, so call boundaries do not affect the result.
// Each returned frame has NumBins values and shares no memory with the others.
//
// With SnipEdges=false the first frame is centered and reflects the left edge,
// as in Kaldi. There is no separate Flush: a frame that needs the right edge reflected
// waits for more real samples. Alice models should use SnipEdges=true.
func (c *Computer) PushPCM(pcm []int16) (frames [][]float32) {
	c.samples = append(c.samples, pcm...)
	c.total += int64(len(pcm))

	for {
		frameStart := c.nextFrameStart()
		if frameStart+int64(c.frameSize) > c.total {
			break
		}
		for i := range c.frame {
			pos := frameStart + int64(i)
			if pos < 0 {
				// Kaldi reflects the edge without repeating the edge sample: -1 -> 0.
				pos = -pos - 1
			}
			c.frame[i] = c.samples[pos-c.start]
		}
		frames = append(frames, c.processFrame(c.frame))
		c.nextFrame++
		c.discardConsumed()
	}
	return frames
}

// Reset drops the buffered PCM and returns the dither generator to its initial
// state. After Reset the stream reproduces the features of a new Computer bit for bit.
func (c *Computer) Reset() {
	c.samples = c.samples[:0]
	c.start = 0
	c.total = 0
	c.nextFrame = 0
	c.rng = rand.New(rand.NewSource(ditherSeed))
}

func (c *Computer) nextFrameStart() int64 {
	start := c.nextFrame * int64(c.frameShift)
	if !c.cfg.SnipEdges {
		start -= int64(c.frameSize / 2)
	}
	return start
}

func (c *Computer) discardConsumed() {
	keepFrom := c.nextFrameStart()
	if keepFrom < 0 {
		keepFrom = 0
	}
	if keepFrom <= c.start {
		return
	}
	drop := keepFrom - c.start
	if drop > int64(len(c.samples)) {
		drop = int64(len(c.samples))
	}
	copy(c.samples, c.samples[int(drop):])
	c.samples = c.samples[:len(c.samples)-int(drop)]
	c.start += drop
}

func (c *Computer) processFrame(samples []int16) []float32 {
	c.prepareFrame(samples)
	c.fft.transform(c.re, c.im)
	for k := range c.power {
		c.power[k] = c.re[k]*c.re[k] + c.im[k]*c.im[k]
	}

	out := make([]float32, c.cfg.NumBins)
	for i, filter := range c.filters {
		energy := 0.0
		for j, weight := range filter.weights {
			energy += weight * c.power[filter.start+j]
		}
		out[i] = float32(math.Log(math.Max(energy, logEpsilon)))
	}
	return out
}

// prepareFrame leaves the weighted window in re before the FFT; this also lets tests
// separate the order dither -> DC -> preemphasis -> Hamming.
func (c *Computer) prepareFrame(samples []int16) {
	clear(c.re)
	clear(c.im)
	for i, sample := range samples {
		c.work[i] = float64(sample)
		if c.cfg.Dither != 0 {
			c.work[i] += c.cfg.Dither * c.rng.NormFloat64()
		}
	}

	if c.cfg.RemoveDC {
		mean := 0.0
		for _, sample := range c.work {
			mean += sample
		}
		mean /= float64(len(c.work))
		for i := range c.work {
			c.work[i] -= mean
		}
	}

	if c.cfg.Preemphasis != 0 {
		for i := len(c.work) - 1; i > 0; i-- {
			c.work[i] -= c.cfg.Preemphasis * c.work[i-1]
		}
		// For the first sample Kaldi uses the sample itself as its history.
		c.work[0] -= c.cfg.Preemphasis * c.work[0]
	}

	for i, sample := range c.work {
		c.re[i] = sample * c.window[i]
	}
}

func durationSamples(sampleRate int, d time.Duration) (int, error) {
	if d <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	samples := float64(sampleRate) * d.Seconds()
	if math.IsInf(samples, 0) || samples > float64(int(^uint(0)>>1)) {
		return 0, fmt.Errorf("duration too large")
	}
	n := int(math.Round(samples))
	if n < 1 {
		return 0, fmt.Errorf("duration shorter than one sample")
	}
	return n, nil
}
