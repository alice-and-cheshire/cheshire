// vad_model.go: Yandex's neural end-of-phrase detector.
package main

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// Phrases of the vad model: words.txt contains <speech_finished>=0 and <speech_started>=1,
// and phrase_id is one higher; confirmed with a PCM probe on the Midi on 2026-11-22.
const (
	vadPhraseFinished = 1
	vadPhraseStarted  = 2
)

// vadHangover is how much silence after the model's "end of speech" confirms the end of the phrase.
// The model answers any pause: «Алиса, запомни мой голос, | меня зовут …» ("Alice, remember my voice, | my name is …") was closed
// at the comma after 1.8 s, and the name never reached the hub (Mini, 2026-11-29). New speech in this window
// (speech_started) cancels the end; 600 ms is a pause in a list, but not yet the end of an utterance.
const vadHangover = 600 * time.Millisecond

// feedModelVAD feeds one period of AEC speech to the model. The end of speech closes the turn only
// if RMS has already heard a command: a lone «Алиса» waits for the pause after the word.
func (e *engine) feedModelVAD(speech []float32) {
	if e.vad == nil || len(speech) == 0 || e.sound.tts || e.turn == nil || e.muted {
		return
	}
	e.vadFeed = dsp.ToInt16(e.vadFeed, speech)
	if _, err := e.vad.Submit(e.vadFeed); err != nil {
		e.fault("neural VAD", err, false)
		return
	}
	if err := drainSpotter(e.vad, func(ev yevil.Event) bool {
		if !ev.IsConfirmedActivation() {
			return false
		}
		phrase, err := e.vad.PhraseID()
		if err != nil {
			e.fault("neural VAD phrase", err, false)
			return true
		}
		switch phrase {
		case vadPhraseStarted:
			e.log.Debug("neural VAD: speech started", "turn", e.turn.ID())
			e.vadEndAt = time.Time{} // they started talking again: the pause was inside the phrase
		case vadPhraseFinished:
			e.log.Debug("neural VAD: speech finished", "turn", e.turn.ID(), "command_heard", e.turn.CommandHeard())
			if e.turn.CommandHeard() && e.vadEndAt.IsZero() {
				e.vadEndAt = e.clock().Add(e.vadHangover)
			}
		}
		return false
	}); err != nil {
		e.fault("neural VAD", err, false)
	}
	if !e.vadEndAt.IsZero() && e.turn != nil && !e.clock().Before(e.vadEndAt) {
		e.endTurn(stationv1.EndReason_END_REASON_SILENCE, turn.DetectorNeuralVAD)
	}
}
