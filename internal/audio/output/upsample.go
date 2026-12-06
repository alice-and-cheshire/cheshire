package output

import (
	"encoding/binary"
	"math"
)

// Half-band interpolator 24 → 48 kHz. An even output sample is the input sample as is, an odd one
// lies between its neighbours, with upsampleTaps taps on each side (Kaiser window). The odd sample used to be a copy of
// the even one (sample repeat): the device is opened at 48 kHz, the ALSA plug chain does not resample, and
// mirror images of speech above 12 kHz reached the speaker (library audit, libraries.md §3.6).
// With these coefficients the image of a tone up to 8 kHz is 78 dB below it (it was ~11 dB at 4 kHz), the passband
// up to 8 kHz is flat, −0.5 dB at 11 kHz. The delay is upsampleTaps input samples (0.67 ms).
const (
	upsampleTaps = 16
	upsampleBeta = 8.0
	// upsampleHist is the input samples the next frame needs: the window without the last one.
	upsampleHist = 2*upsampleTaps - 1
)

// upsampleCoef is half of the symmetric odd-phase filter: the weight of the pair x[m-k], x[m+1+k].
var upsampleCoef = halfBandCoef(upsampleTaps, upsampleBeta)

// halfBandCoef is sinc at points k+0.5 under a Kaiser window; both halves sum to 1 (a constant
// signal passes unchanged).
func halfBandCoef(taps int, beta float64) [upsampleTaps]float32 {
	var c [upsampleTaps]float32
	raw := make([]float64, taps)
	sum := 0.0
	for k := range taps {
		t := float64(k) + 0.5
		r := t / (float64(taps) + 0.5)
		raw[k] = math.Sin(math.Pi*t) / (math.Pi * t) * besselI0(beta*math.Sqrt(1-r*r)) / besselI0(beta)
		sum += 2 * raw[k]
	}
	for k := range taps {
		c[k] = float32(raw[k] / sum)
	}
	return c
}

// besselI0 is the modified Bessel function of the first kind of order zero (Kaiser window).
func besselI0(x float64) float64 {
	s, term := 1.0, 1.0
	for k := 1; k < 40; k++ {
		term *= x / 2 / float64(k)
		s += term * term
	}
	return s
}

// upsampler converts 24 kHz mono S16LE → 48 kHz stereo (L=R) for one stream: the filter needs
// samples of the previous frame, so the state is per stream. Buffers are reused: the result of
// Push is valid until the next call (the mixer copies it into its ring). Not
// thread-safe: a stream's frames come from one IPC goroutine.
type upsampler struct {
	x   []float32 // window: upsampleHist samples of history, then the current frame
	out []int16
}

func newUpsampler() *upsampler {
	return &upsampler{x: make([]float32, upsampleHist)}
}

// Push takes an S16LE frame (of even length); the output has four samples per input sample (two L=R pairs),
// delayed by upsampleTaps samples. last marks the end of the stream: the delay tail comes out as zeros
// after it, and the history is cleared.
func (u *upsampler) Push(data []byte, last bool) []int16 {
	u.x = u.x[:upsampleHist]
	for i := 0; i+1 < len(data); i += 2 {
		u.x = append(u.x, float32(int16(binary.LittleEndian.Uint16(data[i:]))))
	}
	if last {
		for range upsampleTaps {
			u.x = append(u.x, 0)
		}
	}
	n := len(u.x) - upsampleHist
	u.out = u.out[:0]
	for j := range n {
		m := j + upsampleTaps - 1 // centre: x[m] is the even sample, the odd one is between x[m] and x[m+1]
		var odd float32
		for k, c := range upsampleCoef {
			odd += c * (u.x[m-k] + u.x[m+1+k])
		}
		even := int16(u.x[m]) // an integer from int16: as is
		o := clamp16(odd)
		u.out = append(u.out, even, even, o, o)
	}
	copy(u.x, u.x[n:])
	u.x = u.x[:upsampleHist]
	if last {
		clear(u.x)
	}
	return u.out
}

func clamp16(v float32) int16 {
	switch {
	case v >= math.MaxInt16:
		return math.MaxInt16
	case v <= math.MinInt16:
		return math.MinInt16
	}
	return int16(math.Round(float64(v)))
}
