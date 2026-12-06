// intonation_model.go: intonation models: end of phrase (NPU endpointing) and
// interrupting our own answer (Kaldi barge-in). The Mini has no files for them.
package main

import (
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// feedIntonationModels uses only VQE channels already read.
// Endpointing is accepted after commandHeard, so the wake tail does not close the turn.
func (e *engine) feedIntonationModels(pm0, mixed, speech []float32) {
	e.feedIntonationEndpoint(pm0, mixed)
	e.feedIntonationInterruption(speech)
}

func (e *engine) feedIntonationEndpoint(pm0, mixed []float32) {
	if e.intonation == nil || len(pm0) == 0 || len(mixed) != len(pm0) || e.sound.tts || e.turn == nil || e.muted {
		return
	}
	e.intonationFeed = dsp.Interleave2(e.intonationFeed, pm0, mixed)
	if _, err := e.intonation.Submit(e.intonationFeed); err != nil {
		e.fault("intonation", err, false)
		return
	}
	if err := drainSpotter(e.intonation, func(ev yevil.Event) bool {
		if ev.IsConfirmedActivation() && e.turn.CommandHeard() {
			e.log.Debug("intonation: end of speech", "turn", e.turn.ID())
			e.endTurn(stationv1.EndReason_END_REASON_SILENCE, turn.DetectorIntonation)
			return true
		}
		return false
	}); err != nil {
		e.fault("intonation", err, false)
	}
}

// feedIntonationInterruption: a person started talking over the answer: turn off speech, leave the music
// alone (only the stop word turns it off).
func (e *engine) feedIntonationInterruption(speech []float32) {
	if e.interruption == nil || len(speech) == 0 || !e.sound.tts {
		return
	}
	e.interruptFeed = dsp.ToInt16(e.interruptFeed, speech)
	if _, err := e.interruption.Submit(e.interruptFeed); err != nil {
		e.fault("intonation interruption", err, false)
		return
	}
	if err := drainSpotter(e.interruption, func(ev yevil.Event) bool {
		if !ev.IsConfirmedActivation() {
			return false
		}
		e.log.Info("intonation interruption confirmed")
		if e.stopper != nil && e.stopper.StopSpeech() {
			e.stats.Interruption()
		}
		return true
	}); err != nil {
		e.fault("intonation interruption", err, false)
	}
}
