package fbank

import (
	"math"
	"reflect"
	"testing"
	"time"
)

func rnntConfig() Config {
	return Config{
		SampleRate:  16000,
		FrameLength: 20 * time.Millisecond,
		FrameShift:  10 * time.Millisecond,
		NumBins:     80,
		Preemphasis: 0.97,
		Dither:      0.001,
		RemoveDC:    true,
		SnipEdges:   true,
	}
}

func mustNew(t *testing.T, cfg Config) *Computer {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	return c
}

func testSignal(n int) []int16 {
	pcm := make([]int16, n)
	for i := range pcm {
		v := 7000*math.Sin(2*math.Pi*440*float64(i)/16000) +
			1500*math.Sin(2*math.Pi*1700*float64(i)/16000)
		pcm[i] = int16(math.Round(v))
	}
	return pcm
}

func TestFrameGeometryTailAndReset(t *testing.T) {
	cfg := rnntConfig()
	cfg.Dither = 0
	c := mustNew(t, cfg)
	if c.frameSize != 320 || c.frameShift != 160 || c.fftSize != 512 {
		t.Fatalf("geometry = %d/%d/%d, want 320/160/512", c.frameSize, c.frameShift, c.fftSize)
	}

	pcm := testSignal(320)
	if got := c.PushPCM(pcm[:319]); len(got) != 0 {
		t.Fatalf("319 samples produced %d frames, want 0", len(got))
	}
	if got := c.PushPCM(pcm[319:]); len(got) != 1 {
		t.Fatalf("320th sample produced %d frames, want 1", len(got))
	}
	if got := c.PushPCM(testSignal(159)); len(got) != 0 {
		t.Fatalf("incomplete hop produced %d frames, want 0", len(got))
	}
	if got := c.PushPCM(testSignal(1)); len(got) != 1 {
		t.Fatalf("completed hop produced %d frames, want 1", len(got))
	}

	c.Reset()
	if got := c.PushPCM(pcm[:319]); len(got) != 0 {
		t.Fatalf("tail survived Reset: got %d frames", len(got))
	}
	if got := c.PushPCM(pcm[319:]); len(got) != 1 {
		t.Fatalf("first frame after Reset = %d, want 1", len(got))
	}
}

func TestPushPCMChunkingDoesNotChangeFrames(t *testing.T) {
	cfg := rnntConfig()
	pcm := testSignal(5000)
	whole := mustNew(t, cfg).PushPCM(pcm)
	chunkedComputer := mustNew(t, cfg)
	var chunked [][]float32
	for pos, size := 0, 1; pos < len(pcm); size = size%137 + 1 {
		end := min(pos+size, len(pcm))
		chunked = append(chunked, chunkedComputer.PushPCM(pcm[pos:end])...)
		pos = end
	}
	if !reflect.DeepEqual(chunked, whole) {
		t.Fatalf("chunked frames differ from one-shot: %d vs %d frames", len(chunked), len(whole))
	}
}

func TestRemoveDCBeforeWindow(t *testing.T) {
	cfg := rnntConfig()
	cfg.FrameLength = 4 * time.Millisecond
	cfg.FrameShift = 4 * time.Millisecond
	cfg.NumBins = 8
	cfg.Preemphasis = 0
	cfg.Dither = 0
	c := mustNew(t, cfg)
	pcm := make([]int16, c.frameSize)
	mean := 0.0
	for i := range pcm {
		pcm[i] = int16(i*7 - 200)
		mean += float64(pcm[i])
	}
	mean /= float64(len(pcm))
	c.prepareFrame(pcm)
	for i := range pcm {
		want := (float64(pcm[i]) - mean) * c.window[i]
		if math.Abs(c.re[i]-want) > 1e-10 {
			t.Fatalf("sample %d = %.12f, want %.12f", i, c.re[i], want)
		}
	}
}

