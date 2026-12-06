package alsa

import (
	"math"
	"testing"
)

func TestWideShift(t *testing.T) {
	for _, c := range []struct{ in, want int }{
		{0, 16}, {-3, 16}, {17, 16}, {16, 16}, {8, 8}, {1, 1},
	} {
		if got := wideShift(c.in); got != c.want {
			t.Errorf("wideShift(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

// The shift is arithmetic: negative samples stay negative, and a
// right-aligned 24-bit sample shifted >>8 lands on the honest int16 scale.
func TestNarrowWide(t *testing.T) {
	src := []int32{0x7fff0000, -0x80000000, 0x00123400, -256}
	dst := make([]int16, len(src)+1)
	dst[len(src)] = 42
	narrowWide(dst, src, 16)
	want := []int16{0x7fff, -0x8000, 0x0012, -1, 42}
	for i := range want {
		if dst[i] != want[i] {
			t.Errorf(">>16: dst[%d] = %d, want %d", i, dst[i], want[i])
		}
	}
	narrowWide(dst, []int32{0x007fff00, -0x00800000}, 8)
	if dst[0] != 0x7fff || dst[1] != -0x8000 {
		t.Errorf(">>8: %d %d, want 32767 -32768", dst[0], dst[1])
	}
}

// Channels are counted separately: DC goes into mean and stays out of the AC RMS.
func TestChannelStats(t *testing.T) {
	const ch, frames = 3, 1000
	samples := make([]int32, ch*frames)
	for i := 0; i < frames; i++ {
		samples[i*ch+0] = 500_000                                         // pure DC
		samples[i*ch+1] = int32(1000 * math.Sin(2*math.Pi*float64(i)/50)) // AC without DC
		sq := int32(100)
		if i%2 == 1 {
			sq = -100
		}
		samples[i*ch+2] = 900_000 + sq // ±100 square wave on top of DC
	}
	rms := make([]float64, ch)
	mean := make([]float64, ch)
	channelStats(samples, ch, rms, mean)

	check := func(name string, got, want, tol float64) {
		t.Helper()
		if math.Abs(got-want) > tol {
			t.Errorf("%s = %.3f, want %.3f ± %.3f", name, got, want, tol)
		}
	}
	check("mean[0]", mean[0], 500_000, 1e-6)
	check("rms[0]", rms[0], 0, 1e-3)
	check("mean[1]", mean[1], 0, 1)
	check("rms[1]", rms[1], 1000/math.Sqrt2, 1)
	check("mean[2]", mean[2], 900_000, 1e-6)
	check("rms[2]", rms[2], 100, 0.01)
}

// Empty and incomplete chunk: zeros and no NaN, the trailing frame fragment is not counted.
func TestChannelStatsEdges(t *testing.T) {
	rms := []float64{7, 7}
	mean := []float64{7, 7}
	channelStats(nil, 2, rms, mean)
	for k := range rms {
		if rms[k] != 0 || mean[k] != 0 {
			t.Errorf("empty input: rms[%d]=%v mean[%d]=%v, want zeros", k, rms[k], k, mean[k])
		}
	}
	channelStats([]int32{10, 20, 30}, 2, rms, mean) // one full frame + a fragment
	if mean[0] != 10 || mean[1] != 20 || rms[0] != 0 || rms[1] != 0 {
		t.Errorf("incomplete frame: mean=%v rms=%v, want [10 20] [0 0]", mean, rms)
	}
	// A large constant: rounding must not give NaN.
	channelStats([]int32{2_000_000_001, 2_000_000_001, 2_000_000_001, 2_000_000_001}, 2, rms, mean)
	for k := range rms {
		if math.IsNaN(rms[k]) {
			t.Errorf("rms[%d] = NaN on a constant signal", k)
		}
	}
}
