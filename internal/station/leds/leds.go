// Package leds renders and animates the LED ring and the logo of the Yandex Station
// Midi (`cucumber`): docs/design.md §4.3, docs/hardware.md "LED".
//
// Hardware (checked on the speaker): the ring is 24 RGB segments through /dev/fb0
// (fbcon "ring", 24×1, 24 bits per pixel in B,G,R order, 72 bytes per frame),
// the logo is 6 pixels through /dev/fb1 (the same 24 bpp, 18 bytes). The kernel's
// ledfb-* trigger pushes what was written to the LEDs by itself, so a frame
// is written with one write(2) from the start of the file (lseek(0)+write): "half
// a frame" on the ring looks like garbage. The red primary nodes
// cucumber:red:ring* in sysfs are not used: the stock firmware writes through
// fb, and so do we.
//
// Brightness follows the LTR-308 light sensor (in_intensity_raw,
// IIO sysfs): thousands by day, tens at night, so the curve is logarithmic
// (AutoBrightness).
//
// Limitations:
//   - /dev/fb0 and /dev/fb1 open for writing only as root; cheshired
//     runs as root anyway (design.md §4.2);
//   - the file framebuffer and Ring/Logo are not synchronised: a single
//     writer is assumed, the Renderer;
//   - a frame must be written in one Write (see Framebuffer.Write).
package leds

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// Frame sizes on the Midi (`cucumber`), docs/hardware.md "LED".
const (
	RingPixels    = 24 // segments in the ring
	LogoPixels    = 6  // pixels of the logo
	BytesPerPixel = 3  // 24 bpp

	// RingFrameSize / LogoFrameSize: the length of an fb0 / fb1 frame in bytes.
	RingFrameSize = RingPixels * BytesPerPixel // 72
	LogoFrameSize = LogoPixels * BytesPerPixel // 18
)

// RGB is a pixel colour 0xRRGGBB. Physically fb takes the B,G,R order:
// encodeBGR converts when writing a frame, the package API works
// with human RR GG BB.
type RGB uint32

// Default colours for scenes: at rest the stock firmware "breathes" cyan and
// highlights errors in red. Picked by eye, changed in place.
const (
	Red  RGB = 0xFF0000 // error
	Cyan RGB = 0x40C8F0 // idle, listening, thinking, speaking
)

// R, G, B are the colour components.
func (c RGB) R() uint8 { return uint8(c >> 16) }
func (c RGB) G() uint8 { return uint8(c >> 8) }
func (c RGB) B() uint8 { return uint8(c) }

// Scale multiplies all components by k: 0 is black, 1 leaves it unchanged,
// values outside 0..1 are clamped, rounding to nearest. This is the only
// mechanism both for "segment intensity" in scenes and for overall brightness in
// Renderer (the LEDs cannot dim through PWM, only this way).
func (c RGB) Scale(k float64) RGB {
	if k <= 0 {
		return 0
	}
	if k > 1 {
		k = 1
	}
	r := uint32(float64(c.R())*k + 0.5)
	g := uint32(float64(c.G())*k + 0.5)
	b := uint32(float64(c.B())*k + 0.5)
	if r > 255 {
		r = 255
	}
	if g > 255 {
		g = 255
	}
	if b > 255 {
		b = 255
	}
	return RGB(r<<16 | g<<8 | b)
}

// Framebuffer is where a frame is written: 72 bytes for the ring, 18 for the logo.
// On the device it is the file /dev/fbN (NewFileFramebuffer), in tests
// memory. Write must write the frame in one piece from the start of the file:
// the ledfb fbcon trigger pushes the frame to the LEDs upon the write.
type Framebuffer interface {
	Write(frame []byte) error
}

type fileFramebuffer struct {
	f *os.File
}

// NewFileFramebuffer opens /dev/fbN for writing (O_WRONLY). On the device
// only root can do that. Close the file by converting the result to io.Closer.
func NewFileFramebuffer(path string) (Framebuffer, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("leds: open %s: %w", path, err)
	}
	return &fileFramebuffer{f: f}, nil
}

// Write overwrites the frame from the start (lseek(0)) with one write(2).
func (fb *fileFramebuffer) Write(frame []byte) error {
	if _, err := fb.f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("leds: seek(0) in fb: %w", err)
	}
	n, err := fb.f.Write(frame)
	if err != nil {
		return fmt.Errorf("leds: write frame (%d B): %w", len(frame), err)
	}
	if n != len(frame) {
		return fmt.Errorf("leds: wrote %d of %d bytes to fb", n, len(frame))
	}
	return nil
}

// Close closes the device file. It is not part of Framebuffer so that
// memory in tests need not be closed: convert to io.Closer.
func (fb *fileFramebuffer) Close() error {
	return fb.f.Close()
}

// Ring is the LED ring of 24 segments (/dev/fb0 on the Midi).
type Ring struct {
	fb Framebuffer
}

// NewRing returns a ring on top of a ready framebuffer.
func NewRing(fb Framebuffer) *Ring { return &Ring{fb: fb} }

// Show outputs a frame right away: exactly 24 colours 0xRRGGBB, one segment
// per element. The frame is written atomically (one Write, see the package).
func (r *Ring) Show(colors []RGB) error {
	if len(colors) != RingPixels {
		return fmt.Errorf("leds: the ring expects %d colours, got %d", RingPixels, len(colors))
	}
	if r.fb == nil {
		return errors.New("leds: ring without a framebuffer (NewRing(nil))")
	}
	var frame [RingFrameSize]byte
	encodeBGR(colors, frame[:])
	return r.fb.Write(frame[:])
}

// Logo is the 6-pixel logo (/dev/fb1 on the Midi).
type Logo struct {
	fb Framebuffer
}

// NewLogo returns a logo on top of a ready framebuffer.
func NewLogo(fb Framebuffer) *Logo { return &Logo{fb: fb} }

// Show outputs a logo frame right away: exactly 6 colours 0xRRGGBB.
func (l *Logo) Show(colors []RGB) error {
	if len(colors) != LogoPixels {
		return fmt.Errorf("leds: the logo expects %d colours, got %d", LogoPixels, len(colors))
	}
	if l.fb == nil {
		return errors.New("leds: logo without a framebuffer (NewLogo(nil))")
	}
	var frame [LogoFrameSize]byte
	encodeBGR(colors, frame[:])
	return l.fb.Write(frame[:])
}

// encodeBGR packs colours into an fb frame: 3 bytes B,G,R per pixel
// (the order was taken from the device, hardware.md "LED").
func encodeBGR(colors []RGB, dst []byte) {
	for i, c := range colors {
		dst[i*3+0] = c.B()
		dst[i*3+1] = c.G()
		dst[i*3+2] = c.R()
	}
}
