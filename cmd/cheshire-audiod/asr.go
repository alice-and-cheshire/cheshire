// asr.go: local RNNT off the audio thread.
//
// The whole utterance used to be decoded synchronously at the end of the turn, right on the
// audio thread: seconds without reading the capture ring meant its overflow and lost
// audio (B9). Now the end of the turn hands the PCM to the ASR thread, and SpeechEnded goes out when
// decoding has finished or the timeout has expired; then the transcript is empty and the hub
// recognises with Whisper, as without RNNT. The voiceprint (voiceprint.go) is computed
// in parallel, and SpeechEnded waits for both (finishTurn).
package main

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
)

// rnntTimeout is how long the hub waits for the local transcript before it gets an empty one
// and goes to Whisper: any longer and the answer would be late anyway.
const rnntTimeout = 3 * time.Second

type asrJob struct {
	pcm  []int16
	done chan asrResult
}

type asrResult struct {
	text string
	err  error
	took time.Duration
}

// asrWorker is the sole owner of the RNNT engine: decoding strictly one at a
// time, Reset before each turn.
type asrWorker struct {
	rnnt    rnntFace
	jobs    chan asrJob
	timeout time.Duration
	stats   *stats.Collector
	log     *slog.Logger
}

func newASRWorker(r rnntFace, timeout time.Duration, st *stats.Collector, log *slog.Logger) *asrWorker {
	if timeout <= 0 {
		timeout = rnntTimeout
	}
	// A queue of one: a second turn while the first is being decoded is rare,
	// a third would certainly be late, so it goes to Whisper right away.
	return &asrWorker{rnnt: r, jobs: make(chan asrJob, 1), timeout: timeout, stats: st, log: log}
}

// run is the ASR thread, lives until ctx is done.
func (w *asrWorker) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.jobs:
			start := time.Now()
			w.rnnt.Reset()
			_, err := w.rnnt.PushPCM(j.pcm)
			text := ""
			if err == nil {
				text, err = w.rnnt.Flush()
			}
			j.done <- asrResult{text: text, err: err, took: time.Since(start)}
		}
	}
}

// start hands a turn's speech to the ASR thread. Does not block the audio thread: returns a wait
// that the caller calls off that thread. The wait puts the transcript into se or
// leaves it empty (error, timeout, thread busy): then the hub goes to Whisper.
// The timeout counts from start, not from the wait: it is waited for together with the voiceprint.
func (w *asrWorker) start(se *stationv1.SpeechEnded, pcm []int16) (wait func()) {
	j := asrJob{pcm: pcm, done: make(chan asrResult, 1)}
	select {
	case w.jobs <- j:
	default:
		w.log.Warn("RNNT busy, fallback to Whisper", "turn", se.TurnId)
		w.stats.RNNT(0, false)
		return func() {}
	}
	timer := time.NewTimer(w.timeout)
	return func() {
		defer timer.Stop()
		select {
		case r := <-j.done:
			w.stats.RNNT(r.took, r.err == nil)
			se.RnntDecode = durationpb.New(r.took)
			if r.err != nil {
				w.log.Warn("RNNT decode failed, fallback to Whisper", "turn", se.TurnId, "err", r.err)
			} else {
				se.Transcript = r.text
				w.log.Info("RNNT decoded", "turn", se.TurnId, "ms", r.took.Milliseconds(), "chars", len([]rune(r.text)))
			}
		case <-timer.C:
			// The ASR thread finishes decoding and throws the result away: the hub must not wait for it.
			w.stats.RNNT(w.timeout, false)
			se.RnntDecode = durationpb.New(w.timeout)
			w.log.Warn("RNNT timed out, fallback to Whisper", "turn", se.TurnId, "timeout", w.timeout)
		}
	}
}
