// controller.go: what the display shows: the clock by default, on top of it the hub's commands
// (marquee, little animations, temperature, the agent's drawing) with a return timer, plus
// local timer (countdown) and stopwatch (count-up) modes. One tick drives
// everything: 400 ms, an animated drawing has its own pace. Frames are in frame.go.
//
// The controller keeps the state (timers, stopwatch) even where there is no display (Mini):
// the hub asks for the stopwatch there too, and the drawing loop simply does not start.
package clock

import (
	"context"
	"log/slog"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// displayTick is the frame period: a marquee reads well at ~2.5 frames per second,
// the clock needs one a minute, animations a bit livelier: one period for everything.
const displayTick = 400 * time.Millisecond

// minFramePeriod: drawing frames never go faster than this, whatever the hub sends: each frame means writes
// to sysfs over I2C, and the loop must not take a core of the weak speaker.
const minFramePeriod = 50 * time.Millisecond

// giveUpAfter is the number of write errors in a row after which the loop stops: the resource is gone
// for good, and log spam every 400 ms is not needed. A single error and life
// goes on with a re-Enable.
const giveUpAfter = 5

// flashFor is how long the zeros flash after a timer fires.
const flashFor = 6 * time.Second

// Screen is what the controller draws on (*Display; a fake in tests).
type Screen interface {
	Enable() error
	Off() error
	ShowLit(lit map[string]struct{}) error
	SetTime(hh, mm int) error
	SetBrightness(level float64)
}

// ControllerConfig holds the controller's dependencies.
type ControllerConfig struct {
	// Screen is the display; nil means there is none and Run returns right away.
	Screen Screen
	Log    *slog.Logger
	// Location is the clock's time zone: the speaker lives in UTC.
	Location *time.Location
	// Brightness starts auto brightness (leds.NewClockBrightness); nil means without it.
	Brightness func(ctx context.Context, set func(level float64))
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Controller is the display's state: clock mode, a hub command with a deadline,
// or a local timer/stopwatch. Methods are safe from any goroutine and on nil.
type Controller struct {
	screen     Screen
	log        *slog.Logger
	loc        *time.Location
	brightness func(ctx context.Context, set func(level float64))
	now        func() time.Time

	mu sync.Mutex
	// face is the correction of the clock face to the hub's time (hubtime.go); only the face:
	// timers, the stopwatch and command deadlines run on the station's own clock, as their
	// deadlines do.
	face   time.Duration
	over   *stationv1.DisplayShow // active hub command; nil = none
	frames []map[string]struct{}  // drawing frames of this command, parsed once
	until  time.Time              // when to go back to the clock
	idx    int                    // frame of the marquee/animation/drawing

	// kick wakes the loop: a drawing must appear together with the answer, not on the next tick.
	kick chan struct{}

	// local modes: while there is a hub command, it is on top
	timers    map[string]time.Time // deadlines of active timers (the nearest is on the display)
	stopwatch *time.Time           // stopwatch start; nil = not running
	flash     time.Time            // until when to flash 00:00
}

// NewController returns a controller with the dependencies cfg.
func NewController(cfg ControllerConfig) *Controller {
	c := &Controller{
		screen: cfg.Screen, log: cfg.Log, loc: cfg.Location, brightness: cfg.Brightness, now: cfg.Now,
		kick: make(chan struct{}, 1),
	}
	if c.log == nil {
		c.log = slog.Default()
	}
	if c.loc == nil {
		c.loc = time.Local
	}
	if c.now == nil {
		c.now = time.Now
	}
	return c
}

// SetLocation sets the clock face's time zone (the hub's, from Welcome); nil changes nothing.
func (c *Controller) SetLocation(loc *time.Location) {
	if c == nil || loc == nil {
		return
	}
	defer c.wake()
	c.mu.Lock()
	c.loc = loc
	c.mu.Unlock()
}

// SetFaceCorrection shifts the clock face by d: the station's clock is off from the hub's (HubTime).
func (c *Controller) SetFaceCorrection(d time.Duration) {
	if c == nil {
		return
	}
	c.mu.Lock()
	changed := c.face != d
	c.face = d
	c.mu.Unlock()
	if changed {
		c.wake()
	}
}

// HasScreen reports whether there is something to draw on.
func (c *Controller) HasScreen() bool { return c != nil && c.screen != nil }

// Run is the display loop until ctx is cancelled. Without a display it returns right away and silently: the Mini
// has none by design, there is nothing to warn about.
func (c *Controller) Run(ctx context.Context) {
	if !c.HasScreen() {
		return
	}
	if err := c.screen.Enable(); err != nil {
		c.log.Warn("display: GCR unavailable", "err", err)
	}
	if c.brightness != nil {
		c.brightness(ctx, c.screen.SetBrightness)
	}
	period := displayTick
	t := time.NewTicker(period)
	defer t.Stop()
	errs := 0
	for {
		var now time.Time
		select {
		case <-ctx.Done():
			_ = c.screen.Off()
			return
		case now = <-t.C:
		case <-c.kick:
			now = c.now()
		}
		if err := c.tick(now); err != nil {
			errs++
			if errs >= giveUpAfter {
				c.log.Warn("display unavailable, loop stopped", "err", err)
				return
			}
			c.log.Warn("display", "err", err)
			_ = c.screen.Enable()
			continue
		}
		errs = 0
		if p := c.period(); p != period {
			period = p
			t.Reset(p)
		}
	}
}

// Display is a hub command: show it and keep it until deadline.
func (c *Controller) Display(show *stationv1.DisplayShow) {
	if c == nil || show == nil {
		return
	}
	defer c.wake()
	c.mu.Lock()
	defer c.mu.Unlock()
	d := time.Duration(show.DurationMs) * time.Millisecond
	if show.Expire {
		// Only a drawing: the frame on the display may have changed (volume, weather), and the end of the drawing
		// does not turn off someone else's frame.
		if len(c.frames) > 0 {
			c.until = c.now().Add(d)
		}
		return
	}
	c.over = show
	c.frames = litFrames(show.Frames)
	c.idx = 0
	if d > 0 {
		c.until = c.now().Add(d)
	} else {
		c.until = time.Time{} // until the next command
	}
}

// Showing returns the active hub command (nil if none); for checks.
func (c *Controller) Showing() *stationv1.DisplayShow {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over
}

// wake means a frame is needed now. The loop may also have stopped (on a speaker without a display), so do not wait for it.
func (c *Controller) wake() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// StartTimer is a timer from the hub: a local countdown on the display.
func (c *Controller) StartTimer(id string, deadline time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timers == nil {
		c.timers = map[string]time.Time{}
	}
	c.timers[id] = deadline
}

// CancelTimer removes timers from the display (empty id = all).
func (c *Controller) CancelTimer(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" {
		c.timers = nil
		return
	}
	delete(c.timers, id)
}

// TimerFired: a timer fired: flash zeros for a few seconds.
// Alarms and reminders do not cover the clock: in the morning the clock matters.
func (c *Controller) TimerFired(kind string) {
	if c == nil || kind != "timer" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flash = c.now().Add(flashFor)
}

// StartStopwatch starts the stopwatch from zero, on the display until stopped.
func (c *Controller) StartStopwatch() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.stopwatch = &now
}

// StopStopwatch stops it; returns the elapsed time.
func (c *Controller) StopStopwatch() time.Duration {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopwatch == nil {
		return 0
	}
	d := c.now().Sub(*c.stopwatch)
	c.stopwatch = nil
	return d
}
