package fbank

import "math"

// melFilter keeps only the non-zero part of the triangle: start is the first FFT bin,
// weights run over consecutive bins. The zero weights at the vertices are not stored.
type melFilter struct {
	start   int
	weights []float64
}

func newMelFilters(sampleRate, fftSize, numBins int) []melFilter {
	// NumBins+2 vertices define NumBins triangles. The vertices are uniform on the
	// Mel scale, not in hertz; this matters for Kaldi compatibility.
	points := make([]float64, numBins+2)
	lowMel := hzToMel(0)
	highMel := hzToMel(float64(sampleRate) / 2)
	for i := range points {
		points[i] = lowMel + float64(i)*(highMel-lowMel)/float64(numBins+1)
	}

	filters := make([]melFilter, numBins)
	for i := range filters {
		left, center, right := points[i], points[i+1], points[i+2]
		first := -1
		for bin := 0; bin <= fftSize/2; bin++ {
			freq := float64(bin) * float64(sampleRate) / float64(fftSize)
			mel := hzToMel(freq)
			if mel <= left || mel >= right {
				continue
			}
			weight := 0.0
			if mel <= center {
				weight = (mel - left) / (center - left)
			} else {
				weight = (right - mel) / (right - center)
			}
			if weight == 0 {
				continue
			}
			if first < 0 {
				first = bin
			}
			filters[i].weights = append(filters[i].weights, weight)
		}
		if first >= 0 {
			filters[i].start = first
		}
	}
	return filters
}

func hzToMel(hz float64) float64 {
	return 1127 * math.Log1p(hz/700)
}
