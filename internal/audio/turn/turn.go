package turn

import (
	"context"
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/vad"
)

// Sink is where the turn's frames go (the queue to cheshired). Does not block.
type Sink func(*stationv1.AudioFrame)

// Params open a turn.
type Params struct {
	ID, StreamID uint32
	Now          time.Time
	Config       Config
	// Floor is the VAD noise floor at the moment of opening.
	Floor float64
	// Preroll holds the frames before opening: with RMS for a wake (they arm the turn), for a turn without
	// a wake, after ListenPreroll.
	Preroll []Packet
	// Listen: a turn without a wake word (follow-up, button, hub): during the first
	// ListenSettle sound does not count as speech, WindowMs is the turn's give-up
	// (0 means Config.NoSpeechMs).
	Listen   bool
	WindowMs int
	// KeepPCM: accumulate the turn's PCM (local ASR and the voiceprint after the turn ends).
	KeepPCM bool
	// PrerollPCM is the preroll PCM (the wake word itself): with KeepPCM it starts the turn's PCM.
	// The preroll packets are Opus, while the voiceprint needs the voice of «Алиса»: without it, «Алиса, кто я?»
	// left less than a second of speech, and no voiceprint was computed (2026-11-29).
	PrerollPCM []int16
	Sink       Sink
	Log        *slog.Logger
}

// Turn is one turn. It belongs to the audio thread.
type Turn struct {
	id, streamID uint32
	startedAt    time.Time
	cfg          Config
	sink         Sink
	log          *slog.Logger

	cutter    Cutter
	seq       uint32
	frames    uint32
	hadSpeech bool
	// closeAt is when to close the turn if there is no more speech: the end silence after the last
	// speech, and right after the wake word also the time to start the command.
	closeAt time.Time
	// commandFrom: before this, speech counts as the end of the wake word itself and does not shorten
	// the pause after it; zero means any speech.
	commandFrom time.Time
	// aboveMs is how much CONTINUOUS time above the threshold (ms): a single background
	// peak does not count as speech and does not arm the end silence. A gap between words
	// does not break the build-up (belowMs is a grace of up to 64 ms), two quiet
	// periods in a row reset it.
	aboveMs, belowMs int
	lastAt           time.Time
	// noSpeechMs is this turn's give-up (the hub's follow-up window).
	noSpeechMs int
	// vadFrom: until this moment sound is recorded but does not count as speech (the tail
	// of our own answer at the start of the follow-up window); zero means right away.
	vadFrom time.Time
	// commandHeard: RMS has already confirmed speech after the wake tail. The neural VAD and
	// intonation may end such a turn, but not a lone «Алиса» without a command.
	commandHeard bool
	lastVADLog   time.Time

	keepPCM bool
	pcm     []int16

	closed    bool
	endReason stationv1.EndReason
}

// New opens a turn and immediately sends the preroll frames with their RMS to the Sink (the hub
// uses them to find the end of the phrase). Speech in the preroll arms the VAD: a phrase that fit
// entirely before the wake does not close the turn as NO_SPEECH.
func New(p Params) *Turn {
	t := &Turn{
		id: p.ID, streamID: p.StreamID, startedAt: p.Now, lastAt: p.Now,
		cfg: p.Config, sink: p.Sink, log: p.Log, keepPCM: p.KeepPCM,
		noSpeechMs: p.Config.NoSpeechMs,
	}
	if t.log == nil {
		t.log = slog.New(slog.DiscardHandler)
	}
	if t.keepPCM && len(p.PrerollPCM) > 0 {
		t.pcm = append(t.pcm, p.PrerollPCM...)
	}
	if t.sink == nil {
		t.sink = func(*stationv1.AudioFrame) {}
	}
	if p.Listen {
		if p.WindowMs > 0 {
			t.noSpeechMs = p.WindowMs // the hub's follow-up window as the give-up
		}
		t.vadFrom = p.Now.Add(ListenSettle)
	}
	thr := p.Config.Threshold(p.Floor)
	var prerollMax uint32
	for _, pk := range p.Preroll {
		t.frame(pk.Data, false, pk.RMS)
		prerollMax = max(prerollMax, pk.RMS)
	}
	if prerollMax > uint32(thr) {
		// the preroll had speech (including the wake word itself):
		// hadSpeech is armed, and the silence after it closes the turn as SILENCE,
		// not NO_SPEECH: the ring shows "thinking" instead of going dark. It does not close
		// right away: the person waits for the ring and collects their thoughts.
		t.hadSpeech = true
		t.closeAt = t.startedAt.Add(time.Duration(p.Config.WakeGraceMs) * time.Millisecond)
		t.commandFrom = t.startedAt.Add(WakeTail)
		t.log.Debug("vad: speech in preroll", "rms", prerollMax, "thr", int(thr))
	}
	return t
}

