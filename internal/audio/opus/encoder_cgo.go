//go:build cgo && linux && arm

// Opus encoder (in audiod: voice from the microphones, 16 kHz mono, 20 ms frames).

package opus

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// Encoder is an encoder instance (OpusEncoder). One instance per stream.
type Encoder struct {
	lib          *Library
	h            unsafe.Pointer // *C.OpusEncoder
	channels     int
	frameSamples int // declared frame duration; the actual one is set in Encode
}

// NewEncoder creates an encoder (opus_encoder_create). sampleRate is one of
// 8000/12000/16000/24000/48000; channels is 1 or 2; application is AppVoip
// for voice. frameSamples is the declared frame duration (20 ms = 320
// at 16 kHz); the actual frame size is set at Encode by the pcm length.
func (l *Library) NewEncoder(sampleRate, channels, frameSamples int, application Application) (*Encoder, error) {
	if l.h == nil {
		return nil, ErrUnavailable
	}
	var cerr C.int
	e := C.cho_enc_create(l.h, C.int32_t(sampleRate), C.int(channels), C.int(application), &cerr)
	if e == nil {
		return nil, &OpusError{Code: int(cerr), Func: "opus_encoder_create"}
	}
	return &Encoder{lib: l, h: unsafe.Pointer(e), channels: channels, frameSamples: frameSamples}, nil
}

func (e *Encoder) enc() *C.OpusEncoder { return (*C.OpusEncoder)(e.h) }

// SetBitrate sets the bitrate in bit/s (OPUS_SET_BITRATE); 24000 for voice.
func (e *Encoder) SetBitrate(bps int) error {
	if e.h == nil {
		return ErrUnavailable
	}
	if rc := int(C.cho_set_bitrate(e.lib.h, e.enc(), C.int(bps))); rc < 0 {
		return &OpusError{Code: rc, Func: "opus_encoder_ctl(OPUS_SET_BITRATE)"}
	}
	return nil
}

// SetComplexity sets the computational complexity 0–10 (OPUS_SET_COMPLEXITY);
// 8 on the station balances CPU and quality.
func (e *Encoder) SetComplexity(c int) error {
	if e.h == nil {
		return ErrUnavailable
	}
	if rc := int(C.cho_set_complexity(e.lib.h, e.enc(), C.int(c))); rc < 0 {
		return &OpusError{Code: rc, Func: "opus_encoder_ctl(OPUS_SET_COMPLEXITY)"}
	}
	return nil
}

// SetSignal hints at the kind of signal (OPUS_SET_SIGNAL):
// SignalVoice biases the mode choice towards LPC/Hybrid.
func (e *Encoder) SetSignal(sig Signal) error {
	if e.h == nil {
		return ErrUnavailable
	}
	if rc := int(C.cho_set_signal(e.lib.h, e.enc(), C.int(sig))); rc < 0 {
		return &OpusError{Code: rc, Func: "opus_encoder_ctl(OPUS_SET_SIGNAL)"}
	}
	return nil
}

// Encode encodes one frame: pcm is interleaved, its length a multiple of the
// channel count, frame_size = len(pcm)/channels (allowed durations
// 2.5/5/10/20/40/60 ms, 2.5 ms only in AppLowDelay mode; otherwise
// OPUS_BAD_ARG). data is the output buffer; 4000 bytes is enough for any packet.
// It returns the packet length in bytes.
func (e *Encoder) Encode(pcm []int16, data []byte) (int, error) {
	if e.h == nil {
		return 0, ErrUnavailable
	}
	if len(pcm) == 0 || len(pcm)%e.channels != 0 {
		return 0, fmt.Errorf("opus: Encode: pcm=%d samples, not a multiple of %d channels", len(pcm), e.channels)
	}
	if len(data) == 0 {
		return 0, fmt.Errorf("opus: Encode: empty output buffer")
	}
	n := int(C.cho_encode(e.lib.h, e.enc(),
		(*C.int16_t)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)/e.channels),
		(*C.uchar)(unsafe.Pointer(&data[0])), C.int32_t(len(data))))
	if n < 0 {
		return 0, &OpusError{Code: n, Func: "opus_encode"}
	}
	return n, nil
}

// Close frees the encoder (opus_encoder_destroy).
func (e *Encoder) Close() error {
	if e == nil || e.h == nil {
		return nil
	}
	C.cho_enc_destroy(e.lib.h, e.enc())
	e.h = nil
	return nil
}
