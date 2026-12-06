package clock

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

func drawFrame(segments ...string) *stationv1.DisplayFrame {
	return &stationv1.DisplayFrame{Segments: segments}
}

func drawing(ms int32, frames ...*stationv1.DisplayFrame) *stationv1.DisplayShow {
	return &stationv1.DisplayShow{Frames: frames, FrameMs: 100, DurationMs: ms}
}

func lit(t *testing.T, c *Controller, now time.Time) map[string]struct{} {
	t.Helper()
	got, ok := c.overlay(now)
	if !ok {
		t.Fatal("no frame of the command, and there must be one")
	}
	return got
}

func hasOnly(t *testing.T, got map[string]struct{}, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("lit %v, want %v", got, want)
	}
	for _, seg := range want {
		if _, ok := got[seg]; !ok {
			t.Fatalf("lit %v, want %v", got, want)
		}
	}
}

func TestDrawingFramesGoRound(t *testing.T) {
	c := NewController(ControllerConfig{})
	now := time.Now()
	c.Display(drawing(60_000, drawFrame("a1", "b1"), drawFrame(), drawFrame("deg")))
	for range 2 {
		hasOnly(t, lit(t, c, now), "a1", "b1")
		hasOnly(t, lit(t, c, now)) // an empty frame turns everything off: that is how a drawing blinks
		hasOnly(t, lit(t, c, now), "deg")
	}
}

func TestDrawingEndsOnTime(t *testing.T) {
	c := NewController(ControllerConfig{})
	c.Display(drawing(1000, drawFrame("a1")))
	if _, ok := c.overlay(time.Now().Add(2 * time.Second)); ok {
		t.Fatal("the drawing outlived its deadline")
	}
	// And it does not come back: the command is removed, not just expired.
	if _, ok := c.overlay(time.Now()); ok {
		t.Fatal("after the deadline the display is empty, but the clock should be there")
	}
	if c.period() != displayTick {
		t.Fatalf("tick after the drawing %v", c.period())
	}
}

// The answer finished playing: the drawing goes off before its ceiling.
func TestExpireEndsDrawingEarly(t *testing.T) {
	c := NewController(ControllerConfig{})
	c.Display(drawing(60_000, drawFrame("a1")))
	c.Display(&stationv1.DisplayShow{Expire: true, DurationMs: 3000})
	if _, ok := c.overlay(time.Now().Add(time.Second)); !ok {
		t.Fatal("the drawing went off too early")
	}
	if _, ok := c.overlay(time.Now().Add(4 * time.Second)); ok {
		t.Fatal("the drawing did not go off")
	}
}

func TestExpireNowEndsDrawing(t *testing.T) {
	c := NewController(ControllerConfig{})
	c.Display(drawing(60_000, drawFrame("a1")))
	c.Display(&stationv1.DisplayShow{Expire: true})
	if _, ok := c.overlay(time.Now().Add(time.Millisecond)); ok {
		t.Fatal("the drawing did not go off right away")
	}
}

// The drawing was replaced by volume or temperature: its end must not turn off someone else's frame.
func TestExpireLeavesTextAlone(t *testing.T) {
	c := NewController(ControllerConfig{})
	c.Display(drawing(60_000, drawFrame("a1")))
	c.Display(&stationv1.DisplayShow{Text: "12", DurationMs: 15_000})
	c.Display(&stationv1.DisplayShow{Expire: true})
	if _, ok := c.overlay(time.Now().Add(5 * time.Second)); !ok {
		t.Fatal("the end of the drawing turned off the text")
	}
}

func TestPeriodFollowsAnimation(t *testing.T) {
	c := NewController(ControllerConfig{})
	if c.period() != displayTick {
		t.Fatalf("tick without a command %v", c.period())
	}
	c.Display(drawing(60_000, drawFrame("a1"))) // a single frame needs no changing
	if c.period() != displayTick {
		t.Fatalf("tick of a still drawing %v", c.period())
	}
	c.Display(drawing(60_000, drawFrame("a1"), drawFrame("b1")))
	if c.period() != 100*time.Millisecond {
		t.Fatalf("tick of an animation %v", c.period())
	}
	show := drawing(60_000, drawFrame("a1"), drawFrame("b1"))
	show.FrameMs = 1 // a broken command must not drive the loop to death
	c.Display(show)
	if c.period() != minFramePeriod {
		t.Fatalf("tick at FrameMs=1 %v", c.period())
	}
}

// A new command shows right away: it wakes the loop and does not block, even without a loop.
func TestDisplayWakesLoop(t *testing.T) {
	c := NewController(ControllerConfig{})
	c.Display(drawing(1000, drawFrame("a1")))
	c.Display(drawing(1000, drawFrame("b1"))) // the channel is full: the caller must go on
	select {
	case <-c.kick:
	default:
		t.Fatal("the loop was not woken")
	}
}

// fakeScreen is an in-memory display: the last frame and errors on demand.
type fakeScreen struct {
	mu      sync.Mutex
	lit     map[string]struct{}
	hh, mm  int
	clock   bool // the clock was shown last
	failing bool
	enables int
	off     bool
	shows   int
}

