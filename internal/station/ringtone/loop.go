package ringtone

import (
	"math"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// Loop is an endless ring from one cycle of a pattern: returns PCM in chunks of any
// size, continuing where it stopped. The volume of each chunk is a
// linear ramp from gainFrom to gainTo: the caller decides how the ring fades in and is ducked,
// and chunk joins do not click. Not goroutine-safe.
type Loop struct {
	cycle []int16
	pos   int
}

// NewLoop returns a ring from the pattern, at the start of the cycle.
func NewLoop(p Pattern) *Loop { return &Loop{cycle: p.Render()} }

// Read fills dst with the next samples of the ring.
func (l *Loop) Read(dst []int16, gainFrom, gainTo float64) {
	if len(l.cycle) == 0 {
		clear(dst)
		return
	}
	n := len(dst)
	for i := range dst {
		g := gainFrom
		if n > 1 {
			g += (gainTo - gainFrom) * float64(i) / float64(n-1)
		}
		dst[i] = scale(l.cycle[l.pos], g)
		l.pos++
		if l.pos == len(l.cycle) {
			l.pos = 0
		}
	}
}

func scale(v int16, g float64) int16 {
	g = math.Max(0, math.Min(1, g))
	return int16(math.Round(float64(v) * g))
}

// Once returns a one-shot signal (Offline) whole, with lead silence at the start: audiod's output
// opens from zero, and the first milliseconds of sound would otherwise be lost.
func Once(p Pattern, leadSamples int) []int16 {
	pcm := p.Render()
	out := make([]int16, leadSamples+len(pcm))
	copy(out[leadSamples:], pcm)
	return out
}

// Bytes converts PCM to S16LE for AudioFrame.data.
func Bytes(pcm []int16) []byte {
	return pcmle.Int16Bytes(pcm)
}
