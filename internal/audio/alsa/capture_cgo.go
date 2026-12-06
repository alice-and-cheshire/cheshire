//go:build cgo && linux && arm

// Capture stream: open, read S16/S32, reopen and close.

package alsa

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// NewCapture opens a capture stream. The station's stock setup:
//
//	Config{Device: "hw:0,2", Channels: 8, Rate: 96000, PeriodFrames: 3072}
//
// (period = the VQE chunk, buffer 4 periods). The actual parameters are in Params().
// Use it from one goroutine (docs/design.md §4.4: audiod keeps the
// audio thread on runtime.LockOSThread).
func (l *Library) NewCapture(c Config) (*Capture, error) {
	pcm, params, err := l.openStream(c, C.ALSA_STREAM_CAPTURE)
	if err != nil {
		return nil, err
	}
	return &Capture{lib: l, h: unsafe.Pointer(pcm), cfg: c, params: params}, nil
}

func (c *Capture) pcm() *C.snd_pcm_t { return (*C.snd_pcm_t)(c.h) }

// Reopen reopens the capture within the same process (the stock tryRecover
// pattern: snd_pcm_close → snd_pcm_open → the same hw parameters). Used to
// self-heal the Mini PDM: every process restart loses a wake and the
// spotter state, while a reopen heals the PCM without touching VQE/streams.
// Call it from the audio thread (like Read): the ALSA single-thread contract.
//
// snd_pcm_close frees the handle even when it returns an error, so the
// reference to it is cleared at once: if reopening fails, the Capture
// stays closed (Read gives ErrClosed) instead of holding freed memory.
// Another Reopen after such a failure simply tries to open again.
func (c *Capture) Reopen() error {
	if c == nil || !c.lib.loaded() {
		return ErrUnavailable
	}
	if c.h != nil {
		pcm := c.pcm()
		c.h = nil
		// a close error does not stop the healing: the handle is already freed, and
		// opening the new stream decides how Reopen ends
		C.cha_pcm_close(c.lib.a, pcm)
	}
	pcm, params, err := c.lib.openStream(c.cfg, C.ALSA_STREAM_CAPTURE)
	if err != nil {
		return err
	}
	c.h = unsafe.Pointer(pcm)
	c.params = params
	return nil
}

// Read reads exactly len(pcm)/Channels interleaved frames, blocking.
// The caller picks the buffer size: on the Midi it is the actual ALSA period
// (3072), on the Mini the VQE chunk of 768 (the PDM driver gives a period of at most 512 and
// a buffer of at most 1024 frames at 8 channels S32). XRUN (overrun, -EPIPE) and
// suspend (-ESTRPIPE) are handled inside with snd_pcm_recover (prepare +
// retry) and do NOT count as errors, but an overrun is lost sound and a click
// at the seam: see Xruns and cmd/cheshire-audiod/capturering.go. An error is
// returned only if recover fails (a fatal state).
func (c *Capture) Read(pcm []int16) error {
	if c == nil || c.h == nil {
		return ErrClosed
	}
	if !c.lib.loaded() {
		return ErrUnavailable
	}
	if len(pcm) == 0 || len(pcm)%c.cfg.Channels != 0 {
		return fmt.Errorf("alsa: Read: length %d is not a multiple of %d channels",
			len(pcm), c.cfg.Channels)
	}
	frames := len(pcm) / c.cfg.Channels
	if c.cfg.Format == FormatS32LE {
		return c.read32(pcm, frames)
	}
	return c.readFrames(unsafe.Pointer(&pcm[0]), 2*c.cfg.Channels, frames)
}

// readFrames is a blocking snd_pcm_readi of exactly frames frames, counting
// overruns in Xruns.
func (c *Capture) readFrames(base unsafe.Pointer, frameBytes, frames int) error {
	return c.lib.transfer(c.pcm(), "snd_pcm_readi", base, frameBytes, frames,
		func(pcm *C.snd_pcm_t, buf unsafe.Pointer, n C.snd_pcm_uframes_t) C.snd_pcm_sframes_t {
			return C.cha_pcm_readi(c.lib.a, pcm, buf, n)
		},
		func() { c.xruns.Add(1) })
}

// read32 reads S32_LE and converts to int16. The shift is cfg.WideShift
// (16 = MSB-aligned; 8 = right-aligned 24-bit, Mini 1 PDM).
// The scratch c.wide lives in Capture (one audio thread, no races).
func (c *Capture) read32(pcm []int16, frames int) error {
	ch := c.cfg.Channels
	if need := frames * ch; cap(c.wide) < need {
		c.wide = make([]int32, need)
	}
	wide := c.wide[:frames*ch]
	if err := c.readFrames(unsafe.Pointer(&wide[0]), 4*ch, frames); err != nil {
		return err
	}
	narrowWide(pcm, wide, wideShift(c.cfg.WideShift))
	// Bring-up probe: AC RMS and DC per channel in int32 units.
	// A right-aligned 24-bit sample gives an RMS of ~10⁵–10⁶ in silence,
	// an MSB-aligned one ~2¹⁶ × the int16 equivalent. The engine logs it.
	if cap(c.wideRMS) < ch {
		c.wideRMS = make([]float64, ch)
		c.wideMean = make([]float64, ch)
	}
	channelStats(wide, ch, c.wideRMS[:ch], c.wideMean[:ch])
	return nil
}

// Close closes the capture with snd_pcm_close ONLY. snd_pcm_drain on the capture
// side of this driver may block forever (docs/hardware.md, "Audio after
// stopping the daemons"), so it is not used.
func (c *Capture) Close() error {
	if c == nil || c.h == nil {
		return nil
	}
	if !c.lib.loaded() {
		// the library was unloaded before the stream: it must not be called any more
		c.h = nil
		return ErrUnavailable
	}
	rc := C.cha_pcm_close(c.lib.a, c.pcm())
	c.h = nil
	if rc < 0 {
		return c.lib.fail(rc, "snd_pcm_close")
	}
	return nil
}