func (f *fakeScreen) Enable() error { f.mu.Lock(); f.enables++; f.mu.Unlock(); return nil }
func (f *fakeScreen) Off() error    { f.mu.Lock(); f.off = true; f.mu.Unlock(); return nil }
func (f *fakeScreen) ShowLit(lit map[string]struct{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shows++
	if f.failing {
		return errors.New("i2c")
	}
	f.lit, f.clock = lit, false
	return nil
}
func (f *fakeScreen) SetTime(hh, mm int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shows++
	if f.failing {
		return errors.New("i2c")
	}
	f.hh, f.mm, f.clock = hh, mm, true
	return nil
}
func (f *fakeScreen) SetBrightness(float64) {}

// Without a display (Mini) there is no loop, but timers and the stopwatch are still kept.
func TestRunWithoutScreenReturns(t *testing.T) {
	c := NewController(ControllerConfig{})
	done := make(chan struct{})
	go func() { c.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the loop without a display did not return")
	}
	if c.HasScreen() {
		t.Fatal("no display")
	}
	var nilCtl *Controller
	nilCtl.Display(&stationv1.DisplayShow{Text: "1"}) // a nil controller does not panic
	if nilCtl.StopStopwatch() != 0 || nilCtl.Showing() != nil {
		t.Fatal("nil controller")
	}
}

func TestClockShownInLocation(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	scr := &fakeScreen{}
	c := NewController(ControllerConfig{Screen: scr, Location: berlin})
	if err := c.tick(time.Date(2026, 11, 29, 6, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if !scr.clock || scr.hh != 7 || scr.mm != 5 {
		t.Fatalf("clock: %+v", scr)
	}
}

// Errors in a row mean the display is gone: the loop stops instead of spamming the log.
func TestRunGivesUpAfterErrors(t *testing.T) {
	scr := &fakeScreen{failing: true}
	c := NewController(ControllerConfig{Screen: scr, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	done := make(chan struct{})
	go func() { c.Run(context.Background()); close(done) }()
	for range giveUpAfter {
		c.wake()
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop")
	}
}

func TestRunTurnsOffOnShutdown(t *testing.T) {
	scr := &fakeScreen{}
	started := make(chan struct{})
	c := NewController(ControllerConfig{Screen: scr, Brightness: func(context.Context, func(float64)) { close(started) }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	<-started
	cancel()
	<-done
	if !scr.off || scr.enables == 0 {
		t.Fatalf("screen: %+v", scr)
	}
}

func TestStopwatchAndTimers(t *testing.T) {
	now := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	scr := &fakeScreen{}
	c := NewController(ControllerConfig{Screen: scr, Now: func() time.Time { return now }})

	c.StartTimer("a", now.Add(10*time.Minute))
	c.StartTimer("b", now.Add(90*time.Second))
	_ = c.tick(now)
	hasOnly(t, scr.lit, keys(StaticText("01:30"))...) // the nearest one
	c.CancelTimer("b")
	_ = c.tick(now)
	hasOnly(t, scr.lit, keys(StaticText("10:00"))...)
	c.CancelTimer("")
	_ = c.tick(now)
	if !scr.clock {
		t.Fatal("no timers means the clock")
	}

	c.StartStopwatch()
	now = now.Add(75 * time.Second)
	_ = c.tick(now)
	hasOnly(t, scr.lit, keys(StaticText("01:15"))...)
	if got := c.StopStopwatch(); got != 75*time.Second {
		t.Fatalf("stopwatch: %v", got)
	}
	if c.StopStopwatch() != 0 {
		t.Fatal("second stop")
	}
}

// A timer flashes zeros, an alarm does not cover the clock.
func TestTimerFiredFlashes(t *testing.T) {
	now := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	scr := &fakeScreen{}
	c := NewController(ControllerConfig{Screen: scr, Now: func() time.Time { return now }})
	c.TimerFired("alarm")
	_ = c.tick(now)
	if !scr.clock {
		t.Fatal("the alarm covered the clock")
	}
	c.TimerFired("timer")
	_ = c.tick(now) // even half-second: zeros
	hasOnly(t, scr.lit, keys(StaticText("00:00"))...)
	_ = c.tick(now.Add(flashFor + time.Second))
	if !scr.clock {
		t.Fatal("the flashing did not end")
	}
}

func TestMMSS(t *testing.T) {
	cases := map[time.Duration]string{
		-time.Second:                    "00:00",
		75 * time.Second:                "01:15",
		99*time.Minute + 59*time.Second: "99:59",
		2 * time.Hour:                   "02:00", // hour-long ones are hours:minutes, not "120:00"
		10*time.Hour + 30*time.Minute:   "10:30",
	}
	for d, want := range cases {
		if got := mmss(d); got != want {
			t.Errorf("mmss(%v) = %q, want %q", d, got, want)
		}
	}
}

func keys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
