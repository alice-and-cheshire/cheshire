// turnrx.go — receiving a turn: audio, the end of the phrase and starting the answer in its own goroutine.
package hub

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/endspeech"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
)

// uplinkFrameGran — an uplink frame (20 ms) in Opus's 48 kHz time: the multiplexer accumulates the
// granule position from them.
const uplinkFrameGran = 960

// turnOpen — what the turn opened with (for the journal).
type turnOpen struct {
	start    string
	wakeWord string
	bargeIn  bool
	doa      *float64
	caScore  *float32 // the word's counter-activation; nil if the speaker did not send it
	// inFollowup — a wake while the agent waited for a reply (stationConn.awaitingReply).
	inFollowup bool
}

// turnRx — the audio of one turn. The hub does not decide alone (internal/hub/endspeech): whoever
// is first closes the turn, the speaker's local VAD (a quiet room) or the hub (noise: background
// peaks do not keep the turn open).
type turnRx struct {
	id     uint32
	open   turnOpen
	at     time.Time
	ogg    *speech.OggMuxer
	buf    *bytes.Buffer
	frames int // frames with speech: the Ogg headers are in the buffer even without them
	es     *endspeech.Detector
	// level — the voice loudness so far; the phrase dispute reads it from another goroutine.
	level atomic.Uint32
	// lost — another speaker took the phrase: there is nothing to answer, however the turn closes.
	lost bool
}

// replyRun — an answer running in its own goroutine.
type replyRun struct {
	turn   uint32
	cancel context.CancelCauseFunc
	done   chan struct{}
	// expect — the agent asked something back; after playback the follow-up window opens. It is set
	// BEFORE the last marker: PlaybackFinished comes only after it, so the loop does not see a stale
	// value.
	expect atomic.Bool
	// unlimited — open the window even beyond maxFollowupDepth: voice recording asks for phrases by
	// itself and is limited by its own counter (speaker.go).
	unlimited atomic.Bool
}

// beginTurn — a new turn: the previous answer is cancelled entirely, together with the model
// request and synthesis (barge-in, design §5.1). cause — why (the previous turn's cancel_reason).
func (c *stationConn) beginTurn(id uint32, cause error, open turnOpen) {
	c.cancelReply(cause)
	c.sess.answerEnded(true)
	// The previous answer is no longer "playing": the speaker listens to the new turn.
	c.sess.Live().Finished()
	buf := &bytes.Buffer{}
	ogg, err := speech.NewOggMuxer(buf, 16000)
	if err != nil {
		c.h.log.Error("ogg", "err", err)
		c.rx = nil
		return
	}
	c.rx = &turnRx{id: id, open: open, at: time.Now(), ogg: ogg, buf: buf, es: endspeech.New(c.h.loop.endSilence)}
}

func (c *stationConn) cancelReply(cause error) {
	if c.reply != nil {
		c.reply.expect.Store(false)
		c.reply.cancel(cause)
	}
}

// enterWakeRound — a turn opened by the word enters the phrase dispute with other speakers.
func (c *stationConn) enterWakeRound() {
	rx := c.rx
	if rx == nil {
		return
	}
	c.h.loop.arb.enter(wakeEntrant{
		device: c.sess.st.DeviceID,
		at:     time.Now(),
		level:  rx.level.Load,
		ca:     rx.open.caScore,
		lose: func() {
			select {
			case c.lost <- rx.id:
			default: // the loop ended together with the session, and a live one drains the channel at once
			}
		},
	})
}

// onLostRound — another speaker took the phrase. Usually the person is still talking: the turn
// closes without recognition and the ring goes dark. If the turn has already closed by itself (a
// network hiccup), the answer is withdrawn.
func (c *stationConn) onLostRound(turn uint32) {
	switch {
	case c.rx != nil && c.rx.id == turn:
		c.rx.lost = true
		c.h.metrics.Turns().AddTurnCancel(c.ctx, c.sess.st.Name, errArbiterLost.Error())
		c.sendAsync(&stationv1.Command{
			CommandId: cmdStopListen,
			Kind: &stationv1.Command_StopListening{StopListening: &stationv1.StopListening{
				TurnId: turn,
				Reason: stationv1.EndReason_END_REASON_CANCELLED,
			}},
		})
	case c.reply != nil && c.reply.turn == turn:
		c.cancelReply(errArbiterLost)
		go stopTTS(c.sess)
	}
}

// shutdown — the session ended: there is nobody left to speak the turn to.
func (c *stationConn) shutdown() {
	c.cancelReply(errDisconnect)
	c.rx = nil
}

func (c *stationConn) onAudio(f *stationv1.AudioFrame) {
	rx := c.rx
	// The final marker (last=true) comes without data and must not be written into Ogg: an empty
	// packet breaks the speaches decoder ("Failed to decode audio", 2026-10-25).
	if rx == nil || f.StreamId == 0 || len(f.Data) == 0 {
		return
	}
	if err := rx.ogg.WriteOpusPacket(f.Data, uplinkFrameGran); err != nil {
		c.h.log.Warn("ogg write", "err", err)
	}
	rx.frames++
	// The hub decides the end of the phrase (internal/hub/endspeech): whoever closed first, the
	// speaker's VAD or the hub. The detector silently skips old audiod without vad_rms (rms=0): the
	// speaker closes the turn.
	ended := rx.es.Frame(f.VadRms)
	rx.level.Store(rx.es.Level())
	if ended {
		c.h.log.Info("hub ended phrase", "device", c.sess.st.DeviceID, "turn", rx.id, "rms", f.VadRms)
		c.sendAsync(&stationv1.Command{
			CommandId: cmdStopListen,
			Kind: &stationv1.Command_StopListening{StopListening: &stationv1.StopListening{
				TurnId: rx.id,
				Reason: stationv1.EndReason_END_REASON_HUB_SILENCE,
			}},
		})
	}
}

