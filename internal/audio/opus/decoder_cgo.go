//go:build cgo && linux && arm

// Opus decoder (in audiod: the MEDIA stream, 48 kHz stereo).

package opus

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// Decoder is a decoder instance (OpusDecoder). One instance per stream.
type Decoder struct {
	lib      *Library
	h        unsafe.Pointer // *C.OpusDecoder
	channels int
}

// NewDecoder creates a decoder (opus_decoder_create). Rate and channels must
// match the encoder's parameters (16 kHz mono for the voice channel).
func (l *Library) NewDecoder(sampleRate, channels int) (*Decoder, error) {
	if l.h == nil {
		return nil, ErrUnavailable
	}
	var cerr C.int
	d := C.cho_dec_create(l.h, C.int32_t(sampleRate), C.int(channels), &cerr)
	if d == nil {
		return nil, &OpusError{Code: int(cerr), Func: "opus_decoder_create"}
	}
	return &Decoder{lib: l, h: unsafe.Pointer(d), channels: channels}, nil
}

func (d *Decoder) dec() *C.OpusDecoder { return (*C.OpusDecoder)(d.h) }

// Decode decodes a packet into pcm (interleaved; the buffer is a multiple of the channel
// count and at least the packet duration). It returns samples per channel;
// the useful data is pcm[:n*channels].
func (d *Decoder) Decode(packet []byte, pcm []int16) (int, error) {
	if d.h == nil {
		return 0, ErrUnavailable
	}
	if len(pcm) == 0 || len(pcm)%d.channels != 0 {
		return 0, fmt.Errorf("opus: Decode: pcm=%d samples, not a multiple of %d channels", len(pcm), d.channels)
	}
	if len(packet) == 0 {
		return 0, fmt.Errorf("opus: Decode: empty packet")
	}
	n := int(C.cho_decode(d.lib.h, d.dec(),
		(*C.uchar)(unsafe.Pointer(&packet[0])), C.int32_t(len(packet)),
		(*C.int16_t)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)/d.channels)))
	if n < 0 {
		return 0, &OpusError{Code: n, Func: "opus_decode"}
	}
	return n, nil
}

// Close frees the decoder (opus_decoder_destroy).
func (d *Decoder) Close() error {
	if d == nil || d.h == nil {
		return nil
	}
	C.cho_dec_destroy(d.lib.h, d.dec())
	d.h = nil
	return nil
}
