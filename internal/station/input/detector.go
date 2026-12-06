package input

import "time"

// detectorState is the internal state of gestureDetector.
type detectorState int

const (
	detIdle    detectorState = iota // released, waiting for nothing
	detDown                         // pressed, waiting for the long threshold
	detPending                      // a short press was released, waiting for the double window
	detSecond                       // a second press while a press is pending (a double candidate)
	detLong                         // long already emitted, waiting for release
)

// gestureDetector recognises gestures from the presses and releases of one button.
//
// Semantics (pinned by tests):
//   - press is a short press; it is emitted NOT right away but when the
//     double-press window ends (a double cancels the pending press);
//   - long is a hold longer than long; it is emitted RIGHT AWAY when the threshold is crossed
//     (by a timer through Expire), without waiting for the release;
//   - double is two short presses where the second STARTED within double of
//     the first release; it is emitted on the second release, even if that one is released
//     after the window (as long as the hold is shorter than long);
//   - duplicate presses/releases (a missed event, bounce) are ignored.
//
// Moment of emission (the second argument of emit): press is the release of the first press,
// long is the moment the threshold is crossed (downAt+long), double is the second release.
//
// All methods are called from one goroutine (the device read loop),
// so no synchronisation is needed.
type gestureDetector struct {
	long      time.Duration // long press threshold
	double    time.Duration // double press window
	emit      func(Gesture, time.Time)
	state     detectorState
	downAt    time.Time // moment of the last press
	releaseAt time.Time // moment of the release of the pending press
}

// Feed feeds a press (down=true) or a release (down=false) of the button at moment t
// (the timestamp of the evdev event). Returns the moment the state changes
// without new events (the long threshold or the end of the double window), if there is one:
// the caller sets a timer for it and then calls Expire.
func (d *gestureDetector) Feed(down bool, t time.Time) (time.Time, bool) {
	if down {
		switch d.state {
		case detIdle:
			d.state = detDown
			d.downAt = t
			return t.Add(d.long), true
		case detDown, detSecond:
			// duplicate press: the button is already pressed (bounce, a lost release)
			return d.downAt.Add(d.long), true
		case detLong:
			// the hold is still not released after long was emitted
			return time.Time{}, false
		case detPending:
			if t.Sub(d.releaseAt) < d.double {
				// the second tap started within the window: a double candidate
				d.state = detSecond
				d.downAt = t
				return t.Add(d.long), true
			}
			// the window expired: the previous tap was a single press
			d.emit(GesturePress, d.releaseAt)
			d.state = detDown
			d.downAt = t
			return t.Add(d.long), true
		}
	}

	// Release.
	switch d.state {
	case detDown:
		if t.Sub(d.downAt) >= d.long {
			// a long press released before the timer fired: long is emitted anyway
			d.emit(GestureLong, d.downAt.Add(d.long))
			d.state = detIdle
			return time.Time{}, false
		}
		d.state = detPending
		d.releaseAt = t
		return t.Add(d.double), true
	case detSecond:
		if t.Sub(d.downAt) >= d.long {
			// the second press grew into a long one: long wins,
			// the pending press of the first is dropped
			d.emit(GestureLong, d.downAt.Add(d.long))
			d.state = detIdle
			return time.Time{}, false
		}
		d.emit(GestureDouble, t)
		d.state = detIdle
		return time.Time{}, false
	case detLong:
		// release after long was emitted: the next gesture starts with a new press
		d.state = detIdle
		return time.Time{}, false
	case detPending:
		// duplicate release
		return d.releaseAt.Add(d.double), true
	}
	// detIdle: a release without a press
	return time.Time{}, false
}

// Expire handles a timer firing at moment t (on the same clock
// as Feed): emits long when the threshold is crossed and press when the
// double-press window ends. Returns the next deadline, if any.
func (d *gestureDetector) Expire(t time.Time) (time.Time, bool) {
	switch d.state {
	case detDown, detSecond:
		dl := d.downAt.Add(d.long)
		if !t.Before(dl) {
			d.emit(GestureLong, dl)
			d.state = detLong
			return time.Time{}, false
		}
		return dl, true
	case detPending:
		dl := d.releaseAt.Add(d.double)
		if !t.Before(dl) {
			d.emit(GesturePress, d.releaseAt)
			d.state = detIdle
			return time.Time{}, false
		}
		return dl, true
	}
	return time.Time{}, false
}