func TestPreemphasisIncludingFirstSample(t *testing.T) {
	cfg := rnntConfig()
	cfg.FrameLength = time.Millisecond
	cfg.FrameShift = time.Millisecond
	cfg.NumBins = 4
	cfg.RemoveDC = false
	cfg.Dither = 0
	c := mustNew(t, cfg)
	pcm := make([]int16, c.frameSize)
	for i := range pcm {
		pcm[i] = int16(100 + 13*i)
	}
	c.prepareFrame(pcm)
	for i := range pcm {
		current := float64(pcm[i])
		previous := current
		if i > 0 {
			previous = float64(pcm[i-1])
		}
		want := (current - cfg.Preemphasis*previous) * c.window[i]
		if math.Abs(c.re[i]-want) > 1e-10 {
			t.Fatalf("sample %d = %.12f, want %.12f", i, c.re[i], want)
		}
	}
}

func TestOutputShapeFiniteAndModelGeometry(t *testing.T) {
	pcm := testSignal(16000)
	tests := []struct {
		name       string
		cfg        Config
		frameSize  int
		frameShift int
		fftSize    int
		wantFrames int
	}{
		{name: "RNNT", cfg: rnntConfig(), frameSize: 320, frameShift: 160, fftSize: 512, wantFrames: 99},
		{name: "ECAPA", cfg: func() Config {
			cfg := rnntConfig()
			cfg.FrameLength = 40 * time.Millisecond
			cfg.FrameShift = 24 * time.Millisecond
			return cfg
		}(), frameSize: 640, frameShift: 384, fftSize: 1024, wantFrames: 41},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := mustNew(t, tt.cfg)
			if c.frameSize != tt.frameSize || c.frameShift != tt.frameShift || c.fftSize != tt.fftSize {
				t.Fatalf("geometry = %d/%d/%d, want %d/%d/%d", c.frameSize, c.frameShift, c.fftSize, tt.frameSize, tt.frameShift, tt.fftSize)
			}
			frames := c.PushPCM(pcm)
			if len(frames) != tt.wantFrames {
				t.Fatalf("got %d frames, want %d", len(frames), tt.wantFrames)
			}
			for i, frame := range frames {
				if len(frame) != tt.cfg.NumBins {
					t.Fatalf("frame %d has %d bins, want %d", i, len(frame), tt.cfg.NumBins)
				}
				for j, value := range frame {
					if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
						t.Fatalf("frame %d bin %d is not finite: %v", i, j, value)
					}
				}
			}
		})
	}
}

func TestSilenceUsesFiniteLogFloor(t *testing.T) {
	cfg := rnntConfig()
	cfg.Dither = 0
	frames := mustNew(t, cfg).PushPCM(make([]int16, 320))
	if len(frames) != 1 {
		t.Fatalf("got %d frames, want 1", len(frames))
	}
	want := float32(math.Log(logEpsilon))
	for i, value := range frames[0] {
		if value != want {
			t.Fatalf("bin %d = %v, want log epsilon %v", i, value, want)
		}
	}
}

func TestDitherDeterministicAndResettable(t *testing.T) {
	cfg := rnntConfig()
	cfg.Dither = 0.01
	pcm := testSignal(2000)
	a := mustNew(t, cfg)
	b := mustNew(t, cfg)
	want := a.PushPCM(pcm)
	var got [][]float32
	for pos := 0; pos < len(pcm); {
		end := min(pos+73, len(pcm))
		got = append(got, b.PushPCM(pcm[pos:end])...)
		pos = end
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("two computers with deterministic dither produced different frames")
	}
	a.Reset()
	if got := a.PushPCM(pcm); !reflect.DeepEqual(got, want) {
		t.Fatal("Reset did not rewind the dither source")
	}
}

func TestCenteredModeUsesLeftReflection(t *testing.T) {
	cfg := Config{
		SampleRate:  1000,
		FrameLength: 8 * time.Millisecond,
		FrameShift:  4 * time.Millisecond,
		NumBins:     1,
		SnipEdges:   false,
	}
	centered := mustNew(t, cfg)
	if got := centered.PushPCM([]int16{0, 1, 2}); len(got) != 0 {
		t.Fatalf("incomplete centered frame produced %d frames", len(got))
	}
	got := centered.PushPCM([]int16{3})
	cfg.SnipEdges = true
	direct := mustNew(t, cfg)
	want := direct.PushPCM([]int16{3, 2, 1, 0, 0, 1, 2, 3})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("centered frame = %v, reflected reference = %v", got, want)
	}
}
