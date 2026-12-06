// Package platform tells which speaker we run on and what it has. The firmware is the same for
// Midi and Mini, but the hardware differs: the Mini has no clock display and no light sensor, and its ring is
// an I2C chip instead of a framebuffer (docs/mini-port.md). Each package used to probe its own
// paths, and the Mini complained about missing clock segments on every start; now
// capabilities are decided in one place, and the rest of the code asks for them instead of files.
package platform

import (
	"os"
	"strings"
)

// LED is what drives the ring.
type LED int

const (
	LEDNone        LED = iota // dev machine or unknown hardware
	LEDFramebuffer            // Midi: /dev/fb0, 24 pixels
	LEDBCT3236                // Mini 1: BCT3236 on /dev/i2c-0
)

func (l LED) String() string {
	switch l {
	case LEDFramebuffer:
		return "framebuffer"
	case LEDBCT3236:
		return "bct3236"
	default:
		return "none"
	}
}

// Paths that reveal the platform and its capabilities.
const (
	FramebufferPath = "/dev/fb0"
	I2CPath         = "/dev/i2c-0"
	// ClockProbePath is segment a1 of the clock display (clock.DefaultLeds + the Midi prefix).
	ClockProbePath = "/sys/class/leds/cucumber:white:clock-a1"
	// LightSensorPath — LTR-308 Midi (leds.DefaultSensorPath).
	LightSensorPath = "/sys/bus/iio/devices/iio:device1/in_intensity_raw"
)

// ModelPath is the board model from the device tree (Hello.model: the pairing list in the hub UI).
const ModelPath = "/proc/device-tree/model"

// Model is the board model without the device tree's trailing NUL; "" if unreadable (dev machine).
func Model(read func(string) ([]byte, error)) string {
	b, err := read(ModelPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(b), "\x00"))
}

// Code names of the platforms (Hello.platform).
const (
	Midi    = "cucumber"
	Mini    = "yandexmini"
	Unknown = "unknown"
)

// Platform is the speaker and its capabilities.
type Platform struct {
	Name         string
	ClockDisplay bool // segment clock display
	LED          LED
	LightSensor  bool // ambient light sensor (auto brightness, telemetry)
}

// Exists reports whether a file exists; replaced in tests.
type Exists func(path string) bool

// FileExists is Exists of the real file system.
func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Detect finds the platform from the hardware. Only the Midi has a framebuffer ring: a Mini with the
// same firmware called itself cucumber and showed up in HA as a Midi. Capabilities of known
// platforms are set explicitly; an unknown one gets whatever was found.
func Detect(exists Exists) Platform {
	switch {
	case exists(FramebufferPath):
		return Platform{Name: Midi, ClockDisplay: true, LED: LEDFramebuffer, LightSensor: true}
	case exists(I2CPath):
		return Platform{Name: Mini, LED: LEDBCT3236}
	default:
		return Platform{
			Name:         Unknown,
			ClockDisplay: exists(ClockProbePath),
			LightSensor:  exists(LightSensorPath),
		}
	}
}
