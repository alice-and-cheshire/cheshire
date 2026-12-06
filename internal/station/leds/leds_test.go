package leds

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// fakeFB is an in-memory framebuffer: copies every frame and counts them.
// err (if set) makes Write fail: checks that the renderer survives.
type fakeFB struct {
	mu     sync.Mutex
	frames [][]byte
	err    error
}

func (f *fakeFB) Write(frame []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.frames = append(f.frames, append([]byte(nil), frame...))
	return nil
}

func (f *fakeFB) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.frames)
}

func (f *fakeFB) snapshot() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.frames...)
}

func TestRGBComponents(t *testing.T) {
	c := RGB(0x123456)
	if c.R() != 0x12 || c.G() != 0x34 || c.B() != 0x56 {
		t.Fatalf("RGB(0x123456) = %#02x/%#02x/%#02x, want 12/34/56", c.R(), c.G(), c.B())
	}
}

func TestRGBScale(t *testing.T) {
	tests := []struct {
		c    RGB
		k    float64
		want RGB
	}{
		{0xFF00FF, 0.5, 0x800080},
		{0xFF1020, 0.5, 0x800810}, // 255→128, 16→8, 32→16
		{0x112233, 0, 0},
		{0x112233, -1, 0},
		{0x112233, 1, 0x112233},
		{0x112233, 2, 0x112233}, // clamped from above
	}
	for _, tc := range tests {
		if got := tc.c.Scale(tc.k); got != tc.want {
			t.Errorf("RGB(%#06x).Scale(%v) = %#06x, want %#06x", uint32(tc.c), tc.k, uint32(got), uint32(tc.want))
		}
	}
}

func TestRingShowBGR(t *testing.T) {
	fb := &fakeFB{}
	colors := make([]RGB, RingPixels)
	for i := range colors {
		colors[i] = RGB(uint32(i+1)<<16 | uint32(i+2)<<8 | uint32(i+3))
	}
	if err := NewRing(fb).Show(colors); err != nil {
		t.Fatalf("Show: %v", err)
	}
	if fb.count() != 1 {
		t.Fatalf("%d frames written, want 1", fb.count())
	}
	frame := fb.snapshot()[0]
	if len(frame) != RingFrameSize {
		t.Fatalf("frame length %d, want %d", len(frame), RingFrameSize)
	}
	for i, c := range colors {
		// fb takes the B,G,R order, hardware.md "LED"
		if frame[3*i+0] != c.B() || frame[3*i+1] != c.G() || frame[3*i+2] != c.R() {
			t.Fatalf("pixel %d: bytes %v, want B=%#02x G=%#02x R=%#02x",
				i, frame[3*i:3*i+3], c.B(), c.G(), c.R())
		}
	}
}

func TestLogoShowBGR(t *testing.T) {
	fb := &fakeFB{}
	colors := []RGB{0x030201, 0x060504, 0x090807, 0x0C0B0A, 0x0F0E0D, 0x121110}
	if err := NewLogo(fb).Show(colors); err != nil {
		t.Fatalf("Show: %v", err)
	}
	frame := fb.snapshot()[0]
	if len(frame) != LogoFrameSize {
		t.Fatalf("frame length %d, want %d", len(frame), LogoFrameSize)
	}
	for i, c := range colors {
		if frame[3*i+0] != c.B() || frame[3*i+1] != c.G() || frame[3*i+2] != c.R() {
			t.Fatalf("pixel %d: bytes %v, want B=%#02x G=%#02x R=%#02x",
				i, frame[3*i:3*i+3], c.B(), c.G(), c.R())
		}
	}
}

func TestShowLength(t *testing.T) {
	ring, logo := NewRing(&fakeFB{}), NewLogo(&fakeFB{})
	if err := ring.Show(make([]RGB, RingPixels-1)); err == nil {
		t.Error("23 colours must give an error")
	}
	if err := ring.Show(make([]RGB, RingPixels+1)); err == nil {
		t.Error("25 colours must give an error")
	}
	if err := logo.Show(make([]RGB, LogoPixels-1)); err == nil {
		t.Error("5 logo colours must give an error")
	}
}

func TestFileFramebufferRewritesFromStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ring")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fb, err := NewFileFramebuffer(path)
	if err != nil {
		t.Fatalf("NewFileFramebuffer: %v", err)
	}
	first := bytes.Repeat([]byte{0xAA}, RingFrameSize)
	second := bytes.Repeat([]byte{0xBB}, RingFrameSize)
	if err := fb.Write(first); err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if err := fb.Write(second); err != nil {
		t.Fatalf("second frame: %v", err)
	}
	// lseek(0): the second frame overwrites the first, the file does not grow
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != RingFrameSize || !bytes.Equal(data, second) {
		t.Fatalf("after two frames the file = %d B %v, want %d B %v", len(data), data, RingFrameSize, second)
	}
	if err := fb.(io.Closer).Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFileFramebufferBadPath(t *testing.T) {
	if _, err := NewFileFramebuffer(filepath.Join(t.TempDir(), "no such file")); err == nil {
		t.Error("opening a nonexistent fb must give an error")
	}
}
