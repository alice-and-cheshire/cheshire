package input

import (
	"testing"
	"time"
)

// The values are fixed by the contract with cheshired (cmd/cheshired) and must not
// change without changing the receiving side.
func TestContractValues(t *testing.T) {
	for b, want := range map[Button]string{
		ButtonAction:     "action",
		ButtonVolumeUp:   "volume_up",
		ButtonVolumeDown: "volume_down",
		ButtonMute:       "mute",
		ButtonTouch:      "touch",
		ButtonUnknown:    "",
	} {
		if string(b) != want {
			t.Errorf("button %q, want %q", string(b), want)
		}
	}
	if GesturePress != 1 || GestureLong != 2 || GestureDouble != 3 {
		t.Errorf("gestures press/long/double = %d/%d/%d, want 1/2/3",
			GesturePress, GestureLong, GestureDouble)
	}
	if GesturePress.String() != "press" || GestureLong.String() != "long" || GestureDouble.String() != "double" {
		t.Error("gesture names for logs")
	}
}

// The default mapping was taken from a live speaker on 2026-10-25: volume on
// awinic_sar (event3, KEY_VOLUMEUP 115 captured with od, DOWN 114 next to it),
// vad_keypad (event1) is the hardware VAD (EV_ABS), NOT buttons, mute
// (event2): the code is not confirmed yet.
func TestDefaultDeviceMap(t *testing.T) {
	dm := DefaultDeviceMap()
	want := DeviceMap{
		"/dev/input/event2": {KeyMute: ButtonMute, KeyMicMute: ButtonMute},
		"/dev/input/event3": {KeyVolumeUp: ButtonVolumeUp, KeyVolumeDown: ButtonVolumeDown, BtnTouch: ButtonTouch},
	}
	if len(dm) != len(want) {
		t.Fatalf("%d devices, want %d: %v", len(dm), len(want), dm)
	}
	for path, codes := range want {
		got, ok := dm[path]
		if !ok {
			t.Fatalf("no device %s", path)
		}
		if len(got) != len(codes) {
			t.Errorf("%s: %d codes, want %d", path, len(got), len(codes))
			continue
		}
		for code, btn := range codes {
			if got[code] != btn {
				t.Errorf("%s: code %d = %q, want %q", path, code, got[code], btn)
			}
		}
	}
	// Code values from input-event-codes.h.
	if KeyMute != 113 || KeyMicMute != 248 || KeyVolumeDown != 114 || KeyVolumeUp != 115 || BtnTouch != 0x14a {
		t.Errorf("key codes: MUTE=%d MICMUTE=%d VOLDOWN=%d VOLUP=%d BTN_TOUCH=%#x",
			KeyMute, KeyMicMute, KeyVolumeDown, KeyVolumeUp, BtnTouch)
	}
}

// NewManager copies the mapping: editing the original does not change the Manager.
func TestNewManagerCopiesMappings(t *testing.T) {
	src := DeviceMap{"/dev/input/event2": {KeyMute: ButtonMute}}
	m := NewManager(src)
	src["/dev/input/event2"][KeyMute] = ButtonTouch
	src["/dev/input/event9"] = map[uint16]Button{KeyMute: ButtonMute}
	if m.mappings["/dev/input/event2"][KeyMute] != ButtonMute {
		t.Error("an edit of the source mapping is visible inside the Manager")
	}
	if _, ok := m.mappings["/dev/input/event9"]; ok {
		t.Error("a new device of the source mapping got into the Manager")
	}
}

// Threshold options: non-positive values are ignored.
func TestThresholdOptions(t *testing.T) {
	m := NewManager(DeviceMap{},
		WithLongPressThreshold(-time.Second),
		WithDoublePressWindow(0),
	)
	if m.long != DefaultLongPressThreshold || m.double != DefaultDoublePressWindow {
		t.Errorf("thresholds %v/%v, want the defaults %v/%v", m.long, m.double,
			DefaultLongPressThreshold, DefaultDoublePressWindow)
	}
	if got := reopenDelay(0); got != reopenBackoffMin {
		t.Errorf("first delay %v, want %v", got, reopenBackoffMin)
	}
	for attempts, want := range map[int]time.Duration{
		1: 200 * time.Millisecond,
		2: 400 * time.Millisecond,
		8: 5 * time.Second,
	} {
		if got := reopenDelay(attempts); got != want {
			t.Errorf("delay after %d failures = %v, want %v", attempts, got, want)
		}
	}
}
