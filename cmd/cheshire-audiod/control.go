// control.go: cheshired's commands and the life of a turn: open on a word or on
// a command, close, mute. Everything runs on the audio thread.
package main

import (
	"time"

	"sync"

	"google.golang.org/protobuf/types/known/durationpb"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
)

// controlQueue carries commands from the IPC thread to the audio thread. It blocks neither
// side: IPC does not wait for a tick, the audio thread does not wait for IPC.
type controlQueue struct {
	mu  sync.Mutex
	fns []func()
}

func (q *controlQueue) post(f func()) {
	q.mu.Lock()
	q.fns = append(q.fns, f)
	q.mu.Unlock()
}

// drain executes what has accumulated, in order of arrival.
func (q *controlQueue) drain() {
	q.mu.Lock()
	fns := q.fns
	q.fns = nil
	q.mu.Unlock()
	for _, f := range fns {
		f()
	}
}

// applyControl runs cheshired's commands that arrived since the last tick.
func (e *engine) applyControl() { e.ctrl.drain() }

// The turn ID contract (shared with cheshired): audiod numbers wake word turns
// with its own counter from 1, wrapping below listenIDBase; Listen does not
// reset it. Turns opened by cheshired (button, follow-up, the hub's
// StartListening) come into Listen with IDs from listenIDBase and are taken as is. Listen
// used to overwrite audiod's counter, and turns from the two sources collided by ID.
// The uplink stream_id follows the same rule.
const listenIDBase = 1 << 30

// nextWakeID returns the ID of a new wake word turn (also the stream_id of its uplink).
func (e *engine) nextWakeID() uint32 {
	e.wakeSeq++
	if e.wakeSeq >= listenIDBase {
		e.wakeSeq = 1
	}
	return e.wakeSeq
}

// applyConfig applies an AudioConfig from cheshired (it changes only the parameters of the next turns).
func (e *engine) applyConfig(c *devicev1.AudioConfig) {
	e.ctrl.post(func() {
		if c.PrerollMs > 0 {
			e.cfg.PrerollMs = int(c.PrerollMs)
			e.preroll.Max = turn.NewPreroll(e.cfg.PrerollMs).Max
		}
		if c.EndSilenceMs > 0 {
			e.cfg.EndSilenceMs = int(c.EndSilenceMs)
		}
		if c.MaxUtteranceMs > 0 {
			e.cfg.MaxMs = int(c.MaxUtteranceMs)
		}
	})
}

// SetMute: the microphone is off: the turn is closed, the spotter is not fed.
func (e *engine) SetMute(m bool) {
	e.ctrl.post(func() {
		e.muted = m
		if m {
			e.endTurn(stationv1.EndReason_END_REASON_CANCELLED, turn.DetectorCancelled)
		}
	})
}

// StartListening is a turn without a wake word (the hub's follow-up window, the button). windowMs is the
// turn's give-up: how long to wait for speech before NO_SPEECH (for follow-up it is the hub's window, for
// the button the engine default). The ID comes from cheshired, as is (see listenIDBase).
func (e *engine) StartListening(reason stationv1.ListenReason, turnID, streamID uint32, windowMs uint32) {
	e.ctrl.post(func() { e.startListening(reason, turnID, streamID, windowMs) })
}

func (e *engine) startListening(reason stationv1.ListenReason, turnID, streamID uint32, windowMs uint32) {
	if e.muted {
		return
	}
	if turnID < listenIDBase {
		e.log.Debug("listen: turn id below the cheshired range, using it as is", "turn", turnID)
	}
	if e.turn != nil {
		e.turn.Supersede()
	}
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Listening{Listening: &stationv1.ListeningStarted{
		TurnId: turnID, StreamId: streamID, Reason: reason,
	}}})
	e.vadEndAt = time.Time{}
	_ = e.takePrerollPCM() // for a turn without a wake word, the preroll holds the tail of our own answer
	e.turn = turn.New(turn.Params{
		ID: turnID, StreamID: streamID, Now: e.clock(), Config: e.cfg, Floor: e.noiseFloor,
		Preroll: turn.ListenPreroll(e.preroll.Drain()), Listen: true, WindowMs: int(windowMs),
		KeepPCM: e.keepPCM(), Sink: e.emitFrame, Log: e.log,
	})
}

