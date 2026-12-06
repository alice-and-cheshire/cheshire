// Package bct3236 drives the LED controller of the Yandex Station Mini 1: a
// Broadchip BCT3236 chip (of the SN3236/IS31FL3236A clone family), 36 channels =
// 12 RGB around the ring (clockwise), write-only I2C on /dev/i2c-0, address 0x3C.
//
// The protocol was reverse engineered from the stock firmware and checked on a live speaker
// (docs/mini1-led-registers.md, 2026-10-26): reads NACK, each transaction
// is a separate ioctl(I2C_RDWR), a frame = [0x01 + 36 bytes BGR], then the latch
// [0x25=0xAA] in its own ioctl. To one transaction of two messages (repeated
// START) the chip answers NACK: that is how the first frame on every Mini start was lost
// (checked with a probe on .115, 2026-11-29: separately there are no errors). The chip's main traps:
// G_EN (0x4A) is inverted (1 = turn everything off), and 0x4F=0 resets
// the registers to a blank slate; Init always ends by writing 0x4A=0.
//
// Access is plain syscalls (no cgo): the package builds on a dev machine too,
// hardware is only needed at runtime. Tests run on a fake bus.
package bct3236

import (
	"fmt"
	"os"

	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
)

// Chip channels: 12 RGB diodes, 3 registers per diode. The byte order of a frame
// on the wire is B,G,R (checked by eye: RGB came out blue-red).
const (
	DieCount       = 12
	FrameDataBytes = DieCount * 3 // 36: registers 0x01–0x24

	AddrDefault = 0x3C // AD pin to GND (BCT3236 datasheet, table 1)
)

// Registers (BCT3236 datasheet REV1.3, table 2).
const (
	regShutdown = 0x00 // SSD: 0=sleep, 1=run
	regUpdate   = 0x25 // latch: the stock firmware sends 0xAA
	regLEDCtrl  = 0x26 // 0x26–0x49: one byte per channel: D0=on, D[2:1]=current 1/1..1/4
	regGlobal   = 0x4A // G_EN: 0=normal, 1=turn everything off (inverted!)
	regSpecial  = 0x4B // the stock ritual "{4B,01}"; not in the BCT3236 datasheet
)

// ledCtrlOn is the LED control value: channel on, output current 1/2 (the stock
// value 0x03 = D0=1 + D[2:1]=01; half the current leaves brightness headroom).
const ledCtrlOn = 0x03

// updateMagic is the latch value. The datasheet says "write 0", the stock firmware
// sends 0xAA and the chip responds exactly to 0xAA: we trust the tested hardware.
const updateMagic = 0xAA

// Bus is the transport: a list of messages in one I2C_RDWR (or a write to a fake).
// A message is the payload [first register, data...].
type Bus interface {
	Transfer(msgs ...[]byte) error
}

// ── The real bus: /dev/i2c-N, ioctl I2C_RDWR. ──

const (
	ioctlI2CSlave = 0x0703
	ioctlI2CRDWR  = 0x0707
)

// The structs mirror uapi/linux/i2c-dev.h; Go alignment matches
// C on linux/arm and linux/arm64 (checked by field layout).
type i2cMsg struct {
	addr  uint16
	flags uint16 //nolint:unused // the kernel's i2c_msg layout: the kernel reads the field, not Go
	len   uint16
	_     uint16 // padding up to the pointer, as in C
	buf   *byte
}

type i2cRdwrData struct {
	msgs  *i2cMsg
	nmsgs uint32
}

type i2cBus struct {
	f    *os.File
	addr uint16
}

// OpenI2C opens /dev/i2c-N and selects the chip address (I2C_SLAVE).
func OpenI2C(path string, addr uint16) (Bus, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("bct3236: open %s: %w", path, err)
	}
	b := &i2cBus{f: f, addr: addr}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), ioctlI2CSlave, uintptr(addr)); errno != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("bct3236: I2C_SLAVE %#x: %w", addr, errno)
	}
	return b, nil
}

