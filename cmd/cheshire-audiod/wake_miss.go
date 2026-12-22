// wake_miss.go: a trace of «Алиса» attempts that opened no turn while the speaker plays music
// (issue #10: "under music it does not hear me", and the logs had nothing). Diagnostics only:
// the spotter's thresholds and the ducking stay as they are.
//
// The spotter exposes no score (no symbol of libyandex_evil returns one per frame; the only
// number is the counter-activation score, and the library computes it for a confirmed word only:
// after a SUBHIT it answers «No spotter triggered»). What it does expose are the stages of a
// word: EVENT_SUBHIT, EVENT_1ST_STAGE_HIT (Kaldi heard «Алиса», the NPU verifier is asked) and
// EVENT_REJECTION_2ND_STAGE (the verifier said no). A near miss is the furthest of these stages
// reached by a word that was never confirmed; it stands in for "the score was above a lower
// threshold but below the trigger". A stage followed by a confirmation within nearMissSettle was
// the start of a real wake, not a miss.
//
// The other way a word under music opens no turn is the own-sound guard (self_wake.go): it is
// reported the same way, kind self_playback.
//
// Both are counted in the `audio: window` line (near, wake_media, self_wake_rejected) and sent to
// cheshired as WakeMiss at most once per wakeMissEvery: cheshired logs that at WARN, and WARN lines
// reach the hub's log and the complaint reports. On the audio thread this costs a few comparisons
// per tick and no allocation; RMS, the log line and the message are built only for a report.
package main

import (
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

const (
	// nearMissSettle is how long a first stage may wait for the verifier's verdict. The NPU answers
	// within a few hundred ms of the first stage; a stage left without one for this long is a miss.
	nearMissSettle = time.Second
	// wakeMissEvery is the rate limit of reports: a song can fire the first stage on every chorus.
	wakeMissEvery = 5 * time.Second

	missNearMiss     = "near_miss"
	missSelfPlayback = "self_playback"
)

// wakeMiss is one attempt; the zero value means none.
type wakeMiss struct {
	kind  string
	ev    yevil.Event
	at    time.Time
	alert bool
	// self_playback only
	ca      *float32
	guardMs int64
}

func (m *wakeMiss) set() bool { return !m.at.IsZero() }

// wakeMissMonitor is the state between ticks; all of it on the audio thread.
type wakeMissMonitor struct {
	pending    wakeMiss // a stage waiting for the verdict
	ready      wakeMiss // a miss to report at the end of this tick
	lastSent   time.Time
	suppressed uint32
}

// nearMissRank orders the stages of an unconfirmed word; 0 is not a stage.
func nearMissRank(ev yevil.Event) int {
	switch ev {
	case yevil.EventSubhit:
		return 1
	case yevil.EventFirstStageHit:
		return 2
	case yevil.EventRejectionNPU:
		return 3
	default:
		return 0
	}
}

// mediaPlaying: the speaker plays music or a ring, not its own answer (during TTS the spotter is
// fed only with the guard, and its own voice would fill the counters with syllables).
func (e *engine) mediaPlaying() bool { return e.sound.any && !e.sound.tts }

// noteWakeStage records a stage of «Алиса» that was not a confirmation.
func (e *engine) noteWakeStage(ev yevil.Event) {
	r := nearMissRank(ev)
	if r == 0 || e.muted || !e.mediaPlaying() {
		return
	}
	m := &e.wakeMiss
	if !m.pending.set() {
		m.pending = wakeMiss{kind: missNearMiss, at: e.clock(), alert: e.sound.alert}
	}
	if r > nearMissRank(m.pending.ev) {
		m.pending.ev = ev
	}
	if ev == yevil.EventRejectionNPU {
		e.finishNearMiss()
	}
}

// noteWakeConfirmed: the word was confirmed, so the stages before it were no miss.
func (e *engine) noteWakeConfirmed() {
	e.wakeMiss.pending = wakeMiss{}
	if e.mediaPlaying() {
		e.diag.wakeMedia++
	}
}

func (e *engine) finishNearMiss() {
	m := &e.wakeMiss
	e.diag.nearMiss++
	e.queueWakeMiss(m.pending)
	m.pending = wakeMiss{}
}

// noteSelfPlayback: the guard rejected a confirmed word as the loudspeaker's own.
func (e *engine) noteSelfPlayback(at time.Time, ca *float32, guardMs int64) {
	e.queueWakeMiss(wakeMiss{kind: missSelfPlayback, at: at, alert: e.sound.alert, ca: ca, guardMs: guardMs})
}

// queueWakeMiss keeps one miss per tick for the report; a second one in the same tick only counts.
func (e *engine) queueWakeMiss(w wakeMiss) {
	m := &e.wakeMiss
	if m.ready.set() {
		m.suppressed++
	}
	m.ready = w
}

// settleWakeMiss runs every tick: a stage without a verdict becomes a miss, a miss is reported.
func (e *engine) settleWakeMiss(b *tickBuffers) {
	m := &e.wakeMiss
	if m.pending.set() && e.clock().Sub(m.pending.at) >= nearMissSettle {
		e.finishNearMiss()
	}
	if m.ready.set() {
		e.reportWakeMiss(b)
	}
}

// reportWakeMiss sends the ready miss unless one was sent less than wakeMissEvery ago.
func (e *engine) reportWakeMiss(b *tickBuffers) {
	m := &e.wakeMiss
	w := m.ready
	m.ready = wakeMiss{}
	now := e.clock()
	if !m.lastSent.IsZero() && now.Sub(m.lastSent) < wakeMissEvery {
		m.suppressed++
		return
	}
	msg := &devicev1.WakeMiss{
		Word: "alisa", Kind: w.kind, Event: missEventName(w),
		SpeakerRms: float32(dsp.RMS16(b.spk)), MicRms: float32(dsp.RMS16(b.mics)),
		AecRms:     float32(e.diag.aecRMS),
		VqeOutRms:  []float32{float32(e.diag.outRMS[0]), float32(e.diag.outRMS[1]), float32(e.diag.outRMS[2])},
		NoiseFloor: float32(e.noiseFloor), Volume: e.volume(), Alert: w.alert,
		CaScore: w.ca, GuardHitMs: w.guardMs, Suppressed: m.suppressed,
	}
	m.lastSent, m.suppressed = now, 0
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_WakeMiss{WakeMiss: msg}})
	e.log.Info("wake attempt under own playback opened no turn", "kind", msg.Kind, "event", msg.Event,
		"spk_rms", int(msg.SpeakerRms), "mic_rms", int(msg.MicRms), "aec0", e.diag.aecRMS,
		"out10", int(e.diag.outRMS[0]), "out13", int(e.diag.outRMS[1]), "outX", int(e.diag.outRMS[2]),
		"floor", int(e.noiseFloor), "volume", msg.Volume, "alert", w.alert, "suppressed", msg.Suppressed)
}

func missEventName(w wakeMiss) string {
	if w.kind == missSelfPlayback {
		return "CONFIRMED"
	}
	return w.ev.String()
}

// volume is the speaker's volume, 0 when the player does not tell it (tests).
func (e *engine) volume() uint32 {
	if v, ok := e.vol.(interface{ Volume() uint32 }); ok {
		return v.Volume()
	}
	return 0
}
