// Package input reads the buttons and the touch sensor of the Yandex Station Midi through
// evdev and recognises gestures: press, long press, double press
// (cheshired, docs/design.md §4.3).
//
// Input devices on the speaker (firmware .50, /proc/bus/input/devices;
// docs/hardware.md, "Sensors and input" and the phase 0 checklist):
//
//	event0  input_btrcu  Bluetooth remote (not read)
//	event1  vad_keypad   buttons on the case
//	event2  mute         microphone button
//	event3  awinic_sar   aw9610x touch/proximity sensor
//
// The key codes on the speaker are NOT CAPTURED YET (an open item of phase 0), so
// the "code → button" mapping is set by DeviceMap, and DefaultDeviceMap gives
// reasonable defaults from the linux input-event-codes table. Once the codes are captured
// on the device (hexdump of /dev/input/eventN), the defaults get refined; the
// package itself will not need changes.
//
// # Size of the input_event record
//
// The kernel struct is { struct timeval; __u16 type; __u16 code; __s32
// value }, where timeval is two longs. The speaker's userspace is 32-bit armhf and
// cheshired is built with GOARCH=arm: a long is 4 bytes, the record is 4+4+2+2+4 = 16
// bytes, alignment is natural, no holes: that is exactly what sits in
// /dev/input/eventN on the speaker. On a 64-bit userspace the record is 24 bytes
// (8+8+2+2+4). The parser understands both layouts: by default the size
// is picked by GOARCH (arm/386 → 16, the rest → 24), explicitly through
// WithEventSize. The layout on the speaker is finally checked in phase 0:
// a hexdump of an event and parsing of the fields (sec/usec/type/code/value).
//
// # Gestures and time
//
// EV_KEY value: 1 is a press, 0 a release, 2 autorepeat (ignored).
// press is not emitted right away but when the double-press window ends: if a
// second tap comes within the window, double is emitted instead of press; long is emitted
// RIGHT AWAY when the threshold is crossed, without waiting for the release. Press.At carries
// the timestamp of the evdev event: that is the kernel clock (monotonic, since boot), not
// wall-clock time.
package input

import (
	"fmt"
	"time"
)

// Button is a logical button of the station.
type Button string

const (
	// ButtonAction is the main disc/button.
	ButtonAction Button = "action"
	// ButtonVolumeUp is volume up.
	ButtonVolumeUp Button = "volume_up"
	// ButtonVolumeDown is volume down.
	ButtonVolumeDown Button = "volume_down"
	// ButtonMute is the microphone button (device /dev/input/event2, "mute").
	ButtonMute Button = "mute"
	// ButtonTouch is the touch sensor (awinic_sar, /dev/input/event3).
	ButtonTouch Button = "touch"
	// ButtonUnknown is a code without a known button (do not put it in the mapping).
	ButtonUnknown Button = ""
)

// Gesture is a recognised gesture of a button. The values are fixed by the contract
// with cheshired and do not change.
type Gesture int32

const (
	// GesturePress is a short press (released before the long threshold).
	GesturePress Gesture = 1
	// GestureLong is a hold longer than the long threshold.
	GestureLong Gesture = 2
	// GestureDouble is two short presses in a row.
	GestureDouble Gesture = 3
)

// String returns the gesture's name for logs.
func (g Gesture) String() string {
	switch g {
	case GesturePress:
		return "press"
	case GestureLong:
		return "long"
	case GestureDouble:
		return "double"
	default:
		return fmt.Sprintf("gesture(%d)", int32(g))
	}
}

// Press is the resulting event for the code above (the state machine of
// cheshired, the event entity in Home Assistant). At is the timestamp of the
// evdev event that completed the gesture.
type Press struct {
	Button  Button
	Gesture Gesture
	At      time.Time
}

// DeviceMap tells which code on which event device is which button:
// "/dev/input/event2" → {KEY_MUTE: ButtonMute}. One button may
// collect several candidate codes (see DefaultDeviceMap); on the
// speaker phase 0 confirms one of them.
type DeviceMap map[string]map[uint16]Button

// Key codes from linux/input-event-codes.h that the default mapping needs.
// The values are standard; what the speaker actually sends is checked in phase 0.
const (
	KeyMute       uint16 = 113   // KEY_MUTE
	KeyMicMute    uint16 = 248   // KEY_MICMUTE, the likely code of the microphone button
	KeyVolumeDown uint16 = 114   // KEY_VOLUMEDOWN
	KeyVolumeUp   uint16 = 115   // KEY_VOLUMEUP
	BtnTouch      uint16 = 0x14a // BTN_TOUCH, a candidate for the awinic_sar sensor
)

// DefaultDeviceMap is the starting mapping for the Station Midi: the event numbers
// were taken from the speaker's /proc/bus/input/devices (.50), the key codes are defaults
// from input-event-codes until confirmed by a hexdump in phase 0.
func DefaultDeviceMap() DeviceMap {
	return DeviceMap{
		// vad_keypad (event1): EV_ABS is the hardware VAD, NOT buttons.
		// mute (event2): the microphone button; the code is not captured (od is empty when reading).
		"/dev/input/event2": {
			KeyMute:    ButtonMute,
			KeyMicMute: ButtonMute,
		},
		// awinic_sar (event3): touch sensor + the VOLUME BUTTONS.
		// Captured live on 2026-10-25: KEY_VOLUMEUP (115) on press,
		// KEY_VOLUMEDOWN (114) is the neighbouring code.
		"/dev/input/event3": {
			KeyVolumeUp:   ButtonVolumeUp,
			KeyVolumeDown: ButtonVolumeDown,
			BtnTouch:      ButtonTouch,
		},
	}
}
