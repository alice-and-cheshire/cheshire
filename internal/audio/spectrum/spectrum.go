// Package spectrum computes spectrum bands for the light equaliser. It works on the sound that goes to
// the output, so it lives in the output thread: no allocations, an analysis frame takes a fraction of a millisecond,
// and it runs once every two output periods.
//
// The bands are logarithmic and sum the power: music has less of it at the top, but the bands are wider there,
// so the picture comes out even. The level is relative: the station shows what is happening in the track,
// not how loud it was mastered, so the top of the scale slowly follows the loudest band.
package spectrum

import "math"

const (
	// Bands is the number of bands in a frame.
	Bands = 12

	decimation = 2    // 24 kHz is plenty: the eye cannot see a difference above 11 kHz
	fftSize    = 1024 // at 24 kHz: a 43 ms window and 23 Hz steps, the bass is still distinguishable
	hopMs      = 40   // 25 frames a second: the ring cannot show more, it renders at 30

	lowHz  = 50.0
	highHz = 11000.0

	rangeDB    = 30.0  // the scale below the loudest band
	gateDB     = -60.0 // below this there is no music: decoder noise must not blink
	peakFallDB = 0.1   // per frame: 2.5 dB/s, a quiet passage is not blown up at once
	release    = 0.8   // level decay per frame: up instantly, down over a third of a second
)

// Analyzer computes the bands from interleaved stereo. Not thread-safe.
type Analyzer struct {
	hopFrames int

	ring   [fftSize]float64 // mono after decimation
	pos    int
	filled int
	pair   float64 // the first half of a pair for decimation
	odd    bool
	frames int // frames since the last analysis

	hann     [fftSize]float64
	cos, sin [fftSize / 2]float64
	rev      [fftSize]int
	re, im   [fftSize]float64

	binLo, binHi [Bands]int
	peak         float64
	level        [Bands]float64
}

// New returns an analyser for a stream at this rate (stereo).
func New(rate int) *Analyzer {
	a := &Analyzer{hopFrames: rate * hopMs / 1000, peak: gateDB}
	bits := 0
	for 1<<bits < fftSize {
		bits++
	}
	for i := range a.hann {
		a.hann[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/fftSize)
		r := 0
		for b := range bits {
			r |= (i >> b & 1) << (bits - 1 - b)
		}
		a.rev[i] = r
	}
	for i := range a.cos {
		a.cos[i] = math.Cos(2 * math.Pi * float64(i) / fftSize)
		a.sin[i] = -math.Sin(2 * math.Pi * float64(i) / fftSize)
	}
	binHz := float64(rate) / decimation / fftSize
	edge := func(b int) float64 { return lowHz * math.Pow(highHz/lowHz, float64(b)/Bands) }
	for b := range Bands {
		lo := int(math.Round(edge(b) / binHz))
		hi := int(math.Round(edge(b+1) / binHz))
		a.binLo[b], a.binHi[b] = lo, max(hi, lo+1)
	}
	return a
}

// Reset: the music ended, the next track starts from a clean slate.
func (a *Analyzer) Reset() {
	a.pos, a.filled, a.frames, a.pair, a.odd = 0, 0, 0, 0, false
	a.peak = gateDB
	a.level = [Bands]float64{}
}

// Feed takes stereo frames and, when it is time, returns new levels 0..255. nil means it is not
// time yet, the window is not full yet, or silence is playing.
func (a *Analyzer) Feed(pcm []int16) []byte {
	for i := 0; i+1 < len(pcm); i += 2 {
		mono := (float64(pcm[i]) + float64(pcm[i+1])) / (2 * 32768)
		a.frames++
		if !a.odd {
			a.pair, a.odd = mono, true
			continue
		}
		a.odd = false
		a.ring[a.pos] = (a.pair + mono) / 2
		a.pos = (a.pos + 1) % fftSize
		if a.filled < fftSize {
			a.filled++
		}
	}
	if a.frames < a.hopFrames || a.filled < fftSize {
		return nil
	}
	a.frames = 0
	return a.analyze()
}

func (a *Analyzer) analyze() []byte {
	for i := range fftSize {
		j := a.rev[i]
		a.re[j] = a.ring[(a.pos+i)%fftSize] * a.hann[i]
		a.im[j] = 0
	}
	for size := 2; size <= fftSize; size *= 2 {
		half, step := size/2, fftSize/size
		for start := 0; start < fftSize; start += size {
			for k := range half {
				wr, wi := a.cos[k*step], a.sin[k*step]
				i, j := start+k, start+k+half
				tr := a.re[j]*wr - a.im[j]*wi
				ti := a.re[j]*wi + a.im[j]*wr
				a.re[j], a.im[j] = a.re[i]-tr, a.im[i]-ti
				a.re[i], a.im[i] = a.re[i]+tr, a.im[i]+ti
			}
		}
	}

	// A full-scale sine gives power 1, i.e. 0 dB.
	const norm = (fftSize / 4.0) * (fftSize / 4.0)
	var db [Bands]float64
	loudest := math.Inf(-1)
	for b := range Bands {
		sum := 1e-12
		for k := a.binLo[b]; k < a.binHi[b]; k++ {
			sum += (a.re[k]*a.re[k] + a.im[k]*a.im[k]) / norm
		}
		db[b] = 10 * math.Log10(sum)
		loudest = max(loudest, db[b])
	}
	a.peak = max(loudest, a.peak-peakFallDB, gateDB)

	out := make([]byte, Bands)
	silent := true
	for b := range Bands {
		target := 0.0
		if loudest >= gateDB {
			target = (db[b] - (a.peak - rangeDB)) / rangeDB
		}
		target = min(max(target, 0), 1)
		a.level[b] = max(target, a.level[b]*release)
		out[b] = byte(a.level[b]*255 + 0.5)
		silent = silent && out[b] == 0
	}
	if silent {
		return nil
	}
	return out
}
