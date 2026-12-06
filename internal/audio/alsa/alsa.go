// Package alsa wraps libasound (ALSA) for the station's audio: capture from hw:0,2
// and output through the PCM "speakers".
//
// The library is loaded AT RUN TIME with dlopen/dlsym: neither the station
// firmware nor the dev machine has libasound headers, so the needed
// functions are declared here (the internal/audio/yevil pattern, docs/design.md §4.4).
// The binary is not linked against libasound, so go build and go test pass on any
// machine. The implementation is built only for the station (cgo && linux && arm,
// files *_cgo.go and shim.c): this libasound and this audio path exist nowhere
// else. On other platforms the whole API is present, but Open
// returns ErrUnavailable (like yevil/stub.go); Config validation and the
// S32 probe arithmetic (wide.go) work everywhere.
//
// Hardware limits (docs/hardware.md, "Audio" and "Audio after stopping the
// daemons (phase 4)") built into the package semantics:
//
//   - Capture: PCM "hw:0,2", 8 channels S16_LE 96000 Hz interleaved; channels
//     0–3 are the microphones, 4–7 the speaker reference (AEC). Period 3072 frames
//     (the VQE chunk), buffer 4 periods. The reference lives on ch5 (ch4 is ultrasound,
//     silent with normal sound).
//   - Output: ONLY through the PCM "speakers" (plug → softvol → dmix → hw:0,0):
//     a direct hw:0,0 does NOT feed the AEC loop, the reference in hw:0,2 stays empty.
//     The input format of speakers can be, for example, 16 kHz/2 channels;
//     plug does the conversion.
//   - snd_pcm_drain on the CAPTURE side of this driver may block forever, so
//     Capture.Close calls only snd_pcm_close; drain is used nowhere.
//   - SIGKILL of a playing client JAMS dmix UNTIL THE STATION REBOOTS: output
//     must only be stopped cleanly with Playback.Close (snd_pcm_drop +
//     snd_pcm_close); a process with open output must not be killed.
//   - XRUN (overrun/underrun, -EPIPE; suspend, -ESTRPIPE) is healed by
//     snd_pcm_recover (prepare + retry) inside Read/Write and does NOT
//     count as an error.
//
// Single thread: each Capture/Playback must be used from one
// goroutine, ALSA is not thread-safe on one PCM handle. audiod keeps
// the audio thread on runtime.LockOSThread (docs/design.md §4.4, §10).
package alsa

import (
	"errors"
	"fmt"
)

// Stock PCM names and hardware geometry (docs/hardware.md, "Audio").
const (
	// CaptureDevice is the capture: 8 channels S16_LE 96 kHz (0–3 microphones,
	// 4–7 speaker reference), period 3072 = the VQE chunk, buffer 4 periods.
	CaptureDevice = "hw:0,2"
	// PlaybackDevice is the only output path that feeds the AEC loop:
	// plug → softvol → dmix → hw:0,0. A direct hw:0,0 does not work!
	PlaybackDevice = "speakers"

	StockChannels = 8 // 4 microphones + 4 reference channels (hw:0,2)
	StockRate     = 96000
	StockPeriod   = 3072 // VQE chunk
	StockPeriods  = 4    // buffer = 4 periods
)

var (
	// ErrUnavailable: the platform is not the station (needs linux/arm + cgo), or the
	// Library is empty or already closed, so libasound is not loaded.
	ErrUnavailable = errors.New("alsa: unavailable on this platform (needs linux/arm + cgo)")
	// ErrClosed: Read/Write after Close.
	ErrClosed = errors.New("alsa: stream closed")
)

// Config holds the wanted stream parameters. It is validated before ALSA is touched
// (configuration errors do not depend on the platform).
type Config struct {
	Device       string // PCM name: "hw:0,2" (capture) / "speakers" (output)
	Channels     int    // channels, interleaved
	Rate         int    // Hz; Params returns the actual rate (set_rate_near)
	PeriodFrames int    // wanted period in frames (capture: 3072 = the VQE chunk)
	BufferFrames int    // 0 = 4 periods (stock geometry of hw:0,2)
	// Format is the sample format. S16 for the Midi (dmicarray); S32 for the Mini 1:
	// its PDM driver returns garbage in S16 (the stock firmware opens S32_LE,
	// docs/mini-port.md). Read returns int16 in both cases:
	// S32 is converted inside (the upper 16 bits are the honest scale).
	Format Format
	// WideShift is the S32→int16 shift. 16 for an MSB-aligned sample;
	// 8 for a right-aligned 24-bit sample in a 32-bit slot (Mini 1 PDM:
	// the WideRMS probe showed a silence RMS of ~9×10⁵ ≈ 2²⁰, i.e. the data sits in
	// the low bits). int16(v>>8)/32768 = v/2²³ is the honest normalisation.
	WideShift int // 0 = 16
}

