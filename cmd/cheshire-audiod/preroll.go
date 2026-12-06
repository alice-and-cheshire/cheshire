package main

import "github.com/alice-and-cheshire/cheshire/internal/audio/dsp"

// pcmRing is a ring of the latest PCM samples of fixed capacity: writing without shifting. The
// preroll window (24 000 samples) used to be shifted whole on every tick between turns while
// ASR or voiceprints were on (libraries.md §3.6).
type pcmRing struct {
	buf  []int16
	next int  // where to write the next sample
	full bool // the ring has gone full circle: the oldest sample is buf[next]
}

// push appends speech samples (float32 ±1, saturating) to a ring of limit samples; a new
// capacity keeps the last samples of the old one. limit ≤ 0 means no preroll (a 0 ms window).
func (r *pcmRing) push(speech []float32, limit int) {
	if limit <= 0 {
		return
	}
	if len(r.buf) != limit {
		r.resize(limit)
	}
	if len(speech) > limit {
		speech = speech[len(speech)-limit:]
	}
	for _, v := range speech {
		r.buf[r.next] = dsp.Clamp16(v)
		r.next++
		if r.next == len(r.buf) {
			r.next, r.full = 0, true
		}
	}
}

func (r *pcmRing) resize(limit int) {
	keep := r.ordered()
	if len(keep) > limit {
		keep = keep[len(keep)-limit:]
	}
	r.buf = make([]int16, limit)
	r.next = copy(r.buf, keep)
	r.full = r.next == limit
	if r.full {
		r.next = 0
	}
}

// ordered returns the contents from the oldest sample (a new slice; nil if empty).
func (r *pcmRing) ordered() []int16 {
	n := r.next
	if r.full {
		n = len(r.buf)
	}
	if n == 0 {
		return nil
	}
	out := make([]int16, 0, n)
	if r.full {
		out = append(out, r.buf[r.next:]...)
	}
	return append(out, r.buf[:r.next]...)
}

// take returns the contents in order; the ring starts anew, the capacity stays.
func (r *pcmRing) take() []int16 {
	out := r.ordered()
	r.next, r.full = 0, false
	return out
}
