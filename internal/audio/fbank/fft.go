package fbank

import (
	"math"
	"math/cmplx"
)

// fftPlan is a forward complex FFT without normalisation. For real PCM we
// compute the full spectrum and fbank uses half of it; this is simpler and gives the same
// power spectrum as Kaldi's real FFT.
type fftPlan struct {
	size     int
	reverse  []int
	twiddles []complex128
}

func newFFTPlan(size int) fftPlan {
	p := fftPlan{
		size:     size,
		reverse:  make([]int, size),
		twiddles: make([]complex128, size/2),
	}
	bits := 0
	for 1<<bits < size {
		bits++
	}
	for i := 1; i < size; i++ {
		p.reverse[i] = (p.reverse[i>>1] >> 1) | ((i & 1) << (bits - 1))
	}
	for i := range p.twiddles {
		angle := -2 * math.Pi * float64(i) / float64(size)
		p.twiddles[i] = cmplx.Rect(1, angle)
	}
	return p
}

func (p *fftPlan) transform(re, im []float64) {
	for i, j := range p.reverse {
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}

	for length := 2; length <= p.size; length <<= 1 {
		half := length / 2
		step := p.size / length
		for start := 0; start < p.size; start += length {
			for j := 0; j < half; j++ {
				w := p.twiddles[j*step]
				even, odd := start+j, start+j+half
				wr, wi := real(w), imag(w)
				tr := wr*re[odd] - wi*im[odd]
				ti := wr*im[odd] + wi*re[odd]
				re[odd], im[odd] = re[even]-tr, im[even]-ti
				re[even], im[even] = re[even]+tr, im[even]+ti
			}
		}
	}
}