// Verdict is how the period ended: End=false means the turn goes on.
type Verdict struct {
	End      bool
	Reason   stationv1.EndReason
	Detector Detector
}

// Period is one period of speech from VQE. It returns the updated noise floor, the VAD
// decision and the encoding error (the turn goes on after it: the frame is lost).
func (t *Turn) Period(speech []float32, floor float64, now time.Time, enc Encoder) (float64, Verdict, error) {
	return t.PeriodUplink(speech, nil, floor, now, enc)
}

// PeriodUplink is a Period whose upstream signal (Opus frames) is a different signal of the same
// length: uplink (for example, the speech channel after the noise suppressor). The VAD, frame RMS and the PCM for
// post-turn models (RNNT, voiceprint) still come from speech, so no
// detector hears a different signal than before. uplink == nil works like Period.
func (t *Turn) PeriodUplink(speech, uplink []float32, floor float64, now time.Time, enc Encoder) (float64, Verdict, error) {
	if uplink == nil {
		uplink = speech
	}
	if t.closed {
		return floor, Verdict{}, nil
	}
	// RMS before the frames: frames cut from the period go out with its RMS,
	// and the hub uses them to find the end of the phrase (docs/plan.md, phase 5).
	rms := dsp.RMS16(speech)
	settling := now.Before(t.vadFrom)
	frameRMS := uint32(rms)
	if settling {
		frameRMS = 0 // the hub's detector skips such frames
	}
	if t.keepPCM {
		// During speech we only accumulate PCM: the decoder must not delay VQE,
		// the spotter and the VAD. The model runs after the turn ends.
		for _, v := range speech {
			t.pcm = append(t.pcm, dsp.Clamp16(v))
		}
	}
	frames, encErr := t.cutter.Push(uplink, nil, enc)
	for _, f := range frames {
		t.frame(f, false, frameRMS)
	}
	if settling {
		t.lastAt = now
		return floor, Verdict{}, encErr
	}

	// --- VAD: speech = RMS above the noise floor, sounding CONTINUOUSLY ---
	// hadSpeech must not be armed by a single peak: in a quiet room the floor
	// converges to ~40, the threshold to ~60, and random noise above the threshold arms
	// the end silence, which cuts the turn off mid-phrase (live case
	// 2026-10-26: the turn closed 0.8 s after the wake). Speech must
	// sound continuously for SpeechRunMs to count. A gap between words
	// (one quiet period) does not break the build-up: that is the grace (live case
	// 2026-10-26 19:00: speech in the deaf phase flickers around the threshold,
	// every gap reset the build-up, and the turn closed mid-phrase);
	// two quiet periods in a row reset it.
	threshold := t.cfg.Threshold(floor)
	period := now.Sub(t.lastAt)
	if period <= 0 || period > time.Second {
		// the first period: estimate from the length of the period itself (16 ms on the Mini, 32 on the Midi)
		period = time.Duration(len(speech)) * time.Second / 16000
	}
	t.lastAt = now
	if now.Sub(t.lastVADLog) >= time.Second && t.log.Enabled(context.Background(), slog.LevelDebug) {
		t.lastVADLog = now
		t.log.Debug("vad", "rms", int(rms), "floor", int(floor), "thr", int(threshold), "speech", t.hadSpeech)
	}
	if rms > threshold {
		t.belowMs = 0
		t.aboveMs += int(period / time.Millisecond)
		if t.aboveMs >= t.cfg.SpeechRunMs {
			t.hadSpeech = true
			if !now.Before(t.commandFrom) {
				t.commandHeard = true
				t.closeAt = now.Add(time.Duration(t.cfg.EndSilenceMs) * time.Millisecond)
			}
		}
	} else {
		t.belowMs += int(period / time.Millisecond)
		if t.belowMs > interwordGraceMs { // two periods of silence: the build-up is reset
			t.aboveMs = 0
		}
	}
	floor = vad.NextFloor(floor, rms, period)

	// --- end conditions ---
	elapsed := now.Sub(t.startedAt)
	switch {
	case t.hadSpeech && now.After(t.closeAt):
		return floor, Verdict{true, stationv1.EndReason_END_REASON_SILENCE, DetectorRMSVAD}, encErr
	case !t.hadSpeech && elapsed > time.Duration(t.noSpeechMs)*time.Millisecond:
		return floor, Verdict{true, stationv1.EndReason_END_REASON_NO_SPEECH, DetectorNoSpeech}, encErr
	case elapsed > time.Duration(t.cfg.MaxMs)*time.Millisecond:
		return floor, Verdict{true, stationv1.EndReason_END_REASON_MAX_LENGTH, DetectorMaxLength}, encErr
	}
	return floor, Verdict{}, encErr
}