func (c *stationConn) onSpeechEnded(se *stationv1.SpeechEnded) {
	rx := c.rx
	c.rx = nil
	c.followupUntil = time.Time{} // the window's turn is over, whatever it was
	if rx == nil {
		// The turn was not seen (the hub restarted in the middle of it): the speaker waits for an answer.
		if se.Reason != stationv1.EndReason_END_REASON_NO_SPEECH {
			go stopTTS(c.sess)
		}
		return
	}
	// The final page with EOS: without Close() the tail stays in the buffer and the Ogg breaks off in
	// the middle of a page; speaches sometimes decodes it, sometimes not (2026-10-25).
	if err := rx.ogg.Close(); err != nil {
		c.h.log.Warn("ogg close", "err", err)
	}
	detector, by := endDetector(se)
	c.h.metrics.Turns().AddTurnEnd(c.ctx, c.sess.st.Name, detector, by)
	c.h.log.Debug("turn volume", "device", c.sess.st.DeviceID, "turn", rx.id,
		"reason", se.Reason.String(), "floor", int(rx.es.Floor()), "voice", int(rx.es.Voice()),
		"env", rx.es.Envelope())
	// Cancelled (a button, mute, another speaker took the phrase): nothing to recognise. Likewise a
	// turn with no frames upstream, unless the speaker recognised it itself (local RNNT sends no frames).
	if se.Reason == stationv1.EndReason_END_REASON_CANCELLED || rx.lost || rx.frames == 0 && se.GetTranscript() == "" {
		go stopTTS(c.sess)
		return
	}
	noSpeech := se.Reason == stationv1.EndReason_END_REASON_NO_SPEECH
	// The window expired and nobody spoke: there is no point recognising silence, whisper fills it in
	// from the prompt and the model answers a ghost (the loop of 2026-10-26, «громкость 80» on 2026-11-02).
	if noSpeech && rx.open.start == startFollowup {
		c.h.log.Debug("follow-up: no response", "device", c.sess.st.DeviceID, "turn", rx.id)
		return
	}
	in := c.turnInput(rx, se, noSpeech)
	c.h.metrics.Turns().RecordUtterance(c.ctx, c.sess.st.Name, in.utterance)
	prev := c.reply
	ctx, cancel := context.WithCancelCause(c.ctx)
	run := &replyRun{turn: rx.id, cancel: cancel, done: make(chan struct{})}
	c.reply = run
	sess, h := c.sess, c.h
	go func() {
		defer close(run.done)
		defer cancel(nil)
		// A cancelled answer may not have finished writing to the stream: frames of two answers must not mix.
		if prev != nil {
			<-prev.done
		}
		h.turn.runTurn(ctx, sess, in, run)
	}()
}

// turnInput — the turn for the reply goroutine: audio, the speaker's transcript and everything for the journal.
func (c *stationConn) turnInput(rx *turnRx, se *stationv1.SpeechEnded, noSpeech bool) turnInput {
	now := time.Now()
	utterance := se.GetDuration().AsDuration()
	if utterance <= 0 {
		utterance = now.Sub(rx.at)
	}
	detector, _ := endDetector(se)
	in := turnInput{
		id: rx.id, ogg: rx.buf.Bytes(), noSpeech: noSpeech, local: strings.TrimSpace(se.GetTranscript()),
		start: rx.open.start, wakeWord: rx.open.wakeWord, doa: rx.open.doa, bargeIn: rx.open.bargeIn,
		followupDepth: c.followupDepth, startedAt: rx.at, endedAt: now,
		endReason: endReasonName(se.GetReason()), endDetector: detector,
		utterance: utterance, rnntDecode: se.GetRnntDecode().AsDuration(),
		voiceprint: people.DecodeVoiceprint(se.GetVoiceprint()), voiceprintModel: se.GetVoiceprintModel(),
		traits: se.GetTraits(), enhancement: se.GetSpeechEnhancement(), caScore: rx.open.caScore,
		inFollowup: rx.open.inFollowup,
	}
	if rx.frames == 0 {
		in.ogg = nil // only Ogg headers: nothing to listen to
	}
	return in
}

// endDetector — what closed the turn and who: the detector from SpeechEnded (new firmware) or by reason.
func endDetector(se *stationv1.SpeechEnded) (detector, by string) {
	by = "station"
	if se.GetReason() == stationv1.EndReason_END_REASON_HUB_SILENCE {
		by = "hub"
	}
	if d := se.GetDetector(); d != "" {
		return d, by
	}
	switch se.GetReason() {
	case stationv1.EndReason_END_REASON_HUB_SILENCE:
		return "hub", by
	case stationv1.EndReason_END_REASON_NO_SPEECH:
		return "no_speech", by
	case stationv1.EndReason_END_REASON_MAX_LENGTH:
		return "max_length", by
	case stationv1.EndReason_END_REASON_CANCELLED:
		return "cancelled", by
	case stationv1.EndReason_END_REASON_SILENCE:
		return "vad", by
	}
	return "", by
}

func endReasonName(r stationv1.EndReason) string {
	switch r {
	case stationv1.EndReason_END_REASON_SILENCE:
		return "silence"
	case stationv1.EndReason_END_REASON_NO_SPEECH:
		return "no_speech"
	case stationv1.EndReason_END_REASON_MAX_LENGTH:
		return "max_length"
	case stationv1.EndReason_END_REASON_CANCELLED:
		return "cancelled"
	case stationv1.EndReason_END_REASON_HUB_SILENCE:
		return "hub_silence"
	}
	return ""
}
