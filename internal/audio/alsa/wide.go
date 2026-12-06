package alsa

import "math"

// The pure part of S32_LE input: conversion to int16 and the bring-up probe. Kept out of
// the cgo code so that the arithmetic (shift, per-channel AC/DC) is tested on
// any machine; on the station it is visible only in the engine logs.

// wideShift is the actual S32→int16 shift for Config.WideShift: 0 and anything outside
// (0, 16] means 16 (an MSB-aligned sample), otherwise as given (8 for the
// right-aligned 24-bit PDM of the Mini 1).
func wideShift(configured int) int {
	if configured <= 0 || configured > 16 {
		return 16
	}
	return configured
}

// narrowWide converts S32 samples to int16 with a right shift.
// len(dst) >= len(src); the extra tail of dst is left alone.
func narrowWide(dst []int16, src []int32, shift int) {
	for i, v := range src {
		dst[i] = int16(v >> shift)
	}
}

// channelStats computes, for each of channels interleaved channels, the mean
// (DC) and the RMS without the DC component (AC) in int32 units. AC rather than
// the full RMS: the Mini microphones carry a large DC (the stock dmicarray chain
// carries it too, the models' CMN eats it), so "audibility" is measured without it.
// rms and mean must hold channels values; an incomplete last frame is not
// counted. Empty input gives zeros, not NaN.
func channelStats(samples []int32, channels int, rms, mean []float64) {
	frames := len(samples) / channels
	for k := 0; k < channels; k++ {
		if frames == 0 {
			rms[k], mean[k] = 0, 0
			continue
		}
		var sum, sumsq float64
		for i := k; i < frames*channels; i += channels {
			v := float64(samples[i])
			sum += v
			sumsq += v * v
		}
		m := sum / float64(frames)
		mean[k] = m
		// max(…, 0): on an almost constant signal E[x²]−E[x]² may dip slightly below
		// zero from rounding, and its sqrt would be NaN in the logs.
		rms[k] = math.Sqrt(math.Max(sumsq/float64(frames)-m*m, 0))
	}
}