func (t *Turn) frame(pkt []byte, last bool, rms uint32) {
	if !last {
		t.frames++
	}
	t.sink(&stationv1.AudioFrame{StreamId: t.streamID, Seq: t.seq, Data: pkt, Last: last, VadRms: rms})
	t.seq++
}

// Result is a closed turn: everything for SpeechEnded and telemetry.
type Result struct {
	TurnID, StreamID uint32
	Reason           stationv1.EndReason
	Detector         Detector
	Duration         time.Duration
	Frames           uint32
	HadSpeech        bool
	// PCM is the turn's speech for local ASR (KeepPCM); empty for a cancelled turn.
	PCM []int16
}

// End closes the turn: the final Last marker into the Sink and the result for SpeechEnded.
// A second call returns false: a turn is closed exactly once.
func (t *Turn) End(reason stationv1.EndReason, det Detector, now time.Time) (Result, bool) {
	if t.closed {
		return Result{}, false
	}
	t.closed = true
	t.endReason = reason
	t.frame(nil, true, 0)
	r := Result{
		TurnID: t.id, StreamID: t.streamID, Reason: reason, Detector: det,
		Duration: now.Sub(t.startedAt), Frames: t.frames, HadSpeech: t.hadSpeech,
	}
	if reason != stationv1.EndReason_END_REASON_CANCELLED {
		r.PCM = t.pcm
	}
	t.pcm = nil
	return r, true
}

// Supersede: the turn was displaced by a new wake; closed without markers and SpeechEnded.
func (t *Turn) Supersede() { t.closed = true }

func (t *Turn) ID() uint32           { return t.id }
func (t *Turn) StreamID() uint32     { return t.streamID }
func (t *Turn) StartedAt() time.Time { return t.startedAt }
func (t *Turn) Closed() bool         { return t.closed }
func (t *Turn) HadSpeech() bool      { return t.hadSpeech }
func (t *Turn) Frames() uint32       { return t.frames }

// CommandHeard: a command sounded after the wake tail; only then may the model
// end detectors (neural VAD, intonation) close the turn.
func (t *Turn) CommandHeard() bool { return t.commandHeard }

// EndReason is how the turn closed (for tests and the log).
func (t *Turn) EndReason() stationv1.EndReason { return t.endReason }

// VADFrom is the moment from which sound counts as speech (a turn without a wake word).
func (t *Turn) VADFrom() time.Time { return t.vadFrom }
