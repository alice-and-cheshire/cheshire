// Package clock is the segment clock display of the Station Midi: 4 digits,
// a colon, the middle cell, dots by the digits and a degree sign. The segments are spread
// over two Awinic chips, aw21036 (i2c 3-0037, digits 1–3) and aw2101x
// (i2c 3-0021, digit 4, deg); the kernel drivers export each
// segment as a separate sysfs class cucumber:white:clock-<name>, and we
// write brightness to the same place as the stock maind.
//
// A quirk found by reverse engineering (2026-10-25): after boot the
// aw21036 chip sits at GCR=0xA1 and does not light at any PWM; the working
// mode is 0xB1 (an unknown power bit, contrary to the datasheet of the Arduino
// libraries, where GCR is described as 0xA1). The device's enable attribute
// takes the GCR value directly, and Enable() pokes it.
package clock

import (
	"errors"
	"os"
	"strconv"
	"sync"

	"github.com/alice-and-cheshire/cheshire/internal/displayspec"
)

// sysfs paths on the speaker; kept in constants so tests can replace them.
const (
	// DefaultLeds is the root of the sysfs LED classes.
	DefaultLeds = "/sys/class/leds"

	// DefaultEnable is the enable attribute of the aw21036 controller (i2c 3-0037):
	// the driver treats the value as the GCR register (see the package
	// comment). 0xB1 → decimal 177.
	DefaultEnable = "/sys/bus/i2c/devices/3-0037/enable"

	// EnableGCR is the working GCR of the aw21036.
	EnableGCR = 0xB1

	// DefaultMaxPWM is a segment's brightness at level 1.0. Picked for comfort
	// on the speaker; auto brightness raises it by day and lowers it at night.
	DefaultMaxPWM = 120

	labelPrefix = "cucumber:white:clock-"
)

// ErrBadText: the text does not fit a frame (an unknown glyph,
// ':' not between the second and third digit).
var ErrBadText = errors.New("clock: text does not fit a frame")

// writeFile writes a value to a file; its own signature instead of wrappers
// over os, so tests replace one function.
type writeFile func(path, value string) error

// Display is the segment display. It keeps the last written frame and
// writes only the segments that changed: sysfs LEDs have no atomic
// batch write, and a minute change touches 3–5 of 45 segments,
// so the diff saves the whole frame from flickering.
type Display struct {
	leds   string // root of /sys/class/leds
	enable string // GCR attribute of the aw21036
	max    byte   // PWM at level 1.0

	mu    sync.Mutex // the display loop and auto brightness live in different goroutines
	level float64
	lit   map[string]struct{} // segments of the current frame
	last  map[string]byte     // last written frame (nil = unknown)
	write writeFile
}

// New returns a display with the speaker's paths.
func New() *Display {
	return newDisplay(DefaultLeds, DefaultEnable, func(path, value string) error {
		return os.WriteFile(path, []byte(value), 0)
	})
}

// Present reports whether this speaker has the display. The Mini has none, and the firmware is the same.
func Present() bool {
	_, err := os.Stat(DefaultLeds + "/" + labelPrefix + "a1")
	return err == nil
}

// newDisplay is the factory for tests: custom paths and writer.
func newDisplay(leds, enable string, w writeFile) *Display {
	return &Display{
		leds:   leds,
		enable: enable,
		max:    DefaultMaxPWM,
		level:  1,   // full brightness until the first SetBrightness
		last:   nil, // unknown: the first frame is written whole
		write:  w,
	}
}

// Enable puts the aw21036 into the working GCR (0xB1). Idempotent; call it
// at start and on render errors: rebinding the driver returns
// the chip to the sleeping 0xA1.
func (d *Display) Enable() error {
	return d.write(d.enable, strconv.Itoa(EnableGCR))
}

// SetTime shows the time always as four digits and a colon, with a leading zero: "09:41".
func (d *Display) SetTime(hh, mm int) error {
	if hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return ErrBadText
	}
	return d.SetText(pad2(hh) + ":" + pad2(mm))
}

// SetText shows a frame for the text "12:34" / "9 41" / "----" (digits, ':',
// '-', ' '). Turns off the segments not in the frame, including the dots
// and the middle cell after writes by others.
func (d *Display) SetText(text string) error {
	lit, err := litFor(text)
	if err != nil {
		return err
	}
	return d.show(lit)
}

// Off turns off all segments, including the middle cell and the dots.
func (d *Display) Off() error {
	return d.show(map[string]struct{}{})
}

// show renders a full frame from a set of lit segments: the whole frame is built
// first, then the diff against the last written one. The first frame (no cache)
// is written whole: that is how the display is taken back after writes by others
// (our own experiments on the speaker).
func (d *Display) show(lit map[string]struct{}) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.showLocked(lit)
}

func (d *Display) showLocked(lit map[string]struct{}) error {
	pwm := d.pwm()
	frame := make(map[string]byte, 45)
	for _, label := range displayspec.Segments() {
		if _, ok := lit[label]; ok {
			frame[label] = pwm
		}
	}
	dirty := make([]string, 0, len(frame))
	for _, label := range displayspec.Segments() {
		if d.last == nil || d.last[label] != frame[label] {
			dirty = append(dirty, label)
		}
	}
	var firstErr error
	for _, label := range dirty {
		if err := d.write(d.path(label), strconv.Itoa(int(frame[label]))); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		d.last = nil // something was not written: the next frame goes whole
		return firstErr
	}
	if len(dirty) > 0 {
		d.last = frame
	}
	d.lit = lit
	return nil
}

// SetBrightness sets a 0..1 multiplier (auto brightness from the light sensor).
// Redraws the frame right away: otherwise a brightness change would wait a minute. Called from its own goroutine while
// the display loop draws frames, and often during a smooth change. Only new
// PWM values go to sysfs, so nothing extra gets written.
func (d *Display) SetBrightness(level float64) {
	if level < 0 {
		level = 0
	}
	if level > 1 {
		level = 1
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if level == d.level {
		return
	}
	d.level = level
	_ = d.showLocked(d.lit) // the previous frame is reproduced from d.lit
}

// pwm is the current segment brightness in units of 0..255.
func (d *Display) pwm() byte {
	return byte(int(float64(d.max)*d.level) & 0xFF)
}

// path is the sysfs brightness file of a segment.
func (d *Display) path(label string) string {
	return d.leds + "/" + labelPrefix + label + "/brightness"
}

// pad2 is the zero-padded format of minutes and hours.
func pad2(v int) string {
	if v < 10 {
		return "0" + strconv.Itoa(v)
	}
	return strconv.Itoa(v)
}