// StopListening: the hub/button closed the turn. The hub closes it on its own silence
// (END_REASON_HUB_SILENCE), the button and old hubs without a reason (CANCELLED).
func (e *engine) StopListening(turnID uint32, reason stationv1.EndReason) {
	e.ctrl.post(func() {
		if reason == stationv1.EndReason_END_REASON_UNSPECIFIED {
			reason = stationv1.EndReason_END_REASON_CANCELLED
		}
		if e.turn != nil && (turnID == 0 || e.turn.ID() == turnID) {
			e.endTurn(reason, turn.DetectorFor(reason))
		}
	})
}

// openWake is the common path of the main and extra models. Creating the turn,
// DoA and IPC are identical; the hub sees from wake_word which model fired.
func (e *engine) openWake(word string) { e.openWakeScored(word, nil) }

// openWakeScored is openWake with the word's counter-activation score (nil if there is none).
func (e *engine) openWakeScored(word string, ca *float32) {
	if e.woke {
		e.log.Debug("second wake word in the same tick ignored", "word", word)
		return
	}
	e.woke = true
	id := e.nextWakeID()
	if e.turn != nil {
		e.turn.Supersede() // pushed out by a new wake, without markers
	}
	direction, ok := e.directionDegrees()
	if ok {
		e.stats.DoA(direction)
	}
	e.stats.Wake(word)
	e.us.wake()
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Wake{Wake: &stationv1.WakeDetected{
		TurnId:       id,
		StreamId:     id,
		WakeWord:     word,
		DirectionDeg: direction,
		// The spotter does not expose its score: 0.
		BargeIn: e.sound.any,
		CaScore: ca,
	}}})
	e.vadEndAt = time.Time{}
	e.turn = turn.New(turn.Params{
		ID: id, StreamID: id, Now: e.clock(), Config: e.cfg, Floor: e.noiseFloor,
		Preroll: e.preroll.Drain(), KeepPCM: e.keepPCM(), PrerollPCM: e.takePrerollPCM(),
		Sink: e.emitFrame, Log: e.log,
	})
	// The answer was interrupted: go silent right away without waiting for the hub, the person is already talking.
	if e.sound.tts && e.stopper != nil && e.stopper.StopSpeech() {
		e.stats.Interruption()
	}
	e.log.Info("wake word confirmed", "word", word, "turn", id, "barge_in", e.sound.any)
}

// endTurn closes the current turn: the final marker, SpeechEnded (after
// local ASR, if there is one), telemetry.
func (e *engine) endTurn(reason stationv1.EndReason, det turn.Detector) {
	t := e.turn
	if t == nil {
		return
	}
	e.turn = nil
	e.vadEndAt = time.Time{}
	r, ok := t.End(reason, det, e.clock())
	if !ok {
		return
	}
	e.stats.TurnEnd(string(det))
	e.log.Info("turn ended", "turn", r.TurnID, "reason", reason.String(), "detector", string(det),
		"frames", r.Frames, "speech", r.HadSpeech, "duration_ms", r.Duration.Milliseconds())
	se := &stationv1.SpeechEnded{
		TurnId:   r.TurnID,
		Reason:   reason,
		Detector: string(det),
		Duration: durationpb.New(r.Duration),
		Frames:   r.Frames,

		SpeechEnhancement: e.nrSpeechEnhancement(),
	}
	if e.keepPCM() && len(r.PCM) > 0 {
		e.finishTurn(se, r.PCM)
		return
	}
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_SpeechEnded{SpeechEnded: se}})
}

// finishTurn hands the turn's speech to the RNNT and voiceprint threads, both work in parallel, and
// SpeechEnded goes out when both are ready or their timeouts expire. The wait runs in its own
// goroutine: the audio thread waits for neither. Only that goroutine writes the fields of se.
func (e *engine) finishTurn(se *stationv1.SpeechEnded, pcm []int16) {
	var waits []func()
	if e.asr != nil {
		waits = append(waits, e.asr.start(se, pcm))
	}
	if e.vp != nil {
		waits = append(waits, e.vp.start(se, pcm, e.noiseFloor))
	}
	go func() {
		for _, wait := range waits {
			wait()
		}
		e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_SpeechEnded{SpeechEnded: se}})
	}()
}
