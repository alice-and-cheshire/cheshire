// hardware.go opens the platform's hardware. Kept apart from newDaemon so the daemon in
// tests does not touch /dev and /sys: it gets what is already open (or nothing).
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/alice-and-cheshire/cheshire/internal/station/bct3236"
	"github.com/alice-and-cheshire/cheshire/internal/station/clock"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/platform"
)

// hardware holds the speaker's devices; the zero value is a speaker without hardware.
type hardware struct {
	ring   leds.Shower  // the ring; nil if none
	screen clock.Screen // the clock display; nil if none (Mini)
	// lightSensor is the path to the light sensor; "" means there is no sensor.
	lightSensor string
}

// openHardware opens what the platform has. An error with one device does not
// affect the others: a speaker without a ring still listens and answers.
func openHardware(p platform.Platform, log *slog.Logger) hardware {
	var hw hardware
	// LEDs: the Midi has an fb ring; the Mini an I2C BCT3236 chip (docs/mini1-led-registers.md).
	switch p.LED {
	case platform.LEDFramebuffer:
		if fb, err := leds.NewFileFramebuffer(platform.FramebufferPath); err == nil {
			hw.ring = leds.NewRing(fb)
			log.Info("LED: framebuffer ring (Midi)")
		} else {
			log.Warn("LED: framebuffer unavailable", "err", err)
		}
	case platform.LEDBCT3236:
		if ring, err := openBCT3236(); err == nil {
			hw.ring = ring
			log.Info("LED: BCT3236 (Mini)")
		} else {
			log.Info("LED: BCT3236 unavailable", "err", err)
		}
	default:
		log.Info("LED ring unavailable", "platform", p.Name)
	}
	// The clock display only where it exists: the Mini has no segments, and it used to
	// complain about /sys/class/leds/cucumber:white:clock-* on every start.
	if p.ClockDisplay {
		hw.screen = clock.New()
	}
	if p.LightSensor {
		hw.lightSensor = leds.DefaultSensorPath
	}
	return hw
}

func openBCT3236() (leds.Shower, error) {
	bus, err := bct3236.OpenI2C(platform.I2CPath, bct3236.AddrDefault)
	if err != nil {
		return nil, err
	}
	dev := bct3236.New(bus)
	if err := dev.Init(); err != nil {
		if c, ok := bus.(io.Closer); ok {
			_ = c.Close()
		}
		return nil, fmt.Errorf("init: %w", err)
	}
	return bct3236.NewRing(dev), nil
}

// clockBrightness is auto brightness of the digits from the sensor; nil without a sensor.
func clockBrightness(sensor string, log *slog.Logger) func(ctx context.Context, set func(float64)) {
	if sensor == "" {
		return nil
	}
	return func(ctx context.Context, set func(float64)) {
		ab := leds.NewClockBrightness(sensor)
		// Samples with the light on and off: the thresholds are tuned from this line.
		ab.OnTarget = func(level, raw float64) {
			log.Info("display: brightness", "level", fmt.Sprintf("%.2f", level), "sensor", int(raw))
		}
		_ = ab.Start(ctx, set)
	}
}
