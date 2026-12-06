// voiceprint.go: the voiceprint of an utterance (ECAPA, internal/audio/ecapa): the hub
// recognises who spoke by it. It is computed after the end of the turn on its own thread, like RNNT, and
// never on the audio thread: a second without reading capture means lost audio (B9). If it does not make it
// within the timeout, SpeechEnded goes without a voiceprint: the hub manages without it, and waiting
// longer means answering later. The voiceprint lives only in SpeechEnded: audiod does not
// keep it or write it to the log. Sex and age (internal/audio/biotraits) are computed on
// the same thread right after the voiceprint, from it: the models are not goroutine-safe, the thread is their
// only owner, and the classifiers themselves cost ~0.1 ms. Their estimates do not
// go to the log either, only to SpeechEnded.traits.
package main

import (
	"context"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/biotraits"
	"github.com/alice-and-cheshire/cheshire/internal/audio/ecapa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

const (
	// voiceprintTimeout is how long SpeechEnded waits for the voiceprint (CHESHIRE_VOICEPRINT_TIMEOUT_MS).
	voiceprintTimeout = 1500 * time.Millisecond
	// voiceprintMinSpeech: a shorter voiceprint is unreliable: on «да» ("yes") the ECAPA head has
	// only a couple of dozen frames, and the spread between utterances of one person is larger
	// than between people. A 1.75 s phrase is already classified by sex correctly (probe).
	voiceprintMinSpeech = time.Second
	// voiceprintMaxSpeech: speech beyond this does not go into the voiceprint (CHESHIRE_VOICEPRINT_MAX_MS):
	// SpeechEnded waits for the voiceprint, and ECAPA time grows with length (Mini: 1.75 s takes 110 ms,
	// 9.2 s takes 714 ms; with the window it is ~0.3 s on the Mini and ~0.17 s on the Midi for any turn length). To
	// recognise a voice the beginning of an utterance is enough: sex is guessed already from 1.75 s. One window for both
	// speakers: their voiceprints of the same PCM match byte for byte, and the profiles stay shared.
	voiceprintMaxSpeech = 4 * time.Second
	// speechWindow is the speech estimation window, 20 ms @16 kHz.
	speechWindow = 320
	// speechMinRMS is the lower speech threshold of the ASR channel (the same scale as VAD: VADMin=25).
	speechMinRMS = 40
	// voiceprintMaxClipped is the share of samples hitting full scale above which the voiceprint is not
	// computed. The speech channel is AEC ×5, loud speech near the microphone clips in it, and
	// clipped sound shifts the voiceprint by up to 0.074 in cosine (probe), more than
	// the 0.05 margin by which the hub tells people apart. "I don't know" is better than someone else's name.
	voiceprintMaxClipped = 0.01
)

// voiceprintFace is the voiceprint of the whole utterance: PCM 16 kHz mono → an L2-normalised vector.
type voiceprintFace interface {
	Voiceprint(pcm []int16) ([]float32, error)
}

type vpJob struct {
	pcm  []int16
	done chan vpResult
}

// traitsFace is sex and age from the utterance's voiceprint (biotraits.Classifier).
type traitsFace interface {
	Traits(vp []float32) (biotraits.Traits, error)
}

type vpResult struct {
	vec  []float32
	err  error
	took time.Duration
	// traits returns estimates from vec; nil if there are no classifiers or they failed (traitsErr).
	traits    *biotraits.Traits
	traitsErr error
}

// voiceprintWorker is the sole owner of ECAPA and the classifiers: the models are not
// goroutine-safe.
type voiceprintWorker struct {
	eng     voiceprintFace
	traits  traitsFace // nil means no sex and age
	jobs    chan vpJob
	timeout time.Duration
	// maxSamples is how much speech (from its start) goes into the voiceprint.
	maxSamples int
	stats      *stats.Collector
	log        *slog.Logger
	// traitsWarned: a classifier error is logged once: after that
	// it shows in speaker_traits_failures.
	traitsWarned atomic.Bool
}

func newVoiceprintWorker(eng voiceprintFace, traits traitsFace, timeout, maxSpeech time.Duration, st *stats.Collector, log *slog.Logger) *voiceprintWorker {
	if timeout <= 0 {
		timeout = voiceprintTimeout
	}
	if maxSpeech <= 0 {
		maxSpeech = voiceprintMaxSpeech
	}
	return &voiceprintWorker{eng: eng, traits: traits, jobs: make(chan vpJob, 1), timeout: timeout,
		maxSamples: int(maxSpeech * 16000 / time.Second), stats: st, log: log}
}

// run is the voiceprint thread, lives until ctx is done.
func (w *voiceprintWorker) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.jobs:
			start := time.Now()
			vec, err := w.eng.Voiceprint(j.pcm)
			r := vpResult{vec: vec, err: err, took: time.Since(start)}
			if err == nil && w.traits != nil {
				if tr, terr := w.traits.Traits(vec); terr != nil {
					r.traitsErr = terr
				} else {
					r.traits = &tr
				}
			}
			j.done <- r
		}
	}
}

