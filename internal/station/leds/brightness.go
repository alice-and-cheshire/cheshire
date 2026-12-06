package leds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Auto brightness: the LTR-308 returns raw IIO ticks, thousands by day and
// tens at night (hardware.md "Sensors and input"), two orders of magnitude apart, so
// the curve is logarithmic. The values were picked from observations; calibrate
// on the speaker by editing one block of constants.
const (
	// DefaultSensorPath is the LTR-308 on cucumber (iio:device1 per the phase 0
	// checklist); the device index may shift, better pass the path.
	DefaultSensorPath = "/sys/bus/iio/devices/iio:device1/in_intensity_raw"

	sensorPeriod  = 500 * time.Millisecond // sysfs polling interval
	emaAlpha      = 0.35                   // weight of a fresh sample: response ~2–3 s
	sensorRawMax  = 10000                  // the curve's daytime "ceiling", raw ticks
	minBrightness = 0.12                   // multiplier in complete darkness
	emitDeadband  = 0.05                   // target hysteresis: below it we do not twitch

	// Smooth change: the level does not jump to a new target but walks towards it in small steps. The speed is in the
	// logarithm of the level, because the eye perceives ratios: the digits' full swing, from the night level
	// to one (20 times), takes 3 s, and steps in the dark do not look larger than in the light.
	fadeTick = 50 * time.Millisecond
	fadeRate = 1.0 // per second
)

// The clock digits shine into the room all night, and the common curve is too bright for them: on the Midi on 2026-11-06, with
// the light off, the sensor gave 9 (about 3 lux) and the digits were lit at PWM 41 of 255. So in a dark
// room they have their own level, and the common curve starts where the light is already on.
const (
	clockDarkRaw    = 15   // at or below: the room light is off (about 6 lux on this speaker)
	clockLitRaw     = 40   // at or above: the room is lit, the common curve applies (about 19 lux)
	clockNightLevel = 0.05 // at clock.DefaultMaxPWM this is PWM 6: readable in the dark and not disturbing
)

// sensorOpenFunc opens the sensor for every read: sysfs IIO returns
// a fresh value only to a freshly opened file, it cannot be
// kept open.
type sensorOpenFunc func() (io.Reader, error)

// AutoBrightness drives the renderer's brightness from the light sensor:
// once per interval it reads a raw sample, smooths it with an EMA and turns it
// into a 0..1 multiplier (it belongs in Renderer.SetBrightness). The callback
// is called only when the level moved more than the dead band,
// otherwise the ring would flicker on every measurement.
type AutoBrightness struct {
	open sensorOpenFunc

	// Calibration (the constants above by default); the fields are open to the package's code
	// and tests, to tune the curve without new constructors.
	interval time.Duration // polling interval
	alpha    float64       // weight of a fresh sample in the EMA
	rawMax   float64       // raw level that corresponds to 100% brightness
	minLevel float64       // multiplier in complete darkness
	deadband float64       // target hysteresis
	// curve replaces the common curve (NewClockBrightness); nil means the common one.
	curve func(raw float64) float64
	// fadeEvery and fadeStep make the change smooth: each step changes the level by at most a factor of fadeStep.
	fadeEvery time.Duration
	fadeStep  float64

	// OnTarget, if set before Start, learns of a new target and of the sensor reading that led to it.
	// For the log: onChange is called on every step of the smooth change.
	OnTarget func(level, raw float64)

	started atomic.Bool
}

// NewAutoBrightness returns a light grabber for the path to a sysfs file
// (DefaultSensorPath on the speaker). Tests and other sources use
// newAutoBrightness with an io.Reader factory.
func NewAutoBrightness(sensorPath string) *AutoBrightness {
	return newAutoBrightness(func() (io.Reader, error) {
		return os.Open(sensorPath)
	})
}

// NewClockBrightness is the brightness of the clock digits: the same sensor, but in a dark room the digits almost go out.
// Between a dark and a lit room the level moves smoothly, so there is no threshold at which the display would
// blink when the light wavers.
func NewClockBrightness(sensorPath string) *AutoBrightness {
	a := NewAutoBrightness(sensorPath)
	a.curve = a.clockLevel
	return a
}

