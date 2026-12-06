package input

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"time"
)

// Sizes of the input_event record (uapi linux/input.h): timeval is two longs,
// on 32-bit armhf a long is 4 bytes → 16 bytes, on 64-bit → 24 bytes.
// On the speaker (armhf userspace) records are 16 bytes, see the package doc.
const (
	eventSize32 = 16
	eventSize64 = 24
)

// evdev event types told apart here.
const (
	evSyn = 0x00 // EV_SYN: packet sync, skipped
	evKey = 0x01 // EV_KEY: buttons
)

// EV_KEY values.
const (
	keyRelease int32 = 0
	keyPress   int32 = 1
	keyRepeat  int32 = 2 // autorepeat: ignored
)

// rawEvent is one parsed input_event record.
type rawEvent struct {
	Time  time.Time
	Type  uint16
	Code  uint16
	Value int32
}

// defaultEventSize picks the input_event record size by the build
// architecture: arm/386 → 16 bytes (armhf, as on the speaker), 64-bit → 24 bytes.
func defaultEventSize() int {
	switch runtime.GOARCH {
	case "arm", "386":
		return eventSize32
	default:
		return eventSize64
	}
}

// parseEvent parses one input_event record from b; the field layout
// is determined by length (16 bytes is 32-bit, 24 is 64-bit). Byte order is
// native: the speaker's arm is little-endian, and so are the test platforms.
func parseEvent(b []byte) (rawEvent, error) {
	switch len(b) {
	case eventSize32:
		sec := int64(int32(binary.NativeEndian.Uint32(b[0:4])))
		usec := int64(int32(binary.NativeEndian.Uint32(b[4:8])))
		return rawEvent{
			Time:  time.Unix(sec, usec*1000),
			Type:  binary.NativeEndian.Uint16(b[8:10]),
			Code:  binary.NativeEndian.Uint16(b[10:12]),
			Value: int32(binary.NativeEndian.Uint32(b[12:16])),
		}, nil
	case eventSize64:
		sec := int64(binary.NativeEndian.Uint64(b[0:8]))
		usec := int64(binary.NativeEndian.Uint64(b[8:16]))
		return rawEvent{
			Time:  time.Unix(sec, usec*1000),
			Type:  binary.NativeEndian.Uint16(b[16:18]),
			Code:  binary.NativeEndian.Uint16(b[18:20]),
			Value: int32(binary.NativeEndian.Uint32(b[20:24])),
		}, nil
	default:
		return rawEvent{}, fmt.Errorf("input: unsupported input_event record size %d bytes (16 or 24)", len(b))
	}
}

// keyValue turns the value of an EV_KEY event into a button press/release.
// Autorepeat (2) and garbage values do not pass (ok=false).
func keyValue(v int32) (down, ok bool) {
	switch v {
	case keyRelease:
		return false, true
	case keyPress:
		return true, true
	}
	return false, false
}
