package dsp

import (
	"math"
	"testing"
)

// Deinterleave must work on the stock layouts of both platforms:
// cucumber 8 channels (4+4) and yandexmini 6 (4+2); extra channels are dropped.
func TestDeinterleaveLayouts(t *testing.T) {
	for _, tc := range []struct {
		capChans, micsN, spkN int
	}{
		{8, 4, 4}, // cucumber
		{6, 4, 2}, // yandexmini
		{8, 4, 2}, // Mini: capture 8, VQE 4+2
	} {
		frames := 3
		raw := make([]int16, frames*tc.capChans)
		for i := range raw {
			raw[i] = int16(1000 + i) // distinct values per channel
		}
		mics := make([]float32, frames*tc.micsN)
		spk := make([]float32, frames*tc.spkN)
		Deinterleave(raw, mics, spk, tc.micsN, tc.spkN, tc.capChans)

		for s := 0; s < frames; s++ {
			for c := 0; c < tc.micsN; c++ {
				want := float32(raw[s*tc.capChans+c]) / 32768.0
				if mics[s*tc.micsN+c] != want {
					t.Fatalf("cap=%d m=%d s=%d: mic[%d] = %v, want %v",
						tc.capChans, tc.micsN, s, c, mics[s*tc.micsN+c], want)
				}
			}
			for c := 0; c < tc.spkN; c++ {
				// the reference is the LAST spkN channels
				want := float32(raw[s*tc.capChans+tc.capChans-tc.spkN+c]) / 32768.0
				if spk[s*tc.spkN+c] != want {
					t.Fatalf("cap=%d s=%d: spk[%d] = %v, want %v",
						tc.capChans, s, c, spk[s*tc.spkN+c], want)
				}
			}
		}
	}
}

// DCBlock must remove a constant offset without touching speech.
func TestDCBlock(t *testing.T) {
	const ch, n = 2, 1600 // 100 ms @16 kHz
	pcm := make([]float32, ch*n)
	for i := 0; i < n; i++ {
		v := 0.14 + 0.01*float64(i%80)/80 // DC + slow drift
		for k := 0; k < ch; k++ {
			pcm[i*ch+k] = float32(v)
		}
	}
	mean := make([]float64, ch)
	DCBlock(pcm, mean) // warm-up: the EMA converges (~0.1 s)
	DCBlock(pcm, mean)
	var sum float64
	for _, v := range pcm {
		sum += float64(v)
	}
	if avg := sum / float64(len(pcm)); avg > 0.005 {
		t.Fatalf("DC not removed: mean %v", avg)
	}
	DCBlock(pcm, nil) // no channels, no panic
}

func TestClampAndConvert(t *testing.T) {
	if Clamp16(2) != 32767 || Clamp16(-2) != -32768 || Clamp16(0.5) != 16383 {
		t.Fatalf("Clamp16: %d %d %d", Clamp16(2), Clamp16(-2), Clamp16(0.5))
	}
	buf := make([]int16, 0, 1)
	got := ToInt16(buf, []float32{0, 1, -1})
	if len(got) != 3 || got[1] != 32767 || got[2] != -32767 {
		t.Fatalf("ToInt16 = %v", got)
	}
	again := ToInt16(got, []float32{0.5})
	if len(again) != 1 || &again[0] != &got[0] {
		t.Fatal("ToInt16 did not reuse the buffer")
	}
}

func TestInterleave(t *testing.T) {
	feed := make([]int16, 6)
	got, ok := Interleave([][]float32{{0.5, 0.5}, {-0.5, -0.5}, {0, 1}}, feed)
	if !ok || len(got) != 6 || got[0] != 16383 || got[1] != -16383 || got[5] != 32767 {
		t.Fatalf("Interleave = %v %v", got, ok)
	}
	for name, outs := range map[string][][]float32{
		"empty":          nil,
		"zero channel":   {{}, {}},
		"unequal length": {{1, 2}, {1}},
		"small buffer":   {{1, 2, 3, 4}, {1, 2, 3, 4}},
	} {
		if _, ok := Interleave(outs, feed); ok {
			t.Errorf("%s: want a refusal", name)
		}
	}
	two := Interleave2(nil, []float32{0.5, 1}, []float32{-0.5, 0})
	if len(two) != 4 || two[0] != 16383 || two[1] != -16383 || two[2] != 32767 {
		t.Fatalf("Interleave2 = %v", two)
	}
	if len(Interleave2(two, []float32{1}, nil)) != 0 {
		t.Fatal("Interleave2 of unequal length must be empty")
	}
}

func TestGainCopiesAndKeepsSource(t *testing.T) {
	src := []float32{0.01, -0.02}
	got := Gain(nil, src, 5)
	if math.Abs(float64(got[0]-0.05)) > 1e-6 || math.Abs(float64(got[1]+0.1)) > 1e-6 {
		t.Fatalf("Gain = %v", got)
	}
	if src[0] != 0.01 {
		t.Fatal("Gain changed the VQE buffer")
	}
}

func TestRMS16(t *testing.T) {
	if RMS16(nil) != 0 {
		t.Fatal("RMS of empty")
	}
	p := []float32{0.5, -0.5, 0.5, -0.5}
	if got := RMS16(p); math.Abs(got-16383.5) > 0.01 {
		t.Fatalf("RMS16 = %v", got)
	}
}
