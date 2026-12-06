// ultrasound.go: passive ultrasound telemetry (internal/audio/ultrasound).
//
// Every ~100 ms the audio thread copies a microphone chunk (96 kHz, before VQE) into one of two
// buffers and hands it to its own thread; if no buffer is free, the window is skipped, the capture thread
// never waits. The thread computes the spectrum and accumulates the diagnostics window: the average bands
// 18-23/23-30/30-45 kHz relative to speech, the most pronounced tone, the number of windows with a tone.
// On every wake word it writes a trace line with the last two seconds, to
// match false «Алиса» detections against the ultrasound of a TV or other devices.
// Nothing is emitted: the speaker's "ultrasound" PCM is left alone.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/ultrasound"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

const (
	// usEvery is how often to take a chunk.
	usEvery = 100 * time.Millisecond
	// usHistory is the number of windows in the wake word trace line (2 s).
	usHistory = 20
)

// usFace is the spectral meter (ultrasound.Meter).
type usFace interface {
	Analyze(mics []float32, micsN int) (ultrasound.Reading, error)
}

// usWindow is the result of a diagnostics window.
type usWindow struct {
	bandDB [3]float32
	peakHz float32 // the most pronounced tone of the window; 0 means there was none
	tones  uint64  // windows with a tone since start
}

type ultrasoundTap struct {
	meter       usFace
	micsN       int
	every, tick int
	free, full  chan []float32
	wakes       chan struct{}
	disabled    atomic.Bool
	log         *slog.Logger

	mu      sync.Mutex
	n       int
	sum     [3]float64
	bestHz  float32
	bestDB  float32
	tones   uint64
	taken   int
	dropped int
	history [usHistory]ultrasound.Reading
	hpos    int
}

func newUltrasoundTap(meter usFace, micsN, chunkLen int, period time.Duration, log *slog.Logger) *ultrasoundTap {
	t := &ultrasoundTap{meter: meter, micsN: micsN, every: max(int((usEvery+period/2)/period), 1),
		free: make(chan []float32, 2), full: make(chan []float32, 2), wakes: make(chan struct{}, 1), log: log}
	for range 2 {
		t.free <- make([]float32, chunkLen)
	}
	return t
}

// push runs on the audio thread: a microphone chunk once every every ticks, without waiting.
func (t *ultrasoundTap) push(mics []float32) {
	if t == nil || t.disabled.Load() {
		return
	}
	if t.tick++; t.tick%t.every != 0 {
		return
	}
	select {
	case buf := <-t.free:
		t.full <- append(buf[:0], mics...) // full holds both buffers: does not block
		t.count(true)
	default:
		t.count(false)
	}
}

func (t *ultrasoundTap) count(taken bool) {
	t.mu.Lock()
	if taken {
		t.taken++
	} else {
		t.dropped++
	}
	t.mu.Unlock()
}

// wake is a wake word: a trace line with the history (on the meter thread).
func (t *ultrasoundTap) wake() {
	if t == nil || t.disabled.Load() {
		return
	}
	select {
	case t.wakes <- struct{}{}:
	default:
	}
}

// run is the meter thread, until ctx is done.
func (t *ultrasoundTap) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.wakes:
			t.logHistory()
		case buf := <-t.full:
			r, err := t.meter.Analyze(buf, t.micsN)
			t.free <- buf
			if err != nil {
				t.disable("ultrasound telemetry: disabled, analysis failed", "err", err)
				continue
			}
			t.add(r)
		}
	}
}

func (t *ultrasoundTap) add(r ultrasound.Reading) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n++
	for i, v := range r.BandDB {
		t.sum[i] += float64(v)
	}
	if r.Tone {
		t.tones++
		if r.ProminenceDB > t.bestDB {
			t.bestHz, t.bestDB = r.PeakHz, r.ProminenceDB
		}
	}
	t.history[t.hpos%usHistory] = r
	t.hpos++
}

func (t *ultrasoundTap) logHistory() {
	if !t.log.Enabled(context.Background(), logging.LevelTrace) {
		return
	}
	t.mu.Lock()
	var b strings.Builder
	for i := max(t.hpos-usHistory, 0); i < t.hpos; i++ {
		r := t.history[i%usHistory]
		fmt.Fprintf(&b, "%.0f/%.0f/%.0f ", r.PeakHz, r.ProminenceDB, r.BandDB[0])
	}
	t.mu.Unlock()
	t.log.Log(context.Background(), logging.LevelTrace, "ultrasound before wake", "peak_hz/prominence_db/band18_db", strings.TrimSpace(b.String()))
}

// window ends the diagnostics window: the result and a reset. If the meter thread cannot keep up
// (more skipped than taken), telemetry is turned off until a restart.
func (t *ultrasoundTap) window() (usWindow, bool) {
	if t == nil || t.disabled.Load() {
		return usWindow{}, false
	}
	t.mu.Lock()
	w := usWindow{tones: t.tones}
	if t.n > 0 {
		for i := range w.bandDB {
			w.bandDB[i] = float32(t.sum[i] / float64(t.n))
		}
		w.peakHz = t.bestHz
	}
	behind := t.dropped > t.taken
	t.n, t.sum, t.bestHz, t.bestDB, t.taken, t.dropped = 0, [3]float64{}, 0, 0, 0, 0
	t.mu.Unlock()
	if behind {
		t.disable("ultrasound telemetry: disabled, analysis falls behind capture")
		return usWindow{}, false
	}
	return w, true
}

func (t *ultrasoundTap) disable(msg string, args ...any) {
	if !t.disabled.Swap(true) {
		t.log.Warn(msg, args...)
	}
}

// buildUltrasound returns the meter if it is on and capture provides ultrasound.
func buildUltrasound(log *slog.Logger, enabled bool, rate, chunk int) (usFace, *stationv1.ModelStatus) {
	st := &stationv1.ModelStatus{Name: "ultrasound", Family: "ultrasound"}
	if !enabled {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_ULTRASOUND_TELEMETRY=0"
		return nil, st
	}
	m, err := ultrasound.New(rate, chunk)
	if err != nil {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_ABSENT, fmt.Sprintf("capture rate %d", rate)
		log.Info("ultrasound telemetry unsupported", "capture_rate", rate, "err", err)
		return nil, st
	}
	st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
	st.Detail = fmt.Sprintf("band meter 18-45 kHz, FFT %d @ %d Hz; post-classifier not used", m.Size(), rate)
	log.Info("ultrasound telemetry ready", "fft", m.Size(), "bin_hz", m.BinHz())
	return m, st
}
