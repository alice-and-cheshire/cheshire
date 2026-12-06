// pairing.go pairs the speaker from the hub UI (session.PairingHandler). A speaker without a token (or with
// a revoked one) gets a six-digit code from the hub: the clock shows it as scrolling text, the hub's voice
// says it once, the action button repeats it. An admin enters the code in the UI, the hub sends a token,
// which goes into the identity file (atomically and through to the disk: internal/station/identity), the code leaves
// the clock, and the session reconnects with the token. A rotated token arrives the same way.
package main

import (
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/identity"
	"github.com/alice-and-cheshire/cheshire/internal/station/ringtone"
)

// pairingState is what the speaker knows about its pairing. Under mu: the code comes from the session goroutine,
// the button from its own.
type pairingState struct {
	mu   sync.Mutex
	code string
	// voice/rate is the voice of the code from the hub; nil if there is none (a hub without synthesis, or not sent yet).
	voice []int16
	rate  uint32
	// voiced is the code whose voice has already played: the hub repeats the code as a pulse and after
	// a reconnect, and the speaker must not say it every half minute.
	voiced string
}

// PairingCode is the pairing code from the hub: on the clock and, the first time for this code, by voice.
func (d *daemon) PairingCode(pc *stationv1.PairingCode) {
	validFor := pc.GetValidFor().AsDuration()
	d.clock.Display(&stationv1.DisplayShow{Text: pairingText(pc.GetCode()), Scroll: true,
		DurationMs: int32(validFor / time.Millisecond)})
	p := &d.pairing
	p.mu.Lock()
	fresh := p.code != pc.GetCode()
	p.code = pc.GetCode()
	if fresh {
		p.voice, p.voiced = nil, ""
	}
	if pcm := pcmFromBytes(pc.GetVoice()); len(pcm) > 0 {
		p.voice, p.rate = pcm, pc.GetVoiceFormat().GetSampleRate()
	}
	speak := p.voice != nil && p.voiced != p.code
	if speak {
		p.voiced = p.code
	}
	p.mu.Unlock()
	if fresh {
		// The code goes to the local log: on a Mini without a display and without the hub's voice there is nowhere else to get it.
		d.log.Info("pairing: approve this code in the hub web UI", "code", pc.GetCode(), "valid_for", validFor)
	}
	if speak {
		d.repeatPairingCode()
	}
}

// repeatPairingCode plays the code's voice again (the action button, while the speaker waits to be paired); false if
// the speaker is not waiting to be paired or there is no voice.
func (d *daemon) repeatPairingCode() bool {
	p := &d.pairing
	p.mu.Lock()
	pcm, rate := p.voice, p.rate
	waiting := p.code != ""
	p.mu.Unlock()
	if !waiting || pcm == nil {
		return false
	}
	if rate == 0 {
		rate = ringtone.Rate
	}
	d.playPCM(pcm, rate)
	return true
}

// NewToken is the token from the hub (pairing approved; in a live session the hub no longer sends it, but the firmware
// accepts it too): into the identity file, the code off the clock.
func (d *daemon) NewToken(t *stationv1.StationToken) error {
	d.endPairing()
	d.log.Info("hub issued a station token", "name", t.GetStationName(), "room", t.GetRoom(), "file", d.tokenFile)
	if d.tokenFile == "" {
		return nil
	}
	return identity.Save(d.tokenFile, t.GetToken())
}

// endPairing: the speaker no longer waits to be paired: the code leaves the clock (if it was there).
func (d *daemon) endPairing() {
	p := &d.pairing
	p.mu.Lock()
	was := p.code != ""
	p.code, p.voice, p.voiced = "", nil, ""
	p.mu.Unlock()
	if was {
		d.clock.Display(&stationv1.DisplayShow{DurationMs: 1})
	}
}

// pairingText formats the code for scrolling text: "123-456", in threes, as the voice says it.
func pairingText(code string) string {
	if len(code) == 6 {
		return code[:3] + "-" + code[3:]
	}
	return code
}

// pcmFromBytes converts S16LE to samples; an odd trailing byte is dropped.
func pcmFromBytes(b []byte) []int16 {
	if len(b) < 2 {
		return nil
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	return out
}
