// chime.go — short sounds instead of a voice: confirming a simple action (agent/done.go), an error
// (fallback.go) and a notification (hub/notify.go).
// The sound is built here and goes over the same live stream as speech, so the firmware knows
// nothing about it: the turn closes the same way, with the last marker, and synthesis is not needed
// and may be down.
package speechout

import (
	"encoding/binary"
	"math"
)

const (
	chimeRate       = 24000 // the live stream: PCM S16LE 24 kHz mono, as for speech
	chimePeak       = 0.25  // −12 dB from full scale: as loud as speech, not louder
	chimeFrameBytes = 9600  // 200 ms: speech frames can be longer
	chimeLeadMs     = 60    // silence before the sound: the output opens from zero, the start must not be lost
	chimeTailMs     = 60    // and after it, while the amplifier fades
)

// ChimePCM — two notes up, E and A: short, soft and unlike speech, so it is not mistaken for
// anything and does not make one listen closely. The Mini's speaker plays almost nothing below
// 300 Hz, hence the higher notes.
var ChimePCM = renderNotes([]note{{0, 110, 659.25}, {80, 170, 880}}, 250, 0.07)

// ErrorPCM — the error sound: the same notes down and longer (B → F sharp, a tritone down: "it did
// not work"). It plays when the answer could not be synthesised or recognition does not work: a
// person takes silence after a question to mean they were not heard, and repeats louder.
var ErrorPCM = renderNotes([]note{{0, 180, 493.88}, {170, 300, 369.99}}, 470, 0.12)

// NotifyPCM — the notification sound before a phrase from HA: three notes up, a bell. It differs
// from both the confirmation and the error: "I am about to say something you did not ask for".
var NotifyPCM = renderNotes([]note{{0, 120, 783.99}, {110, 120, 987.77}, {220, 260, 1318.51}}, 480, 0.09)

// note — a note of a sound: start and length in ms from the start of the body, frequency.
type note struct {
	startMs, lengthMs int
	hz                float64
}

// renderNotes — notes with an attack, exponential decay (s) and silence around a body of bodyMs,
// normalised to chimePeak, straight into the live stream's S16LE.
func renderNotes(notes []note, bodyMs int, decay float64) []byte {
	const (
		attack   = 0.004 // s: an instant start clicks
		fade     = 0.02  // s: the end of the note to zero, otherwise a click
		overtone = 0.2   // an octave up: without it a pure sine sounds like a buzzer
	)
	samples := func(ms int) int { return chimeRate * ms / 1000 }
	mix := make([]float64, samples(chimeLeadMs+bodyMs+chimeTailMs))
	for _, n := range notes {
		start, length := samples(chimeLeadMs+n.startMs), samples(n.lengthMs)
		for i := range length {
			if start+i >= len(mix) {
				break
			}
			t := float64(i) / chimeRate
			left := float64(length-i) / chimeRate
			env := math.Min(1, t/attack) * math.Exp(-t/decay) * math.Min(1, left/fade)
			phase := 2 * math.Pi * n.hz * t
			mix[start+i] += env * (math.Sin(phase) + overtone*math.Sin(2*phase))
		}
	}
	peak := 0.0
	for _, v := range mix {
		peak = math.Max(peak, math.Abs(v))
	}
	out := make([]byte, 0, 2*len(mix))
	for _, v := range mix {
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(v/peak*chimePeak*math.MaxInt16)))
	}
	return out
}
