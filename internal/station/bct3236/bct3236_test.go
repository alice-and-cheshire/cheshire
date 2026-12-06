package bct3236

import (
	"errors"
	"reflect"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
)

// fakeBus records transactions: Init and frames are checked byte for byte.
type fakeBus struct {
	msgs  [][]byte // all messages in a row
	calls []int    // messages in each transaction
	err   error
}

func (b *fakeBus) Transfer(msgs ...[]byte) error {
	if b.err != nil {
		return b.err
	}
	b.msgs = append(b.msgs, msgs...)
	b.calls = append(b.calls, len(msgs))
	return nil
}

func TestInitSequence(t *testing.T) {
	bus := &fakeBus{}
	if err := New(bus).Init(); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		{0x00, 0x01},
		append([]byte{0x26}, make([]byte, 36)...), // Init sets 0x03
		{0x4B, 0x01},
		{0x4A, 0x00}, // G_EN=0, necessarily last
	}
	for i := 1; i < len(want[1]); i++ { // from 1: [0] is the register address
		want[1][i] = 0x03
	}
	if !reflect.DeepEqual(bus.msgs, want) {
		t.Fatalf("init:\n got      %v\n expected %v", bus.msgs, want)
	}
}

func TestInitError(t *testing.T) {
	bus := &fakeBus{err: errors.New("boom")}
	if err := New(bus).Init(); err == nil {
		t.Fatal("expected a bus error")
	}
}

// Show: 24 scene colours → 12 diodes → BGR on the wire + latch 0x25=0xAA.
func TestShowDownsampleAndBGR(t *testing.T) {
	bus := &fakeBus{}
	ring := NewRing(New(bus))
	colors := make([]leds.RGB, leds.RingPixels)
	// diode 0 ← red pixel 0 and black pixel 1: the maximum is red
	colors[0] = leds.RGB(0xFF0000)
	// diode 1 ← green + blue: the per-component maximum is cyan
	colors[2] = 0x00FF00
	colors[3] = 0x0000FF
	// the rest are black
	if err := ring.Show(colors); err != nil {
		t.Fatalf("Show: %v", err)
	}
	// the frame (37 bytes) and the latch (2 bytes) are two transactions of one message each:
	// the chip rejects a two-message one with NACK
	if len(bus.msgs) != 2 || !reflect.DeepEqual(bus.calls, []int{1, 1}) {
		t.Fatalf("%d messages in transactions %v, expected 2 in [1 1]", len(bus.msgs), bus.calls)
	}
	frame := bus.msgs[0]
	if frame[0] != 0x01 || len(frame) != 37 {
		t.Fatalf("frame: reg %#x, length %d", frame[0], len(frame))
	}
	// diode 0: B=0,G=0,R=255 → 00 00 FF on the wire
	if !reflect.DeepEqual(frame[1:4], []byte{0x00, 0x00, 0xFF}) {
		t.Fatalf("diode 0 = %v, expected red BGR 00 00 FF", frame[1:4])
	}
	// diode 1: per-component max(green, blue) = 00 FF FF
	if !reflect.DeepEqual(frame[4:7], []byte{0xFF, 0xFF, 0x00}) {
		t.Fatalf("diode 1 = %v, expected cyan BGR FF FF 00", frame[4:7])
	}
	// black diodes
	if !reflect.DeepEqual(frame[7:37], make([]byte, 30)) {
		t.Fatalf("diodes 2..11 must be black: %v", frame[7:37])
	}
	if !reflect.DeepEqual(bus.msgs[1], []byte{0x25, 0xAA}) {
		t.Fatalf("latch = %v, expected [25 AA]", bus.msgs[1])
	}
}

func TestShowWrongLen(t *testing.T) {
	ring := NewRing(New(&fakeBus{}))
	if err := ring.Show(make([]leds.RGB, 12)); err == nil {
		t.Fatal("a frame that is not 24 colours must give an error")
	}
}

func TestShowBusError(t *testing.T) {
	ring := NewRing(New(&fakeBus{err: errors.New("i2c dead")}))
	err := ring.Show(make([]leds.RGB, leds.RingPixels))
	if err == nil {
		t.Fatal("a bus error must reach the renderer")
	}
}
