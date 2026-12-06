package output

import (
	"errors"
	"fmt"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// Decoder: Opus packet → 48 kHz stereo PCM. Behind the interface is opus.Decoder on
// the station (cgo), a fake in tests.
type Decoder interface {
	Decode(packet []byte, pcm []int16) (int, error)
}

// NewDecoder is the decoder factory (injected when the engine is assembled).
type NewDecoder func(rate, chans int) (Decoder, error)

// ErrOddLength: an S16LE frame of odd length; the hub sent a partial sample.
var ErrOddLength = errors.New("playback: odd S16LE frame length")

// frameFormat says how to turn a stream frame into mixer PCM: Opus (dec != nil),
// 48 kHz stereo PCM (pcm48) or 24 kHz mono PCM (the default, TTS/earcon) through
// the stream's interpolator up.
type frameFormat struct {
	dec   Decoder
	pcm48 bool
	up    *upsampler
}

// decode returns the frame's PCM for the mixer; last is the last frame of the stream (the interpolator tail).
// The 24 kHz result lives until the next frame of the same stream.
func (f frameFormat) decode(data []byte, last bool) ([]int16, error) {
	switch {
	case f.dec != nil:
		buf := make([]int16, FrameSize*Channels)
		n, err := f.dec.Decode(data, buf)
		if err != nil {
			return nil, fmt.Errorf("opus decode: %w", err)
		}
		return buf[:n*Channels], nil
	case f.pcm48:
		return DecodeS16LE(data)
	default:
		if len(data)%2 != 0 {
			return nil, ErrOddLength
		}
		up := f.up
		if up == nil { // frame of an unknown stream: the mixer rejects it anyway
			up = newUpsampler()
		}
		return up.Push(data, last), nil
	}
}

// DecodeS16LE turns the hub's bytes into int16.
func DecodeS16LE(b []byte) ([]int16, error) {
	if len(b)%2 != 0 {
		return nil, ErrOddLength
	}
	return pcmle.DecodeInt16(b), nil
}

// Scale applies volume v (0..1) with saturation, in place.
func Scale(pcm []int16, v float64) {
	if v == 1 {
		return
	}
	for i := range pcm {
		x := float64(pcm[i]) * v
		if x > 32767 {
			x = 32767
		} else if x < -32768 {
			x = -32768
		}
		pcm[i] = int16(x)
	}
}
