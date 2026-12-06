package input

import (
	"io"
	"time"
)

// Option configures a Manager (see NewManager). The internal mutable
// part lives in mconfig so the test option withOpenDev does not
// show up in public signatures.
type Option func(*mconfig)

// mconfig holds the fields that options set.
type mconfig struct {
	eventSize int
	long      time.Duration
	double    time.Duration
	logf      func(string, ...any)
	open      func(string) (io.ReadCloser, error)
}

// WithLongPressThreshold sets the long press threshold
// (DefaultLongPressThreshold by default). A non-positive value is ignored.
func WithLongPressThreshold(d time.Duration) Option {
	return func(c *mconfig) {
		if d > 0 {
			c.long = d
		}
	}
}

// WithDoublePressWindow sets the double press window
// (DefaultDoublePressWindow by default). A non-positive value is ignored.
func WithDoublePressWindow(d time.Duration) Option {
	return func(c *mconfig) {
		if d > 0 {
			c.double = d
		}
	}
}

// WithEventSize sets the input_event record size in bytes: 16 (armhf,
// the speaker), 24 (64-bit) or 0 to pick by GOARCH (arm/386 → 16).
// Checked in Start.
func WithEventSize(n int) Option {
	return func(c *mconfig) {
		c.eventSize = n
	}
}

// WithLogger sets the logging function (diagnostics of opening and
// reading devices).
func WithLogger(fn func(format string, args ...any)) Option {
	return func(c *mconfig) {
		if fn != nil {
			c.logf = fn
		}
	}
}

// withOpenDev replaces the device factory, only for this package's tests
// (fake devices instead of /dev/input/eventN).
func withOpenDev(fn func(path string) (io.ReadCloser, error)) Option {
	return func(c *mconfig) {
		c.open = fn
	}
}
