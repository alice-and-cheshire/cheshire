// hubtime.go: the station's clock against the hub's. The speaker has no battery-backed clock and
// nothing keeps its system time right (chrony is off by default and its pool is behind the
// router), while the spoken time («Алиса, время») is the hub's: the display could show another
// minute (issue #6). The hub's server_time in Welcome (and, from newer hubs, in every pulse) is
// the one source of truth: when the station's clock is off by more than ApplyAfter, the clock face
// shows the hub's time instead.
package clock

import (
	"log/slog"
	"sync"
	"time"
)

const (
	// ApplyAfter: a smaller difference is the network's delay or the station's own fine clock, and
	// the display keeps it; a larger one is a clock that is off, and the face follows the hub.
	ApplyAfter = 2 * time.Second
	// WarnAfter: the clock is that far off: a WARN goes to the log (and the hub's UI with it).
	WarnAfter = 30 * time.Second
	// warnEvery: the same skew is not reported on every pulse (30 s), once an hour is enough.
	warnEvery = time.Hour
)

// HubTime tracks the difference between the hub's clock and the station's. Safe from any goroutine.
type HubTime struct {
	log *slog.Logger
	now func() time.Time

	mu     sync.Mutex
	last   time.Time     // the last server_time seen: a repeat of it is a stale pulse, not a fresh reading
	offset time.Duration // hub minus station at the last fresh reading
	warned time.Time     // when the skew was last reported; zero means never
	warnAt time.Duration // the skew reported then
}

// NewHubTime returns a tracker; now nil means time.Now (the station's own clock).
func NewHubTime(log *slog.Logger, now func() time.Time) *HubTime {
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	return &HubTime{log: log, now: now}
}

// Observe takes the hub's server_time of a Welcome and returns the correction for the clock face
// (0 means the station's own clock is right) and whether this reading counted. A zero time or the
// same value as before (an older hub repeats its connect-time Welcome as the pulse, so its time
// is stale) changes nothing.
func (h *HubTime) Observe(server time.Time) (time.Duration, bool) {
	if h == nil || server.IsZero() {
		return 0, false
	}
	local := h.now()
	h.mu.Lock()
	if server.Equal(h.last) {
		corr := h.correctionLocked()
		h.mu.Unlock()
		return corr, false
	}
	h.last = server
	h.offset = server.Sub(local)
	corr := h.correctionLocked()
	warn := h.shouldWarnLocked(local)
	offset := h.offset
	h.mu.Unlock()
	if warn {
		h.log.Warn("station clock differs from the hub's: the clock display follows the hub",
			"offset", offset.Round(time.Second).String(), "station", local.UTC().Format(time.RFC3339),
			"hub", server.UTC().Format(time.RFC3339))
	}
	return corr, true
}

// Correction is the current correction for the clock face.
func (h *HubTime) Correction() time.Duration {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.correctionLocked()
}

func (h *HubTime) correctionLocked() time.Duration {
	if h.offset.Abs() > ApplyAfter {
		return h.offset
	}
	return 0
}

// shouldWarnLocked: the skew is above WarnAfter and either new, changed by another WarnAfter, or
// last reported over warnEvery ago.
func (h *HubTime) shouldWarnLocked(now time.Time) bool {
	if h.offset.Abs() <= WarnAfter {
		h.warned, h.warnAt = time.Time{}, 0 // back in line: the next skew is reported at once
		return false
	}
	if !h.warned.IsZero() && now.Sub(h.warned) < warnEvery && (h.offset-h.warnAt).Abs() <= WarnAfter {
		return false
	}
	h.warned, h.warnAt = now, h.offset
	return true
}
