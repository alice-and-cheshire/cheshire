// Package opus wraps the open Opus codec (libopus) through cgo and dlopen,
// following internal/audio/yevil (design.md §8).
//
// Firmware .50 has no libopus: it is an open codec the stock firmware does not ship,
// so we bring our own library to the station as a bundle in /data/cheshire/lib
// and load it at run time with dlopen(RTLD_NOW|RTLD_LOCAL): the build
// needs neither libopus nor its headers, and there is one binary for every environment.
//
// Like yevil, the implementation is built only for the station (cgo && linux &&
// arm, files *_cgo.go and shim.c); other platforms get a stub: the whole API
// is present, Open returns ErrUnavailable, and `go test ./...` stays
// green. Live codec tests run on the station (or in an armhf environment with
// libopus), not on the dev machine: a darwin build would test a different
// libopus than the one that ships to the station.
//
// The target use is the station's voice channel (design.md §4.4, §6.1):
// Opus 16 kHz mono, 20 ms frames, ~24 kbit/s:
//
//	lib, _ := opus.Open("")                             // /data/cheshire/lib/libopus.so.0 on the station
//	enc, _ := lib.NewEncoder(16000, 1, 320, AppVoip)   // 20 ms mono
//	enc.SetBitrate(24000)
//	enc.SetComplexity(8)
//	n, _ := enc.Encode(pcm320, buf)                     // packet ≤ 1275 bytes, a 4000 buffer is enough
//
// Inband FEC and packet loss concealment (PLC) are not wrapped: they never had a single
// consumer, and a wrapper nobody exercises only adds symbols that
// must be present in every libopus build.
//
// Concurrency: separate codec instances are independent, but one instance
// must not be used from two threads at once. audiod keeps encoding
// on the locked capture thread (design.md §10).
package opus

import (
	"errors"
	"fmt"
)

// DefaultSearchPaths is where Open("") looks for libopus, in order: first our
// bundle on the station, then names for dlopen to look up in the OS paths (LD_LIBRARY_PATH
// and system directories), and the dev machine's home library.
var DefaultSearchPaths = []string{
	"/data/cheshire/lib/libopus.so.0",   // our bundle on the station (design.md §8)
	"libopus.so.0",                      // dlopen searches the OS paths
	"libopus.0.dylib",                   // macOS, if in DYLD_LIBRARY_PATH
	"/opt/homebrew/lib/libopus.0.dylib", // dev machine: brew (dyld does not find it by itself)
	"libopus.so",
}

// ErrUnavailable: the platform is not the station (needs linux/arm + cgo) or the
// library is not loaded: the whole API is present but does not work.
var ErrUnavailable = errors.New("opus: unavailable on this platform (needs linux/arm + cgo)")

// Application is the coding mode (opus_defines.h). The values are passed to
// opus_encoder_create as is.
type Application int

const (
	// AppVoip is the speech mode: best voice quality at a low bitrate
	// (OPUS_APPLICATION_VOIP). For the station's voice channel.
	AppVoip Application = 2048
	// AppAudio is the music/sound mode (OPUS_APPLICATION_AUDIO).
	AppAudio Application = 2049
	// AppLowDelay is the minimum delay mode (OPUS_APPLICATION_RESTRICTED_LOWDELAY).
	AppLowDelay Application = 2051
)

// Signal is a hint to the encoder about the kind of signal (OPUS_SET_SIGNAL).
type Signal int

const (
	// SignalVoice: the signal is speech; biases the mode choice towards LPC/Hybrid.
	SignalVoice Signal = 3001
	// SignalMusic: the signal is music; biases the choice towards MDCT.
	SignalMusic Signal = 3002
)

// OpusError is a negative libopus return code (opus_defines.h). The error
// text is our own, by code; Func is the C function or ctl that returned it.
type OpusError struct {
	Code int    // libopus code, always < 0
	Func string // for example "opus_encode" or "opus_encoder_ctl(OPUS_SET_BITRATE)"
}

func (e *OpusError) Error() string {
	return "opus: " + e.Func + ": " + errText(e.Code)
}

func errText(code int) string {
	switch code {
	case -1:
		return "bad argument (OPUS_BAD_ARG)"
	case -2:
		return "buffer too small (OPUS_BUFFER_TOO_SMALL)"
	case -3:
		return "internal codec error (OPUS_INTERNAL_ERROR)"
	case -4:
		return "corrupted packet (OPUS_INVALID_PACKET)"
	case -5:
		return "not supported by this libopus build (OPUS_UNIMPLEMENTED)"
	case -6:
		return "request not valid in the current state (OPUS_INVALID_STATE)"
	case -7:
		return "out of memory (OPUS_ALLOC_FAIL)"
	default:
		return fmt.Sprintf("code %d", code)
	}
}

// Library, Encoder and Decoder are declared separately in each build: in cgo
// (lib_cgo.go, encoder_cgo.go, decoder_cgo.go) they hold the libopus handles,
// in the stub (stub.go) they are empty, so that on the dev machine the type carries no pointers
// nobody touches.
