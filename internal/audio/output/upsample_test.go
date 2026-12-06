package output

import (
	"math"
	"math/cmplx"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// tone24k is a sine of f Hz, n samples at 24 kHz, amplitude amp, in S16LE.
func tone24k(f float64, n int, amp float64) []byte {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(amp * math.Sin(2*math.Pi*f*float64(i)/24000))
	}
	return pcmle.Int16Bytes(s)
}

// level is the amplitude of frequency f in a 48 kHz mono signal (single-frequency DFT over a Hann window).
func level(x []float64, f float64) float64 {
	var acc complex128
	var wsum float64
	for i, v := range x {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(len(x)-1))
		acc += complex(v*w, 0) * cmplx.Exp(complex(0, -2*math.Pi*f*float64(i)/48000))
		wsum += w
	}
	return 2 * cmplx.Abs(acc) / wsum
}

// left is the left output channel; it also checks that the right one equals it.
func left(t *testing.T, st []int16) []float64 {
	t.Helper()
	if len(st)%2 != 0 {
		t.Fatalf("odd stereo buffer: %d", len(st))
	}
	l := make([]float64, len(st)/2)
	for i := range l {
		if st[2*i] != st[2*i+1] {
			t.Fatalf("L≠R at %d: %d %d", i, st[2*i], st[2*i+1])
		}
		l[i] = float64(st[2*i])
	}
	return l
}

// The mirror image of speech above 12 kHz is suppressed: a tone f gives an image at 24000-f. Sample repeat
// left it at −11 dB at 4 kHz and at −5 dB at 8 kHz.
func TestUpsamplerRejectsImages(t *testing.T) {
	for _, f := range []float64{440, 1000, 4000, 8000} {
		out := left(t, newUpsampler().Push(tone24k(f, 4800, 10000), false))
		body := out[2*upsampleTaps+400:] // without the transient start
		sig, img := level(body, f), level(body, 24000-f)
		if math.Abs(sig-10000) > 100 {
			t.Fatalf("%v Hz: amplitude %.0f, want 10000", f, sig)
		}
		if db := 20 * math.Log10(img/sig); db > -70 {
			t.Fatalf("%v Hz: image at %v Hz only %.1f dB below the tone", f, 24000-f, db)
		}
	}
}

// Frames of any slicing give the same sound as the whole stream: the filter state carries
// across frame boundaries. Each frame gives exactly four output samples per input sample, and the end of
// the stream returns the delay tail.
func TestUpsamplerFramesAreSeamless(t *testing.T) {
	data := tone24k(1234, 1000, 12000)
	whole := append([]int16(nil), newUpsampler().Push(data, true)...)
	if len(whole) != 4*(1000+upsampleTaps) {
		t.Fatalf("whole: %d samples", len(whole))
	}
	u := newUpsampler()
	var parts []int16
	for off, size := 0, 2; off < len(data); off, size = off+size, size*2+2 {
		end := min(off+size, len(data))
		got := u.Push(data[off:end], false)
		if len(got) != 2*(end-off) {
			t.Fatalf("frame of %d bytes gave %d samples", end-off, len(got))
		}
		parts = append(parts, got...)
	}
	parts = append(parts, u.Push(nil, true)...)
	if len(parts) != len(whole) {
		t.Fatalf("sliced: %d samples, whole %d", len(parts), len(whole))
	}
	for i := range whole {
		if parts[i] != whole[i] {
			t.Fatalf("mismatch at %d: %d ≠ %d", i, parts[i], whole[i])
		}
	}
	// After the end of a stream the history is empty: the next stream starts from silence.
	if next := u.Push(pcmle.Int16Bytes([]int16{0, 0}), false); next[0] != 0 || next[len(next)-1] != 0 {
		t.Fatalf("tail of the previous stream: %v", next)
	}
}

// A constant signal passes unchanged, full scale saturates instead of overflowing.
func TestUpsamplerLevels(t *testing.T) {
	for _, v := range []int16{1000, math.MaxInt16, math.MinInt16} {
		s := make([]int16, 200)
		for i := range s {
			s[i] = v
		}
		out := left(t, newUpsampler().Push(pcmle.Int16Bytes(s), false))
		for i, got := range out[2*(2*upsampleTaps):] {
			if got != float64(v) {
				t.Fatalf("%d: sample %d = %v", v, i, got)
			}
		}
	}
	// A jump from minimum to maximum: the filter ringing hits the scale instead of wrapping around.
	s := make([]int16, 200)
	for i := range s {
		s[i] = math.MinInt16
		if i >= 100 {
			s[i] = math.MaxInt16
		}
	}
	out := left(t, newUpsampler().Push(pcmle.Int16Bytes(s), false))
	for i := 2 * (upsampleTaps + 100); i < len(out); i++ {
		if out[i] < 0 {
			t.Fatalf("overflow after the jump at %d: %v", i, out[i])
		}
	}
}

// A speech frame (20 ms) does not allocate after the first one: each frame used to allocate two buffers.
func TestUpsamplerAllocs(t *testing.T) {
	u := newUpsampler()
	frame := tone24k(300, 480, 8000)
	u.Push(frame, false)
	if a := testing.AllocsPerRun(100, func() { u.Push(frame, false) }); a != 0 {
		t.Fatalf("%.1f allocations per frame", a)
	}
}
