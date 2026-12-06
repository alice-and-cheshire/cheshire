//go:build cgo && linux && arm

// Output stream: open, write with underrun accounting, and a clean stop.

package alsa

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// NewPlayback opens an output stream. Output goes ONLY through "speakers"
// (plug → softvol → dmix → hw:0,0): a direct hw:0,0 does NOT feed the AEC loop,
// the speaker reference in hw:0,2 stays empty (docs/hardware.md). The input
// format can be anything plug supports (for example 16000 Hz, 2 channels);
// plug does the conversion. Use it from one goroutine.
func (l *Library) NewPlayback(c Config) (*Playback, error) {
	pcm, params, err := l.openStream(c, C.ALSA_STREAM_PLAYBACK)
	if err != nil {
		return nil, err
	}
	return &Playback{lib: l, h: unsafe.Pointer(pcm), channels: c.Channels, params: params}, nil
}

func (p *Playback) pcm() *C.snd_pcm_t { return (*C.snd_pcm_t)(p.h) }

// Write writes exactly len(pcm)/Channels interleaved frames, blocking;
// the caller picks the size (the engine's mixer uses 20 ms chunks). On the Midi this
// matches the period; on the Mini plug:default negotiates a period of 512
// with chunks of 480: any length is legal for writei, the period
// only sets the interrupt granularity. Underrun (-EPIPE) and suspend
// (-ESTRPIPE) are handled inside with snd_pcm_recover (prepare +
// writing the rest) and do NOT count as errors; an underrun is a gap in the
// sound, so it is counted in Underruns.
func (p *Playback) Write(pcm []int16) error {
	if p == nil || p.h == nil {
		return ErrClosed
	}
	if !p.lib.loaded() {
		return ErrUnavailable
	}
	if len(pcm) == 0 || len(pcm)%p.channels != 0 {
		return fmt.Errorf("alsa: Write: length %d is not a multiple of %d channels",
			len(pcm), p.channels)
	}
	return p.lib.transfer(p.pcm(), "snd_pcm_writei", unsafe.Pointer(&pcm[0]), 2*p.channels, len(pcm)/p.channels,
		func(pcm *C.snd_pcm_t, buf unsafe.Pointer, n C.snd_pcm_uframes_t) C.snd_pcm_sframes_t {
			return C.cha_pcm_writei(p.lib.a, pcm, buf, n)
		},
		func() { p.underruns.Add(1) })
}

// Close stops the output CLEANLY: snd_pcm_drop + snd_pcm_close. This is
// the only correct way to stop it: SIGKILL of a process with open
// output JAMS dmix UNTIL THE STATION REBOOTS, and later clients hang
// (docs/hardware.md). audiod must close the output before any exit,
// including a crash (the recover path in cheshired).
func (p *Playback) Close() error {
	if p == nil || p.h == nil {
		return nil
	}
	if !p.lib.loaded() {
		// the library was unloaded before the stream: it must not be called any more
		p.h = nil
		return ErrUnavailable
	}
	pcm := p.pcm()
	p.h = nil
	C.cha_pcm_drop(p.lib.a, pcm)
	if rc := C.cha_pcm_close(p.lib.a, pcm); rc < 0 {
		return p.lib.fail(rc, "snd_pcm_close")
	}
	return nil
}
