package speech

// resample.go resamples synthesised PCM to SynthSampleRate. The hub and stations count sound
// time at 24 kHz (provider.go); a server with another rate (Piper: 22050) is resampled
// here, chunk by chunk of the stream, without a seam between them.

import "math"

// resampler is linear interpolation of s16 mono from → to, by chunks. A zero from or from ==
// to means no change.
type resampler struct {
	from, to int
	// pos is the position of the next output sample in the input, counted from prev (index 0 when
	// have) or from the start of the next chunk.
	pos  float64
	prev int16
	have bool
}

func newResampler(from, to int) *resampler { return &resampler{from: from, to: to} }

// passthrough means there is nothing to resample.
func (r *resampler) passthrough() bool { return r == nil || r.from <= 0 || r.to <= 0 || r.from == r.to }

// push takes the next input chunk and returns as much output as it yields. The chunk's last input
// sample stays as the anchor for the next one.
func (r *resampler) push(in []int16) []int16 {
	if r.passthrough() || len(in) == 0 {
		return in
	}
	x := in
	if r.have {
		x = make([]int16, 0, len(in)+1)
		x = append(append(x, r.prev), in...)
	}
	step := float64(r.from) / float64(r.to)
	last := float64(len(x) - 1)
	out := make([]int16, 0, int(float64(len(in))/step)+2)
	for r.pos <= last {
		i := int(r.pos)
		f := r.pos - float64(i)
		v := float64(x[i])
		if f > 0 && i+1 < len(x) {
			v += (float64(x[i+1]) - v) * f
		}
		out = append(out, int16(math.Round(v)))
		r.pos += step
	}
	r.pos -= last
	r.prev, r.have = x[len(x)-1], true
	return out
}
