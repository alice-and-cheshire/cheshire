package input

import (
	"testing"
	"time"
)

// The byte slices are assembled by hand as little-endian (arm on the speaker,
// darwin/arm64 on the dev machine; the parser reads natively).

func TestParseEvent16(t *testing.T) {
	// KEY_MUTE (113), press, t=100.000123, the speaker's armhf layout:
	// tv_sec(4) tv_usec(4) type(2) code(2) value(4) = 16 bytes.
	b := []byte{
		100, 0x00, 0x00, 0x00, // tv_sec = 100
		123, 0x00, 0x00, 0x00, // tv_usec = 123
		0x01, 0x00, // EV_KEY
		113, 0x00, // KEY_MUTE
		1, 0x00, 0x00, 0x00, // value = 1 (press)
	}
	if len(b) != eventSize32 {
		t.Fatalf("test data is %d bytes, wanted %d", len(b), eventSize32)
	}
	ev, err := parseEvent(b)
	if err != nil {
		t.Fatalf("parseEvent: %v", err)
	}
	if ev.Type != evKey || ev.Code != KeyMute || ev.Value != keyPress {
		t.Errorf("event field = type %d code %d value %d, want EV_KEY/113/1", ev.Type, ev.Code, ev.Value)
	}
	if want := time.Unix(100, 123000); !ev.Time.Equal(want) {
		t.Errorf("time %v, want %v", ev.Time, want)
	}
}

func TestParseEvent16ReleaseAndSyn(t *testing.T) {
	// Release of the same button + EV_SYN between records: syn must
	// parse without an error (it is filtered a level up).
	rel := []byte{
		100, 0x00, 0x00, 0x00,
		150, 0x00, 0x00, 0x00, // tv_usec = 150
		0x01, 0x00, // EV_KEY
		113, 0x00,
		0x00, 0x00, 0x00, 0x00, // value = 0 (release)
	}
	ev, err := parseEvent(rel)
	if err != nil {
		t.Fatalf("parseEvent: %v", err)
	}
	if ev.Value != keyRelease {
		t.Errorf("value = %d, want 0", ev.Value)
	}
	syn := []byte{
		100, 0x00, 0x00, 0x00,
		150, 0x00, 0x00, 0x00,
		0x00, 0x00, // EV_SYN
		0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	if ev, err := parseEvent(syn); err != nil || ev.Type != evSyn {
		t.Errorf("EV_SYN: %v, %+v", err, ev)
	}
}

func TestParseEvent24(t *testing.T) {
	// 64-bit layout: tv_sec(8) tv_usec(8) type(2) code(2) value(4).
	// KEY_MICMUTE (248), autorepeat, t=1000.000200.
	b := []byte{
		0xe8, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // tv_sec = 1000
		0xc8, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // tv_usec = 200
		0x01, 0x00, // EV_KEY
		0xf8, 0x00, // KEY_MICMUTE = 248
		0x02, 0x00, 0x00, 0x00, // value = 2 (autorepeat)
	}
	if len(b) != eventSize64 {
		t.Fatalf("test data is %d bytes, wanted %d", len(b), eventSize64)
	}
	ev, err := parseEvent(b)
	if err != nil {
		t.Fatalf("parseEvent: %v", err)
	}
	if ev.Type != evKey || ev.Code != KeyMicMute || ev.Value != keyRepeat {
		t.Errorf("event field = type %d code %d value %d, want EV_KEY/248/2", ev.Type, ev.Code, ev.Value)
	}
	if want := time.Unix(1000, 200000); !ev.Time.Equal(want) {
		t.Errorf("time %v, want %v", ev.Time, want)
	}
	if _, ok := keyValue(ev.Value); ok {
		t.Error("autorepeat must not pass as a press/release")
	}
}

func TestParseEventBadSize(t *testing.T) {
	for _, n := range []int{0, 8, 12, 20, 32} {
		if _, err := parseEvent(make([]byte, n)); err == nil {
			t.Errorf("size %d bytes must give an error", n)
		}
	}
}

func TestDefaultEventSize(t *testing.T) {
	// In a build for the speaker (GOARCH=arm) it is 16 bytes, on 64-bit ones 24.
	got := defaultEventSize()
	if got != eventSize32 && got != eventSize64 {
		t.Fatalf("defaultEventSize = %d, want 16 or 24", got)
	}
}

func TestKeyValue(t *testing.T) {
	for _, tc := range []struct {
		v    int32
		down bool
		ok   bool
	}{
		{0, false, true},
		{1, true, true},
		{2, false, false},
		{-1, false, false},
	} {
		down, ok := keyValue(tc.v)
		if down != tc.down || ok != tc.ok {
			t.Errorf("keyValue(%d) = %v,%v; want %v,%v", tc.v, down, ok, tc.down, tc.ok)
		}
	}
}