// Transfer sends the messages in one I2C_RDWR: like the stock transactions, the frame
// and the latch arrive atomically, with no pause on the bus between messages.
func (b *i2cBus) Transfer(msgs ...[]byte) error {
	if len(msgs) == 0 || len(msgs) > 42 {
		return fmt.Errorf("bct3236: %d messages in a transaction", len(msgs))
	}
	var raw [42]i2cMsg
	for i, m := range msgs {
		if len(m) == 0 {
			return fmt.Errorf("bct3236: empty message %d", i)
		}
		raw[i] = i2cMsg{addr: b.addr, len: uint16(len(m)), buf: &m[0]}
	}
	d := i2cRdwrData{msgs: &raw[0], nmsgs: uint32(len(msgs))}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, b.f.Fd(), ioctlI2CRDWR, uintptr(unsafe.Pointer(&d))); errno != 0 {
		return fmt.Errorf("bct3236: I2C_RDWR (%d messages): %w", len(msgs), errno)
	}
	return nil
}

// Close closes the bus (it is not part of the Bus interface: convert to
// io.Closer).
func (b *i2cBus) Close() error { return b.f.Close() }

// ── The chip. ──

// Device is the chip on top of a bus: initialised once, frames as a stream.
type Device struct {
	bus Bus
}

// New returns the chip on a ready bus (real or fake).
func New(bus Bus) *Device { return &Device{bus: bus} }

// Init is the stock start sequence (light_init type-2):
// normal mode, channel currents, the 0x4B ritual and, necessarily last, G_EN=0,
// or the chip stays dark (the 0x4A inversion trap).
func (d *Device) Init() error {
	ctrl := make([]byte, FrameDataBytes+1)
	ctrl[0] = regLEDCtrl
	for i := 1; i < len(ctrl); i++ {
		ctrl[i] = ledCtrlOn
	}
	for _, m := range [][]byte{
		{regShutdown, 0x01},
		ctrl,
		{regSpecial, 0x01},
		{regGlobal, 0x00},
	} {
		if err := d.bus.Transfer(m); err != nil {
			return fmt.Errorf("bct3236: init %#x: %w", m[0], err)
		}
	}
	return nil
}

// frame sends a frame [0x01 + 36 bytes BGR], then the latch [25 AA] in a separate transaction.
func (d *Device) frame(bgr [FrameDataBytes]byte) error {
	payload := make([]byte, FrameDataBytes+1)
	payload[0] = 0x01
	copy(payload[1:], bgr[:])
	if err := d.bus.Transfer(payload); err != nil {
		return err
	}
	return d.bus.Transfer([]byte{regUpdate, updateMagic})
}

// Ring is the Mini's LED ring for leds.Renderer: implements leds.Shower.
// A scene frame is 24 virtual pixels; the 12 physical diodes get
// pairs of neighbours (the per-component maximum of the pair), so waves and comets
// keep both direction and peaks, only twice as coarse in space.
type Ring struct {
	dev *Device
}

// NewRing returns a ring on top of the chip (call Init separately).
func NewRing(dev *Device) *Ring { return &Ring{dev: dev} }

// Show outputs a scene frame: exactly 24 colours 0xRRGGBB.
func (r *Ring) Show(colors []leds.RGB) error {
	if len(colors) != leds.RingPixels {
		return fmt.Errorf("bct3236: frame = %d colours, expected %d", len(colors), leds.RingPixels)
	}
	var bgr [FrameDataBytes]byte
	for die := 0; die < DieCount; die++ {
		// diode k ← max(pixels 2k, 2k+1) per component
		a, b := colors[die*2], colors[die*2+1]
		rch := max8(a.R(), b.R())
		gch := max8(a.G(), b.G())
		bch := max8(a.B(), b.B())
		bgr[die*3+0] = bch // B,G,R on the wire
		bgr[die*3+1] = gch
		bgr[die*3+2] = rch
	}
	return r.dev.frame(bgr)
}

func max8(a, b uint8) uint8 {
	if a > b {
		return a
	}
	return b
}
