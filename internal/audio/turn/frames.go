// Package turn is one listening turn of the station: from the wake word (or a
// hub command) to the end of the phrase. Speech comes on the VQE channel (16 kHz mono, period
// 16–32 ms), is cut into 20 ms frames (320 samples, a valid Opus length) and
// goes upstream as AudioFrame. Between turns the frames collect in the Preroll: wake
// flushes it first, so the hub gets «Алиса…» whole.
//
// The VAD is adaptive: the noise floor is the lower envelope (vad.NextFloor), speech = RMS >
// max(floor×Ratio, minimum). A false continuation costs extra seconds before the answer,
// a false end of phrase forces the person to repeat all of it: we err on the side of
// continuation.
//
// A turn belongs to the audio thread: the package takes no locks and knows nothing about IPC;
// the engine feeds it periods and decides itself what to do with the end of the turn.
package turn

import (
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
)

const (
	FrameSamples = 320 // 20 ms @ 16 kHz
	FrameMs      = 20
)

// Encoder encodes one 20 ms frame (320 samples @16 kHz) into a packet.
// The packet must be a copy: it lives in the queue and in the preroll.
type Encoder interface {
	Encode(pcm []int16) ([]byte, error)
}

// Cutter collects speech samples and cuts them into frames of 320.
type Cutter struct {
	pcm []int16
}

// Push appends a period of speech and adds the finished frames to frames. An encoding
// error leaves the uncut tail in the buffer.
func (c *Cutter) Push(speech []float32, frames [][]byte, enc Encoder) ([][]byte, error) {
	for _, v := range speech {
		c.pcm = append(c.pcm, dsp.Clamp16(v))
	}
	for len(c.pcm) >= FrameSamples {
		pkt, err := enc.Encode(c.pcm[:FrameSamples])
		if err != nil {
			return frames, err
		}
		frames = append(frames, pkt)
		// shift left by one frame without allocations
		n := copy(c.pcm, c.pcm[FrameSamples:])
		c.pcm = c.pcm[:n]
	}
	return frames, nil
}

// Packet is a preroll packet and the RMS of its period. A turn is armed by speech in the
// preroll (live case 2026-10-26: «Алиса, включи подсветку» fit entirely
// into the preroll, the turn closed with NO_SPEECH, and the ring went dark instead of
// "thinking" while whisper heard the phrase and the hub answered), and the hub gets the RMS
// of the first frames for its end-of-phrase detector.
type Packet struct {
	Data []byte
	RMS  uint32
}

// Preroll is the tail of the last packets between turns (a FIFO limited to Max).
type Preroll struct {
	pkts []Packet
	Max  int
}

// NewPreroll returns a ring of prerollMs (at least one frame).
func NewPreroll(prerollMs int) Preroll {
	return Preroll{Max: max(prerollMs/FrameMs, 1)}
}

// Push adds a packet with the RMS of its period; the oldest are evicted.
func (r *Preroll) Push(pkt []byte, rms uint32) {
	r.pkts = append(r.pkts, Packet{Data: pkt, RMS: rms})
	if len(r.pkts) > r.Max {
		copy(r.pkts, r.pkts[len(r.pkts)-r.Max:])
		r.pkts = r.pkts[:r.Max]
	}
}

// Drain returns what has accumulated and clears the ring.
func (r *Preroll) Drain() []Packet {
	out := r.pkts
	r.pkts = nil
	return out
}

// Len is the number of packets in the ring.
func (r *Preroll) Len() int { return len(r.pkts) }

// ListenPrerollFrames is the preroll of a turn without a wake word: 300 ms.
//
// Before such a turn the microphone held the tail of the station's own answer. In the
// preroll it looked like speech and armed the VAD, and the follow-up window closed
// after 1.5 s instead of the proper seconds, sending our own voice to whisper
// as well (live case 2026-11-06). Only a short piece is kept, in case
// the person started before the command arrived, and it does not count as
// speech.
const ListenPrerollFrames = 15

// ListenPreroll is the preroll of a turn without a wake word; RMS 0 arms neither the VAD nor
// the hub's detector.
func ListenPreroll(pkts []Packet) []Packet {
	if n := len(pkts) - ListenPrerollFrames; n > 0 {
		pkts = pkts[n:]
	}
	for i := range pkts {
		pkts[i].RMS = 0
	}
	return pkts
}
