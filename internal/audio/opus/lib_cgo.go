//go:build cgo && linux && arm

// Loading libopus and parsing packets without a codec instance. libopus is not
// linked at build time: the station firmware does not have it, we bring our own in
// /data/cheshire/lib (design.md §8); dlsym in shim.c resolves the symbols (the
// internal/audio/yevil pattern).

package opus

/*
#cgo LDFLAGS: -ldl
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

// Library is libopus loaded with dlopen.
type Library struct {
	h *C.struct_opus_lib
}

// Open loads libopus with dlopen(RTLD_NOW|RTLD_LOCAL): every symbol is
// resolved at once, so a version mismatch shows at Open, not on the first frame.
// path == "" tries DefaultSearchPaths until the first success.
func Open(path string) (*Library, error) {
	if path == "" {
		var errs []string
		for _, p := range DefaultSearchPaths {
			lib, err := openPath(p)
			if err == nil {
				return lib, nil
			}
			errs = append(errs, err.Error())
		}
		return nil, fmt.Errorf("opus: libopus not found: %s", strings.Join(errs, "; "))
	}
	return openPath(path)
}

func openPath(path string) (*Library, error) {
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	buf := make([]byte, 512)
	l := C.cho_open(cp, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	if l == nil {
		return nil, fmt.Errorf("%s: %s", path, cstr(buf))
	}
	return &Library{h: l}, nil
}

// Close unloads the library (dlclose). Every Encoder/Decoder created from it
// must be closed before.
func (l *Library) Close() error {
	if l == nil || l.h == nil {
		return nil
	}
	C.cho_close(l.h)
	l.h = nil
	return nil
}

// PacketSamples is the packet duration in samples at the given rate
// (opus_packet_get_nb_samples), without a decoder instance.
func (l *Library) PacketSamples(packet []byte, sampleRate int) (int, error) {
	if l.h == nil {
		return 0, ErrUnavailable
	}
	if len(packet) == 0 {
		return 0, fmt.Errorf("opus: PacketSamples: empty packet")
	}
	n := int(C.cho_pkt_samples(l.h, (*C.uchar)(unsafe.Pointer(&packet[0])),
		C.int32_t(len(packet)), C.int32_t(sampleRate)))
	if n < 0 {
		return 0, &OpusError{Code: n, Func: "opus_packet_get_nb_samples"}
	}
	return n, nil
}

// PacketFrames is the number of Opus frames in a packet (opus_packet_get_nb_frames).
func (l *Library) PacketFrames(packet []byte) (int, error) {
	if l.h == nil {
		return 0, ErrUnavailable
	}
	if len(packet) == 0 {
		return 0, fmt.Errorf("opus: PacketFrames: empty packet")
	}
	n := int(C.cho_pkt_frames(l.h, (*C.uchar)(unsafe.Pointer(&packet[0])),
		C.int32_t(len(packet))))
	if n < 0 {
		return 0, &OpusError{Code: n, Func: "opus_packet_get_nb_frames"}
	}
	return n, nil
}

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