// Format is an ALSA sample format.
type Format int

const (
	FormatS16LE Format = iota
	FormatS32LE
)

// ParseFormat parses the env string ("s16"/"s32").
func ParseFormat(s string) (Format, error) {
	switch s {
	case "", "s16":
		return FormatS16LE, nil
	case "s32":
		return FormatS32LE, nil
	default:
		return 0, fmt.Errorf("alsa: format %q: want s16 or s32", s)
	}
}

// Params are the actual parameters of an OPEN stream: ALSA may adjust
// the period and buffer (snd_pcm_get_params), and the rate (snd_pcm_hw_params_set_rate_near).
// Read/Write buffer sizes must be derived from these values.
type Params struct {
	PeriodFrames uint32
	BufferFrames uint32
	Rate         uint32
}

// validate rejects incomplete and contradictory configurations before ALSA.
func (c Config) validate() error {
	switch {
	case c.Device == "":
		return errors.New("alsa: Config.Device is empty")
	case c.Channels <= 0:
		return fmt.Errorf("alsa: Config.Channels = %d, want > 0", c.Channels)
	case c.Rate <= 0:
		return fmt.Errorf("alsa: Config.Rate = %d, want > 0", c.Rate)
	case c.PeriodFrames <= 0:
		return fmt.Errorf("alsa: Config.PeriodFrames = %d, want > 0", c.PeriodFrames)
	case c.BufferFrames < 0:
		return fmt.Errorf("alsa: Config.BufferFrames = %d, want >= 0 (0 = 4 periods)", c.BufferFrames)
	}
	if b := c.wantBufferFrames(); b < c.PeriodFrames {
		return fmt.Errorf("alsa: buffer of %d frames is smaller than the period %d", b, c.PeriodFrames)
	}
	return nil
}

// wantBufferFrames is the wanted buffer in frames: BufferFrames if set, otherwise
// 4 periods (stock geometry of hw:0,2, docs/hardware.md "Audio").
func (c Config) wantBufferFrames() int {
	if c.BufferFrames == 0 {
		return StockPeriods * c.PeriodFrames
	}
	return c.BufferFrames
}

// Library, Capture and Playback are declared separately in each build: in cgo
// (lib_cgo.go) they hold the libasound handles, in the stub (stub.go) only
// the fields the shared methods below read, so that on the dev machine the type
// carries no pointers nobody touches. Both builds share the same set of common
// fields: cfg and params, the wideRMS/wideMean probe, the xruns/underruns counters.

// Params returns the actual stream parameters (they may differ from Config).
func (c *Capture) Params() Params { return c.params }

// Xruns is how many times the capture has lost sound since it was opened. Read heals this
// itself and does not report an error, so nothing else shows the losses from outside.
func (c *Capture) Xruns() uint64 { return c.xruns.Load() }

// Params returns the actual stream parameters (they may differ from Config).
func (p *Playback) Params() Params { return p.params }

// Underruns is how many times the output has run dry since it was opened (snd_pcm_writei
// returned -EPIPE): the engine did not deliver sound in time, a gap or click is audible.
// Write heals this itself and does not report an error, so an underrun is visible from
// outside only here. nil (stub, stream not open) gives 0. Safe to read from
// any goroutine.
func (p *Playback) Underruns() uint64 {
	if p == nil {
		return 0
	}
	return p.underruns.Load()
}

// WideRMS returns the RMS (AC, without the DC component) and the mean of the last
// chunk read, per channel, in int32 units (S32_LE only; for
// S16 it returns nil, nil). A platform bring-up probe: a right-aligned 24-bit
// PDM sample gives ~10⁵–10⁶ in silence, while the honest int16 equivalent with a
// >>16 shift gives single digits. AC drops the large DC of the Mini microphones (the stock
// dmicarray chain carries it too). Read from the audio thread.
func (c *Capture) WideRMS() ([]float64, []float64) {
	if c.cfg.Format != FormatS32LE || len(c.wideRMS) == 0 {
		return nil, nil
	}
	return c.wideRMS[:c.cfg.Channels], c.wideMean[:c.cfg.Channels]
}
