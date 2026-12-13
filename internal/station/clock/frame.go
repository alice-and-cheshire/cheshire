// frame.go: which frame the controller draws now: the hub's command over everything, then
// the flashing of a fired timer, the stopwatch, the nearest timer, the clock.
package clock

import (
	"fmt"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// tick draws one frame: hub command → timer/stopwatch → clock.
func (c *Controller) tick(now time.Time) error {
	if lit, ok := c.overlay(now); ok {
		return c.screen.ShowLit(lit)
	}
	return c.localFrame(now)
}

// overlay is the frame of the hub's command; false if there is no command or its time is up.
func (c *Controller) overlay(now time.Time) (map[string]struct{}, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	over := c.over
	if over == nil {
		return nil, false
	}
	if !c.until.IsZero() && now.After(c.until) {
		c.over, c.frames, c.until, c.idx = nil, nil, time.Time{}, 0
		return nil, false
	}
	idx := c.idx

	// The command's frame: a marquee scrolls, static text stands; an animation
	// (if any) spins on top and does not get in the way of the digits.
	var lit map[string]struct{}
	if over.Scroll {
		frames := Marquee(over.Text)
		if len(frames) > 0 {
			lit = frames[idx%len(frames)].Lit()
			c.idx = (idx + 1) % len(frames)
		}
	} else if over.Text != "" {
		lit = StaticText(over.Text)
	}
	if anim, ok := Anims[strings.ToLower(strings.TrimSpace(over.Animation))]; ok {
		lit = mergeLit(lit, anim[idx%len(anim)])
		c.idx = (idx + 1) % len(anim)
	}
	if n := len(c.frames); n > 0 {
		lit = mergeLit(lit, c.frames[idx%n])
		c.idx = (idx + 1) % n
	}
	if lit == nil {
		lit = map[string]struct{}{}
	}
	return lit, true
}

// mergeLit makes a frame from two sets of segments.
func mergeLit(a, b map[string]struct{}) map[string]struct{} {
	merged := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		merged[k] = struct{}{}
	}
	for k := range b {
		merged[k] = struct{}{}
	}
	return merged
}

// period is the loop's tick. Fast only for a drawing that has something to change: the clock does not need it.
func (c *Controller) period() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.over == nil || len(c.frames) < 2 || c.over.FrameMs <= 0 {
		return displayTick
	}
	return max(time.Duration(c.over.FrameMs)*time.Millisecond, minFramePeriod)
}

// localFrame is a frame without a hub command: flashing after a firing,
// the stopwatch, the nearest timer or the clock.
func (c *Controller) localFrame(now time.Time) error {
	c.mu.Lock()
	sw := c.stopwatch
	flashUntil := c.flash
	face, loc := c.face, c.loc
	var nearest time.Time
	for _, deadline := range c.timers {
		if nearest.IsZero() || deadline.Before(nearest) {
			nearest = deadline
		}
	}
	c.mu.Unlock()

	// flashing 00:00 after a firing: half a second on, half a second off
	if !flashUntil.IsZero() {
		if now.After(flashUntil) {
			c.mu.Lock()
			c.flash = time.Time{}
			c.mu.Unlock()
		} else {
			if (now.UnixNano()/int64(time.Second/2))%2 == 0 {
				return c.screen.ShowLit(StaticText("00:00"))
			}
			return c.screen.ShowLit(StaticText(""))
		}
	}
	if sw != nil {
		return c.screen.ShowLit(StaticText(mmss(now.Sub(*sw))))
	}
	if !nearest.IsZero() {
		return c.screen.ShowLit(StaticText(mmss(nearest.Sub(now))))
	}
	local := now.Add(face).In(loc)
	// Hours and minutes, the seconds cut off: the hub speaks the time the same way (spokenTime).
	return c.screen.SetTime(local.Hour(), local.Minute())
}

// mmss formats a duration as "MM:SS" (above 99:59 as hours-minutes "HH:MM").
func mmss(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	switch {
	case total < 100*60: // up to 99:59 it is minutes:seconds (the threshold used to be 100 hours, and a two-hour timer showed "120:00")
		return fmt.Sprintf("%02d:%02d", total/60, total%60)
	default: // hour-long timers are hours:minutes
		return fmt.Sprintf("%02d:%02d", total/3600, (total/60)%60)
	}
}

// litFrames returns the drawing's frames as sets of segments: the tick takes a ready frame 20 times a second.
func litFrames(frames []*stationv1.DisplayFrame) []map[string]struct{} {
	out := make([]map[string]struct{}, 0, len(frames))
	for _, f := range frames {
		lit := make(map[string]struct{}, len(f.GetSegments()))
		for _, seg := range f.GetSegments() {
			lit[seg] = struct{}{}
		}
		out = append(out, lit)
	}
	return out
}