func (a *AutoBrightness) clockLevel(raw float64) float64 {
	switch {
	case raw <= clockDarkRaw:
		return clockNightLevel
	case raw >= clockLitRaw:
		return a.baseLevel(raw)
	}
	t := (math.Log1p(raw) - math.Log1p(clockDarkRaw)) / (math.Log1p(clockLitRaw) - math.Log1p(clockDarkRaw))
	return clockNightLevel + t*(a.baseLevel(clockLitRaw)-clockNightLevel)
}

func newAutoBrightness(open sensorOpenFunc) *AutoBrightness {
	return &AutoBrightness{
		open:     open,
		interval: sensorPeriod,
		alpha:    emaAlpha,
		rawMax:   sensorRawMax,
		minLevel: minBrightness,
		deadband: emitDeadband,

		fadeEvery: fadeTick,
		fadeStep:  math.Exp(fadeRate * fadeTick.Seconds()),
	}
}

// Start starts the polling goroutine; onChange gets the brightness multiplier
// 0..1. The first sample goes out right away, then every 500 ms. The goroutine
// ends with ctx. Read errors do not stop tracking: the last level
// is kept, the ring does not blink.
func (a *AutoBrightness) Start(ctx context.Context, onChange func(level float64)) error {
	if onChange == nil {
		return errors.New("leds: AutoBrightness.Start needs an onChange callback")
	}
	if !a.started.CompareAndSwap(false, true) {
		return errors.New("leds: AutoBrightness already started")
	}
	go a.loop(ctx, onChange)
	return nil
}

func (a *AutoBrightness) loop(ctx context.Context, onChange func(float64)) {
	defer a.started.Store(false)
	sensor := time.NewTicker(a.interval)
	defer sensor.Stop()
	fade := time.NewTicker(a.fadeEvery)
	defer fade.Stop()
	var (
		ema     float64
		have    bool
		target  = math.NaN()
		current = math.NaN()
		lastErr error
	)
	measure := func() {
		raw, err := a.read()
		if err != nil {
			if lastErr == nil {
				log.Printf("leds: light sensor: %v (further errors suppressed until recovery)", err)
			}
			lastErr = err
			return
		}
		lastErr = nil
		if !have {
			ema, have = raw, true // the first value is taken as is
		} else {
			ema += a.alpha * (raw - ema)
		}
		level := a.level(ema)
		// The dead band must not stop the target short of the bottom of the curve: a difference of 0.05
		// for the clock in the dark is twice as bright as it should be.
		atFloor := level == a.level(0) && level != target
		if !math.IsNaN(target) && !atFloor && math.Abs(level-target) < a.deadband {
			return
		}
		first := math.IsNaN(target)
		target = level
		if a.OnTarget != nil {
			a.OnTarget(level, ema)
		}
		if first {
			// Right after start there is no point in fading in: the first frame has not even been shown.
			current = level
			onChange(level)
		}
	}
	measure()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sensor.C:
			measure()
		case <-fade.C:
			if math.IsNaN(target) || current == target {
				continue
			}
			current = fadeToward(current, target, a.fadeStep)
			onChange(current)
		}
	}
}

// fadeToward returns the next level on the way to the target: at most a factor of step, without overshooting.
func fadeToward(current, target, step float64) float64 {
	if target > current {
		return math.Min(current*step, target)
	}
	return math.Max(current/step, target)
}

// read is one measurement: open, read, parse the number.
func (a *AutoBrightness) read() (float64, error) {
	r, err := a.open()
	if err != nil {
		return 0, err
	}
	if c, ok := r.(io.Closer); ok {
		defer func() { _ = c.Close() }() // read-only sysfs: a close error means nothing
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(data))
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("leds: sensor value %q: %w", s, err)
	}
	return v, nil
}

func (a *AutoBrightness) level(raw float64) float64 {
	if a.curve != nil {
		return a.curve(raw)
	}
	return a.baseLevel(raw)
}

// baseLevel turns a smoothed raw sample into a brightness multiplier: the minimum
// in the dark, 1 at the daytime "ceiling", a logarithm in between: a linear
// curve would leave the night almost blind (day and night are two orders of magnitude apart).
func (a *AutoBrightness) baseLevel(raw float64) float64 {
	if raw <= 0 {
		return a.minLevel
	}
	norm := math.Log1p(raw) / math.Log1p(a.rawMax)
	if norm > 1 {
		norm = 1
	}
	return a.minLevel + (1-a.minLevel)*norm
}
