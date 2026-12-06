// Package ultrasound is a passive meter of sound above 18 kHz on the raw
// microphone capture (Midi: 96 kHz, before VQE). It emits nothing and decides nothing:
// only numbers for telemetry, whether the room has ultrasound and tones in it (advertising
// beacons, other devices), to correlate them with false «Алиса» activations.
//
// Yandex's neural post-classifier (ultrasound_postclassifier_v1.tflite) is
// deliberately not wired in here: it is the last stage of an active Doppler sonar
// (the station emits a pilot tone, the microphones catch the echo), the stock firmware never calls it,
// the firmware has no detector configuration, and it takes its features from a projection hard-coded in
// libyandex_evil; with guessed parameters its scores would be noise
// (docs/alice-models.md).
//
// The method is the same as the library's classic type 1/2 detector: band
// energy and how pronounced a narrow peak is. A Hann window, the largest power-of-two FFT
// that fits into the chunk (2048 of 3072 on the Midi: 46.9 Hz bins), the power spectrum
// of the mean over the microphones. Meter is not thread-safe.
package ultrasound

import (
	"errors"
	"math"
)

// Report bands, Hz: speech (the reference) and three ultrasonic ones.
var (
	SpeechBand = [2]float64{2000, 8000}
	Bands      = [3][2]float64{{18000, 23000}, {23000, 30000}, {30000, 45000}}
)

const (
	// toneFloorHz: peaks are searched above this frequency.
	toneFloorHz = 18000
	// toneProminenceDB: a tone is a bin this much stronger than the mean of its neighbours.
	toneProminenceDB = 15
	// neighbours: neighbours on both sides of the peak (excluding the nearest guard bins).
	neighbours, guard = 24, 2
	// MinRate: below it Nyquist does not reach the top band (45 kHz).
	MinRate = 90000
)

// ErrRate: the capture rate gives no ultrasound (Mini: 48 kHz, Nyquist 24 kHz).
var ErrRate = errors.New("ultrasound: capture rate below 90 kHz")

// Reading is one window.
type Reading struct {
	// BandDB is the energy of Bands relative to SpeechBand, dB.
	BandDB [3]float32
	// PeakHz, ProminenceDB: the most pronounced bin above 18 kHz and how much
	// stronger it is than the mean of its neighbours; Tone means ProminenceDB ≥ 15 dB.
	PeakHz       float32
	ProminenceDB float32
	Tone         bool
}

// Meter holds the FFT and buffers of one size; no allocations per window.
type Meter struct {
	rate   float64
	n      int
	window []float64
	re, im []float64
	power  []float64
	prefix []float64
	cos    []float64
	sin    []float64
}

// New returns a meter for capture at rate Hz with chunks of chunk frames.
func New(rate, chunk int) (*Meter, error) {
	if rate < MinRate {
		return nil, ErrRate
	}
	n := 1
	for n*2 <= chunk {
		n *= 2
	}
	if n < 256 {
		return nil, errors.New("ultrasound: chunk shorter than 256 frames")
	}
	m := &Meter{rate: float64(rate), n: n, window: make([]float64, n), re: make([]float64, n), im: make([]float64, n),
		power: make([]float64, n/2+1), prefix: make([]float64, 0, n/2+2), cos: make([]float64, n/2), sin: make([]float64, n/2)}
	for i := range m.window {
		m.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
	}
	for i := range m.cos {
		a := -2 * math.Pi * float64(i) / float64(n)
		m.cos[i], m.sin[i] = math.Cos(a), math.Sin(a)
	}
	return m, nil
}

// Size is the FFT length.
func (m *Meter) Size() int { return m.n }

// BinHz is the bin width.
func (m *Meter) BinHz() float64 { return m.rate / float64(m.n) }

// Analyze runs a window over a chunk of microphones: interleaved float, micsN channels, at least
// Size() frames. The microphone spectra are averaged by power.
func (m *Meter) Analyze(mics []float32, micsN int) (Reading, error) {
	if micsN <= 0 || len(mics) < m.n*micsN {
		return Reading{}, errors.New("ultrasound: chunk shorter than the window")
	}
	clear(m.power)
	for ch := range micsN {
		var mean float64
		for i := range m.n {
			mean += float64(mics[i*micsN+ch])
		}
		mean /= float64(m.n)
		for i := range m.n {
			m.re[i] = (float64(mics[i*micsN+ch]) - mean) * m.window[i]
			m.im[i] = 0
		}
		m.fft()
		for k := range m.power {
			m.power[k] += m.re[k]*m.re[k] + m.im[k]*m.im[k]
		}
	}
	var r Reading
	speech := m.bandEnergy(SpeechBand)
	for i, b := range Bands {
		r.BandDB[i] = float32(db(m.bandEnergy(b), speech))
	}
	r.PeakHz, r.ProminenceDB = m.peak()
	r.Tone = r.ProminenceDB >= toneProminenceDB
	return r, nil
}

func (m *Meter) bandEnergy(b [2]float64) float64 {
	from, to := int(math.Ceil(b[0]/m.BinHz())), int(math.Floor(b[1]/m.BinHz()))
	to = min(to, len(m.power)-1)
	var e float64
	for k := from; k <= to; k++ {
		e += m.power[k]
	}
	return e
}

// peak is the local maximum above toneFloorHz that stands out most above the mean of its
// neighbours (±neighbours bins, excluding the Hann window's main lobe ±guard). The mean comes from
// prefix sums: one pass over the spectrum, no sorting.
func (m *Meter) peak() (hz, prominence float32) {
	m.prefix = m.prefix[:0]
	var acc float64
	m.prefix = append(m.prefix, 0)
	for _, p := range m.power {
		acc += p
		m.prefix = append(m.prefix, acc)
	}
	sum := func(a, b int) float64 { return m.prefix[b+1] - m.prefix[a] } // [a, b]
	from := int(math.Ceil(toneFloorHz/m.BinHz())) + neighbours
	to := len(m.power) - 1 - neighbours
	best, bestK := math.Inf(-1), -1
	for k := from; k <= to; k++ {
		if m.power[k] <= 0 || m.power[k] < m.power[k-1] || m.power[k] < m.power[k+1] {
			continue // not a local maximum
		}
		around := (sum(k-neighbours, k-guard-1) + sum(k+guard+1, k+neighbours)) / float64(2*(neighbours-guard))
		if p := db(m.power[k], around); p > best {
			best, bestK = p, k
		}
	}
	if bestK < 0 || math.IsInf(best, 0) {
		return 0, 0
	}
	return float32(float64(bestK) * m.BinHz()), float32(best)
}

// fft is an in-place FFT (radix-2, iterative) over re/im. The slices are in local
// variables: the compiler then keeps them in registers and drops some bounds checks.
func (m *Meter) fft() {
	n := m.n
	re, im, cos, sin := m.re[:n], m.im[:n], m.cos, m.sin
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half, step := size/2, n/size
		for start := 0; start < n; start += size {
			a, b := re[start:start+half], re[start+half:start+size]
			ai, bi := im[start:start+half], im[start+half:start+size]
			for k := range a {
				c, s := cos[k*step], sin[k*step]
				tr := b[k]*c - bi[k]*s
				ti := b[k]*s + bi[k]*c
				b[k], bi[k] = a[k]-tr, ai[k]-ti
				a[k] += tr
				ai[k] += ti
			}
		}
	}
}

// db is 10·log10(a/b); empty bands get the floor of −120 dB.
func db(a, b float64) float64 {
	const floor = 1e-12
	return 10 * math.Log10(max(a, floor)/max(b, floor))
}
