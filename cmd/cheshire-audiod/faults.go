// faults.go: component failures go up without a flood.
package main

import (
	"fmt"
	"sync"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
)

// faultEvery: at most one message about a component failure per this interval. A non-fatal
// failure (VQE, spotter, an extra model) repeats every tick, 31–62 a second, and
// clogged the queue to cheshired (128 slots for everything, including speech frames and SpeechEnded).
const faultEvery = 30 * time.Second

// faultLimiter sends the first failure of a component right away, then at most once per faultEvery, with the number
// suppressed. The zero value is ready to use.
type faultLimiter struct {
	mu   sync.Mutex
	last map[string]*faultWindow
}

type faultWindow struct {
	sentAt     time.Time
	suppressed int
}

// allow reports whether to send a failure now and how many of the same were suppressed since the last send.
func (l *faultLimiter) allow(component string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[string]*faultWindow{}
	}
	w := l.last[component]
	if w == nil {
		l.last[component] = &faultWindow{sentAt: now}
		return true, 0
	}
	if now.Sub(w.sentAt) < faultEvery {
		w.suppressed++
		return false, 0
	}
	n := w.suppressed
	w.sentAt, w.suppressed = now, 0
	return true, n
}

// fault is a component failure: each one goes to the telemetry counter, the hub gets the first and then
// whatever faultLimiter allows. A fatal one (audiod is about to exit) always goes out.
func (e *engine) fault(component string, err error, fatal bool) {
	e.stats.Fault(component)
	text := err.Error()
	if !fatal {
		ok, suppressed := e.faults.allow(component, e.clock())
		if !ok {
			return
		}
		if suppressed > 0 {
			text = fmt.Sprintf("%s (suppressed %d)", text, suppressed)
		}
	}
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Fault{Fault: &devicev1.Fault{
		Component: component, Error: text, Fatal: fatal,
	}}})
}
