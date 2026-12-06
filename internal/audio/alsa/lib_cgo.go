//go:build cgo && linux && arm

// Loading libasound and negotiating stream parameters. libasound is not
// linked at build time: neither the station nor the dev machine has its headers
// (docs/design.md §4.4, the internal/audio/yevil pattern); the needed functions
// are resolved with dlsym in shim.c, and the library itself is looked up at run time
// (on the station it is libasound.so.2).

package alsa

/*
#cgo LDFLAGS: -ldl
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"sync/atomic"
	"unsafe"
)

type (
	// Library is libasound loaded with dlopen (libasound.so.2).
	Library struct {
		a *C.struct_alsa_lib
	}
	// Capture is a capture stream. Single-threaded use.
	Capture struct {
		lib    *Library
		h      unsafe.Pointer // *C.snd_pcm_t; nil means the stream is closed
		cfg    Config
		params Params
		// wide is the S32_LE read scratch (read int32, return int16).
		wide []int32
		// wideRMS/wideMean are the RMS (AC, no DC) and mean of the last chunk
		// per channel in int32 units (bring-up probe: sample alignment
		// and live channels), see channelStats.
		wideRMS, wideMean []float64
		// xruns is how many times the driver lost sound because a read came late.
		xruns atomic.Uint64
	}
	// Playback is an output stream. Single-threaded use.
	Playback struct {
		lib      *Library
		h        unsafe.Pointer // *C.snd_pcm_t; nil means the stream is closed
		channels int
		params   Params
		// underruns is how many times the output ran dry (writei returned -EPIPE).
		underruns atomic.Uint64
	}
)

// Candidate library names on the station.
var libCandidates = []string{"libasound.so.2"}

// errno codes seen in Read/Write. -EPIPE (overrun/underrun, XRUN)
// and -ESTRPIPE (suspend) are handled by snd_pcm_recover (prepare + retry);
// -EINTR (interrupted by a signal) simply by repeating the call.
const (
	errEINTR    = -4
	errEPIPE    = -32
	errESTRPIPE = -86
)

// Open loads libasound with dlopen(RTLD_NOW|RTLD_LOCAL) and checks every
// needed symbol: a mismatched library build shows up at once, not on the first
// read.
func Open() (*Library, error) {
	var last error
	for _, name := range libCandidates {
		cname := C.CString(name)
		buf := make([]byte, 512)
		a := C.cha_open(cname, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
		C.free(unsafe.Pointer(cname))
		if a != nil {
			return &Library{a: a}, nil
		}
		last = fmt.Errorf("alsa: %s: %s", name, cstr(buf))
	}
	return nil, last
}

// Close unloads libasound (dlclose). Before unloading it frees the
// global ALSA configuration cache (snd_config_update_free_global); without
// that every snd_pcm_open leaks memory. Every Capture/Playback must
// be closed BEFORE the library is closed.
func (l *Library) Close() error {
	if l == nil || l.a == nil {
		return nil
	}
	C.cha_config_free_global(l.a)
	C.cha_close(l.a)
	l.a = nil
	return nil
}

// loaded reports whether the library is open and its symbols can be called.
func (l *Library) loaded() bool { return l != nil && l.a != nil }

// errstr is the ALSA error text (snd_strerror).
func (l *Library) errstr(rc C.int) string {
	return C.GoString(C.cha_strerror(l.a, rc))
}

func (l *Library) fail(rc C.int, what string) error {
	return fmt.Errorf("alsa: %s: %s", what, l.errstr(rc))
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// openStream opens a PCM in blocking mode (RW_INTERLEAVED, S16_LE or
// S32_LE) and negotiates the parameters: rate_near → period_size_near →
// buffer_size_near → hw_params → get_params. It returns the actual values
// (ALSA may adjust the period and buffer).
func (l *Library) openStream(c Config, stream C.int) (*C.snd_pcm_t, Params, error) {
	if err := c.validate(); err != nil {
		return nil, Params{}, err
	}
	if !l.loaded() {
		return nil, Params{}, ErrUnavailable
	}
	cname := C.CString(c.Device)
	defer C.free(unsafe.Pointer(cname))
	var pcm *C.snd_pcm_t
	if rc := C.cha_pcm_open(l.a, &pcm, cname, stream); rc < 0 {
		return nil, Params{}, l.fail(rc, "snd_pcm_open "+c.Device)
	}
	hold := true // on an error below we close the PCM ourselves
	defer func() {
		if hold {
			C.cha_pcm_close(l.a, pcm)
		}
	}()

	var hwp *C.snd_pcm_hw_params_t
	if rc := C.cha_hw_malloc(l.a, &hwp); rc < 0 {
		return nil, Params{}, l.fail(rc, "snd_pcm_hw_params_malloc")
	}
	defer C.cha_hw_free(l.a, hwp)

	rate := C.uint(c.Rate)
	period := C.snd_pcm_uframes_t(c.PeriodFrames)
	buf := C.snd_pcm_uframes_t(c.wantBufferFrames())
	var format C.int = C.ALSA_FORMAT_S16_LE
	if c.Format == FormatS32LE {
		format = C.ALSA_FORMAT_S32_LE
	}
	var dir C.int

	// The steps go strictly in order and stop at the first error: each one
	// narrows the parameter space left by the previous one.
	steps := []struct {
		call func() C.int
		what string
	}{
		{func() C.int { return C.cha_hw_any(l.a, pcm, hwp) }, "snd_pcm_hw_params_any"},
		{func() C.int { return C.cha_set_access(l.a, pcm, hwp) }, "snd_pcm_hw_params_set_access"},
		{func() C.int { return C.cha_set_format(l.a, pcm, hwp, format) }, "snd_pcm_hw_params_set_format"},
		{func() C.int { return C.cha_set_channels(l.a, pcm, hwp, C.uint(c.Channels)) }, "snd_pcm_hw_params_set_channels"},
		{func() C.int { return C.cha_set_rate_near(l.a, pcm, hwp, &rate, &dir) }, "snd_pcm_hw_params_set_rate_near"},
		{func() C.int { return C.cha_set_period_near(l.a, pcm, hwp, &period, &dir) }, "snd_pcm_hw_params_set_period_size_near"},
		{func() C.int { return C.cha_set_buffer_near(l.a, pcm, hwp, &buf) }, "snd_pcm_hw_params_set_buffer_size_near"},
		{func() C.int { return C.cha_hw_params(l.a, pcm, hwp) }, "snd_pcm_hw_params"},
	}
	for _, s := range steps {
		if rc := s.call(); rc < 0 {
			return nil, Params{}, l.fail(rc, s.what)
		}
	}

	// Actual values (the driver may have adjusted the period/buffer).
	var bufActual, periodActual C.snd_pcm_uframes_t
	if rc := C.cha_pcm_get_params(l.a, pcm, &bufActual, &periodActual); rc < 0 {
		return nil, Params{}, l.fail(rc, "snd_pcm_get_params")
	}
	params := Params{
		PeriodFrames: uint32(periodActual),
		BufferFrames: uint32(bufActual),
		Rate:         uint32(rate),
	}
	if params.PeriodFrames == 0 || params.BufferFrames < params.PeriodFrames {
		return nil, Params{}, fmt.Errorf(
			"alsa: %s: driver returned period %d, buffer %d", c.Device, params.PeriodFrames, params.BufferFrames)
	}
	hold = false
	return pcm, params, nil
}

// transfer drives snd_pcm_readi/writei until all frames frames of
// frameBytes each, starting at base, have passed. XRUN (-EPIPE) and suspend (-ESTRPIPE)
// are healed by snd_pcm_recover and do not count as errors; each -EPIPE
// is counted in xrun (capture overrun, output underrun), because nothing
// else shows the sound loss from outside. -EINTR is simply retried. An error
// is returned only if recover fails (a fatal PCM state).
func (l *Library) transfer(pcm *C.snd_pcm_t, what string, base unsafe.Pointer, frameBytes, frames int,
	xfer func(pcm *C.snd_pcm_t, buf unsafe.Pointer, n C.snd_pcm_uframes_t) C.snd_pcm_sframes_t,
	xrun func()) error {
	for done := 0; done < frames; {
		n := xfer(pcm, unsafe.Add(base, done*frameBytes), C.snd_pcm_uframes_t(frames-done))
		switch {
		case n >= 0:
			done += int(n)
		case int(n) == errEINTR:
			// interrupted by a signal: just retry
		default:
			if int(n) == errEPIPE {
				xrun()
			}
			if rc := C.cha_pcm_recover(l.a, pcm, C.int(n)); rc < 0 {
				return fmt.Errorf("alsa: %s: %s", what, l.errstr(C.int(n)))
			}
			// recover put the PCM back into PREPARED: carry on from the same place
		}
	}
	return nil
}
