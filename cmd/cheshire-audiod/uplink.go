// uplink.go: which channel the hub hears.
package main

import (
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// beamGain: the pm3 beam is about 1.4 times louder than the AEC output, and AEC goes upstream ×5: ×3.5 keeps
// the old scale (the hub's VAD, Opus and the voiceprint from the same PCM are untouched: they are on the speech channel).
const beamGain = 3.5

// beamUplink is what goes to the hub while the speaker plays nothing itself: the pm3 array beam instead of
// AEC. Recordings of live bedroom turns (Midi, 2026-12-01, with a TV): AEC eats the beginnings
// of words («выключи» → «включи», "turn off" → "turn on"), the noise reducer on top of it breaks the phrase («когда заседание ФРС» →
// «до свидания в ПрС»), while on pm3 both phrases are right. AEC is only needed against our own sound:
// when the speaker plays, the old channel goes upstream (AEC or the noise reducer). VAD, the spotters, the command
// model, the PCM preroll and the voiceprint stay on the speech channel.
func (e *engine) beamUplink(b *tickBuffers, uplink []float32) []float32 {
	if !e.uplinkBeam || e.sound.any {
		return uplink
	}
	pm3, err := b.out.get(yevil.OutputProcessedMic, 3)
	if err != nil || len(pm3) == 0 {
		return uplink
	}
	if cap(e.beamBuf) < len(pm3) {
		e.beamBuf = make([]float32, len(pm3))
	}
	e.beamBuf = e.beamBuf[:len(pm3)]
	for i, v := range pm3 {
		e.beamBuf[i] = v * beamGain
	}
	return e.beamBuf
}