// start hands the turn's speech to the voiceprint thread; the wait puts the voiceprint into se. Silence
// at the edges of the turn (the preroll, the tail before VAD) is cut off: a voiceprint is the voice, not the room.
func (w *voiceprintWorker) start(se *stationv1.SpeechEnded, pcm []int16, floor float64) (wait func()) {
	from, to := speechSpan(pcm, floor)
	if speech := time.Duration(to-from) * time.Second / 16000; speech < voiceprintMinSpeech {
		w.log.Debug("voiceprint skipped: speech too short", "turn", se.TurnId, "speech_ms", speech.Milliseconds())
		return func() {}
	}
	to = min(to, from+w.maxSamples)
	if clipped := clippedShare(pcm[from:to]); clipped > voiceprintMaxClipped {
		w.log.Debug("voiceprint skipped: speech clipped", "turn", se.TurnId, "clipped", clipped)
		w.stats.Voiceprint(0, false)
		return func() {}
	}
	j := vpJob{pcm: pcm[from:to], done: make(chan vpResult, 1)}
	select {
	case w.jobs <- j:
	default:
		w.log.Warn("voiceprint busy, turn goes without it", "turn", se.TurnId)
		w.stats.Voiceprint(0, false)
		return func() {}
	}
	timer := time.NewTimer(w.timeout)
	return func() {
		defer timer.Stop()
		select {
		case r := <-j.done:
			w.stats.Voiceprint(r.took, r.err == nil)
			if r.err != nil {
				w.log.Warn("voiceprint failed", "turn", se.TurnId, "err", r.err)
				return
			}
			se.Voiceprint, se.VoiceprintModel = pcmle.Float32Bytes(r.vec), ecapa.ModelVersion
			w.log.Debug("voiceprint computed", "turn", se.TurnId, "ms", r.took.Milliseconds())
			w.putTraits(se, r)
		case <-timer.C:
			// The thread finishes computing and throws the result away.
			w.stats.Voiceprint(w.timeout, false)
			w.log.Warn("voiceprint timed out, turn goes without it", "turn", se.TurnId, "timeout", w.timeout)
		}
	}
}

// putTraits puts the sex and age estimates into SpeechEnded. The estimates themselves are not logged:
// this is sensitive data about a person, it belongs only in the turn.
func (w *voiceprintWorker) putTraits(se *stationv1.SpeechEnded, r vpResult) {
	if w.traits == nil {
		return
	}
	if r.traits == nil {
		w.stats.SpeakerTraits(false)
		if !w.traitsWarned.Swap(true) {
			w.log.Warn("speaker traits failed, turns go without them", "turn", se.TurnId, "err", r.traitsErr)
		}
		return
	}
	w.stats.SpeakerTraits(true)
	t := r.traits
	se.Traits = &stationv1.SpeakerTraits{
		ChildScore: t.ChildScore, FemaleScore: t.FemaleScore, Child: t.Child, Female: t.Female,
		AdultConfident: t.AdultConfident, ModelVersion: t.ModelVersion,
	}
}

// clippedShare is the share of samples at the edge of the int16 scale.
func clippedShare(pcm []int16) float64 {
	if len(pcm) == 0 {
		return 0
	}
	n := 0
	for _, v := range pcm {
		if v >= math.MaxInt16 || v <= -math.MaxInt16 {
			n++
		}
	}
	return float64(n) / float64(len(pcm))
}

// speechSpan returns the speech boundaries in the turn's PCM: the first and the last 20 ms window louder than the threshold.
// The threshold is twice the noise floor, but not below speechMinRMS. No speech means an empty span.
func speechSpan(pcm []int16, floor float64) (from, to int) {
	threshold := math.Max(2*floor, speechMinRMS)
	from, to = -1, 0
	for off := 0; off+speechWindow <= len(pcm); off += speechWindow {
		if rmsInt16(pcm[off:off+speechWindow]) < threshold {
			continue
		}
		if from < 0 {
			from = off
		}
		to = off + speechWindow
	}
	if from < 0 {
		return 0, 0
	}
	return from, to
}

func rmsInt16(pcm []int16) float64 {
	var sum float64
	for _, v := range pcm {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(pcm)))
}
