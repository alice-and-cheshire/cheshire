package leds

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// staticScene is a frame of one colour, endless.
type staticScene struct{ base RGB }

func (s staticScene) Frame(time.Duration) ([]RGB, bool) { return fill(s.base, 1), false }

// onceScene is red, after dur it returns a blue frame and done (checks
// that the renderer keeps the last frame and stops calling Frame).
type onceScene struct {
	dur   time.Duration
	calls atomic.Int32
}

func (s *onceScene) Frame(t time.Duration) ([]RGB, bool) {
	s.calls.Add(1)
	if t < s.dur {
		return fill(Red, 1), false
	}
	return fill(RGB(0x0000FF), 1), true
}

// frameOf returns the reference fb frame bytes for colours.
func frameOf(colors []RGB) []byte {
	f := make([]byte, len(colors)*BytesPerPixel)
	encodeBGR(colors, f)
	return f
}

func startRenderer(t *testing.T, fb *fakeFB, fps int) *Renderer {
	t.Helper()
	r := NewRenderer(NewRing(fb), fps)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return r
}

func waitForFrame(t *testing.T, fb *fakeFB, want []byte, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, f := range fb.snapshot() {
			if bytes.Equal(f, want) {
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a frame: %s (%d frames written)", what, fb.count())
}

func TestNewRendererDefaults(t *testing.T) {
	if got := NewRenderer(nil, 0).fps; got != DefaultFPS {
		t.Errorf("fps<=0 must turn into %d, got %d", DefaultFPS, got)
	}
}

func TestRendererRuns(t *testing.T) {
	fb := &fakeFB{}
	r := startRenderer(t, fb, 200)
	r.SetScene(NewOffScene())
	time.Sleep(300 * time.Millisecond)
	if n := fb.count(); n < 20 {
		t.Errorf("%d frames written in 300 ms at 200 fps, want ≥ 20", n)
	}
	black := make([]byte, RingFrameSize)
	for _, f := range fb.snapshot() {
		if !bytes.Equal(f, black) {
			t.Fatalf("Off must write only darkness, got %v", f)
		}
	}
}

func TestRendererSceneSwitchAndBrightness(t *testing.T) {
	fb := &fakeFB{}
	r := startRenderer(t, fb, 200)
	base := RGB(0xFF1020)

	r.SetScene(staticScene{base})
	waitForFrame(t, fb, frameOf(fill(base, 1)), "full colour after SetScene")

	r.SetBrightness(0.5)
	waitForFrame(t, fb, frameOf(fill(base, 0.5)), "half brightness")

	// out-of-range brightness is clamped
	r.SetBrightness(2)
	waitForFrame(t, fb, frameOf(fill(base, 1)), "brightness clamped from above")
	r.SetBrightness(-0.5)
	waitForFrame(t, fb, make([]byte, RingFrameSize), "brightness clamped from below (darkness)")
}

func TestRendererDoneHoldsLastFrame(t *testing.T) {
	fb := &fakeFB{}
	r := startRenderer(t, fb, 100)
	s := &onceScene{dur: 150 * time.Millisecond}
	r.SetScene(s)
	blue := frameOf(fill(RGB(0x0000FF), 1))
	waitForFrame(t, fb, blue, "the scene's last frame (done)")

	// after done the renderer keeps the frame and does not call Frame
	calls := s.calls.Load()
	time.Sleep(150 * time.Millisecond)
	if got := s.calls.Load(); got != calls {
		t.Errorf("after done the renderer kept calling Frame: %d → %d", calls, got)
	}
	frames := fb.snapshot()
	if last := frames[len(frames)-1]; !bytes.Equal(last, blue) {
		t.Errorf("last frame after done: %v, want blue", last)
	}

	// a scene change revives the renderer
	r.SetScene(staticScene{RGB(0x00FF00)})
	waitForFrame(t, fb, frameOf(fill(RGB(0x00FF00), 1)), "new scene after done")
}

func TestRendererStartErrors(t *testing.T) {
	r := startRenderer(t, &fakeFB{}, 50)
	if err := r.Start(context.Background()); err == nil {
		t.Error("a second Start must return an error")
	}
	if err := NewRenderer(nil, DefaultFPS).Start(context.Background()); err == nil {
		t.Error("Start without a ring must return an error")
	}
}

func TestRendererWriteError(t *testing.T) {
	fb := &fakeFB{err: errors.New("fb unavailable")}
	r := startRenderer(t, fb, 200)
	r.SetScene(staticScene{Red})
	time.Sleep(100 * time.Millisecond) // the renderer is alive, frames fail
	if n := fb.count(); n != 0 {
		t.Errorf("on a Write error frames must not be counted, %d written", n)
	}
}
