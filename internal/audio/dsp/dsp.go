// Package dsp is the pure arithmetic of the cheshire-audiod audio thread: capture
// channel layout, DC block, float↔int16 conversion, RMS. No dependency
// on hardware or libraries: everything here is tested on the dev machine, and
// the audio thread calls these functions 31–62 times a second, so they do not
// allocate when given a buffer.
package dsp

import "math"

// Deinterleave: capture channels → float [-1,1). The first micsN are microphones,
// the LAST spkN are the speaker reference (for AEC), the middle is ignored.
// Stock layouts from quasar.cfg (audioDevice): Midi 8 ch = 4 mics +
// 4 reference (reference from the 4th); Mini 1 8 ch = 4 mics + 2 micUnknown + 2 reference:
// the reference is at the END (6–7), and 4–5 are junk unknown slots; feeding them
// to VQE as reference ruins AEC and deafens the spotter (found 2026-10-25).
func Deinterleave(raw []int16, mics, spk []float32, micsN, spkN, capChans int) {
	for s := 0; s*capChans+capChans-1 < len(raw); s++ {
		for c := 0; c < micsN; c++ {
			mics[s*micsN+c] = float32(raw[s*capChans+c]) / 32768.0
		}
		for c := 0; c < spkN; c++ {
			spk[s*spkN+c] = float32(raw[s*capChans+capChans-spkN+c]) / 32768.0
		}
	}
}

// DCBlock subtracts the running mean from interleaved channels
// (float [-1,1)): the classic DC blocker m += α(x−m); y = x − m.
// α=0.002 at 16 kHz: cutoff ~5 Hz (speech at 85 Hz+ is untouched),
// converges to 14% of the offset in ~0.1 s. mean holds one value per channel and lives
// between calls.
func DCBlock(pcm []float32, mean []float64) {
	if len(mean) == 0 {
		return
	}
	const alpha = 0.002
	ch := len(mean)
	n := len(pcm) / ch
	for k := range mean {
		m := mean[k]
		for i := 0; i < n; i++ {
			x := float64(pcm[i*ch+k])
			m += alpha * (x - m)
			pcm[i*ch+k] = float32(x - m)
		}
		mean[k] = m
	}
}

// Clamp16: float [-1,1) → int16 with saturation.
func Clamp16(v float32) int16 {
	x := int32(v * 32767.0)
	if x > 32767 {
		x = 32767
	} else if x < -32768 {
		x = -32768
	}
	return int16(x)
}

// ToInt16 converts a channel to int16, reusing dst: the spotter models
// take only int16, and each of them used to keep its own copy of the loop.
func ToInt16(dst []int16, src []float32) []int16 {
	if cap(dst) < len(src) {
		dst = make([]int16, len(src))
	}
	dst = dst[:len(src)]
	for i, v := range src {
		dst[i] = Clamp16(v)
	}
	return dst
}

// Interleave2 interleaves two equal channels into int16 (L R L R…): the feed of the two-channel
// intonation model. Channels of different length give an empty result.
func Interleave2(dst []int16, a, b []float32) []int16 {
	if len(a) != len(b) {
		return dst[:0]
	}
	n := len(a)
	if cap(dst) < 2*n {
		dst = make([]int16, 2*n)
	}
	dst = dst[:2*n]
	for i := 0; i < n; i++ {
		dst[2*i] = Clamp16(a[i])
		dst[2*i+1] = Clamp16(b[i])
	}
	return dst
}

// Interleave: VQE outputs → interleaved int16 (the spotter feed). All channels
// must have the same non-zero length n, and the buffer at least n×len(outs);
// otherwise false and the feed is not sent (an empty channel means a deaf spotter, not
// garbage in the model).
func Interleave(outs [][]float32, feed []int16) ([]int16, bool) {
	if len(outs) == 0 {
		return nil, false
	}
	n := len(outs[0])
	if n == 0 || n*len(outs) > len(feed) {
		return nil, false
	}
	for _, o := range outs {
		if len(o) != n {
			return nil, false
		}
	}
	for s := 0; s < n; s++ {
		for i, o := range outs {
			feed[s*len(outs)+i] = Clamp16(o[s])
		}
	}
	return feed[:n*len(outs)], true
}

// Gain copies a channel with gain and saturation to the int16 scale (in float
// units, like VQE: the AEC channel is quiet, ×5 brings it back to the scale of the others).
// The VQE buffer belongs to the library: gain in place poisoned the channel down to zero
// (2026-10-27), so only into dst.
func Gain(dst, src []float32, gain float32) []float32 {
	if cap(dst) < len(src) {
		dst = make([]float32, len(src))
	}
	dst = dst[:len(src)]
	for i, v := range src {
		g := v * gain
		if g > 32767 {
			g = 32767
		} else if g < -32768 {
			g = -32768
		}
		dst[i] = g
	}
	return dst
}

// RMS16 is the RMS in int16 units (the VAD threshold is counted in them, as in hardware.md).
func RMS16(f []float32) float64 {
	if len(f) == 0 {
		return 0
	}
	var sum float64
	for _, v := range f {
		sum += float64(v) * float64(v)
	}
	return 32767 * math.Sqrt(sum/float64(len(f)))
}
