// noise_reducer.go: the VQE neural noise reducer (GTCRN, "model_echo_xmb") on the turn's audio.
//
// The model exists only on the Midi (vqe_models/noise_reducer/model_call.nnet), and the stock firmware
// turns it on only during a call: the communication mode CommRegularCall, the output is channel 9
// (OutputOmniGain). We turn this mode on for the duration of a turn: switching happens between
// Process calls on the audio thread (VQE is not goroutine-safe), at the start of a tick, when a turn
// opened or closed. Call mode does not touch channels 1/2/4/6 (probe: byte for byte
// the same), so the spotters, VAD and the command model hear exactly what they heard before.
//
// The noise reducer only goes upstream, into the turn's Opus. VAD, the noise floor, the preroll, the PCM for
// the voiceprint and RNNT stay on the AEC channel: no detector hears a different
// signal. The preroll before the word has no noise reduction: the mode turns on only after the word.
//
// Why a blend and not the clean output: on synthetic data (Whisper, 9 conditions) pure GTCRN
// helped only against loud tonal music and hurt broadband noise and
// competing speech, while a 50/50 blend with the AEC channel was best or equal in 4 of 5
// cases; it lost to the TV, whose speech the noise reducer leaves alone. The model was trained for
// calls (a person listens), not for ASR. SpeechEnded.speech_enhancement tells
// the hub how the turn was processed: the mode is chosen by comparing recognition on the hub.
//
// Cost (Midi, probe): +5 ms on the tick that turns it on (the model is reread on every
// switch-on), +3.3-3.6 ms per turn tick, +1.3 ms when switching off; nothing between turns.
// The live Midi tick is ~19.5 ms of 32. If ticks with the noise reducer go over budget or
// capture loses audio, the noise reducer is turned off until the process restarts.
package main

import (
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"strings"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// nrMode — CHESHIRE_NR.
type nrMode string

const (
	nrOff   nrMode = "off"
	nrBlend nrMode = "blend" // 0.5 of the AEC channel + 0.5 of the noise reducer
	nrWet   nrMode = "wet"   // the noise reducer only
)

func parseNRMode(v string) (nrMode, bool) {
	switch m := nrMode(strings.ToLower(strings.TrimSpace(v))); m {
	case nrOff, nrBlend, nrWet:
		return m, true
	case "0", "no", "false":
		return nrOff, true
	}
	return "", false
}

const (
	// nrAlign is how many samples the noise reducer channel lags behind the AEC channel (cross
	// correlation, probe): the AEC is delayed by that much before blending.
	nrAlign = 256
	// nrStartGain is the initial gain of the noise reducer to match the AEC channel ×5: speech in channel 9
	// of call mode is 8.6-11 times louder than raw AEC, that is ~2× louder than our ×5.
	nrStartGain = 0.5
	// nrBudget is the fraction of the tick above which the average noise-reduced tick over a window is a failure.
	nrBudget = 0.9
)

// commModeFace is the optional part of vqeFace: the VQE communication mode.
type commModeFace interface {
	SetCommunicationMode(m yevil.CommMode) error
}

// noiseReducer is the noise reducer's state; all of it on the audio thread.
type noiseReducer struct {
	mode nrMode
	vqe  commModeFace
	// on means call mode is on; armed means it was on before this tick's Process, so
	// channel 9 of this tick is already noise-reduced; failed means off until a restart.
	on, armed, failed bool
	// turnUsed means this turn's audio went through the noise reducer (speech_enhancement).
	turnUsed bool
	delay    []float32 // the tail of the AEC channel from previous ticks
	joined   []float32
	out      []float32
	// running speech power of both channels: the noise reducer's gain to the AEC level
	pAEC, pNR float64
	gain      float64
	ticks     stats.Step
	lost      uint64 // capture losses at the end of the previous window
}

func newNoiseReducer(mode nrMode, vqe vqeFace) *noiseReducer {
	cm, ok := vqe.(commModeFace)
	if mode == nrOff || mode == "" || !ok {
		return nil
	}
	return &noiseReducer{mode: mode, vqe: cm, gain: nrStartGain}
}

// nrBeginTick runs at the start of a tick, before Process: call mode for the duration of a turn.
func (e *engine) nrBeginTick() {
	n := e.nr
	if n == nil {
		return
	}
	want := e.turn != nil && !e.muted && !n.failed
	if want != n.on {
		mode := yevil.CommNone
		if want {
			mode = yevil.CommRegularCall
		}
		err := n.vqe.SetCommunicationMode(mode)
		switch {
		case err != nil && want:
			n.armed = false
			e.nrFail("set communication mode", err)
			return
		case err != nil:
			// switching off failed: call mode stayed on, but channel 9 is no longer read
			n.on = false
			e.nrFail("reset communication mode", err)
		default:
			n.on = want
			if want {
				n.startTurn()
				e.stats.NoiseReducerTurn()
			}
		}
	}
	n.armed = n.on
}

func (n *noiseReducer) startTurn() {
	n.turnUsed = false
	n.delay = n.delay[:0]
	n.pAEC, n.pNR, n.gain = 0, 0, nrStartGain
}

// nrUplink is the turn's audio upstream: the AEC channel blended with this tick's noise reducer output; nil means, as
// before, the AEC channel.
func (e *engine) nrUplink(b *tickBuffers, speech []float32) []float32 {
	n := e.nr
	if n == nil || !n.armed || len(speech) == 0 {
		return nil
	}
	wet, err := b.out.get(yevil.OutputOmniGain, 0)
	if err == nil && len(wet) != len(speech) {
		err = fmt.Errorf("channel 9: %d samples, AEC channel: %d", len(wet), len(speech))
	}
	if err == nil && !finite(wet) {
		err = fmt.Errorf("channel 9: not a number")
	}
	if err != nil {
		e.nrFail("bad output", err)
		return nil
	}
	// the level comes from this tick's AEC channel: a shift of 256 samples does not change speech power,
	// and the first tick of a turn is not underestimated by the zeros of the delay
	n.track(speech, wet, e.noiseFloor)
	aec := n.align(speech)
	n.out = n.out[:0]
	g := float32(n.gain)
	for i := range wet {
		v := g * wet[i]
		if n.mode == nrBlend {
			v = 0.5*aec[i] + 0.5*v
		}
		n.out = append(n.out, v)
	}
	n.turnUsed = true
	return n.out
}

// align returns the AEC channel delayed by nrAlign: the same sound as in channel 9.
func (n *noiseReducer) align(speech []float32) []float32 {
	if len(n.delay) == 0 {
		n.delay = append(n.delay, make([]float32, nrAlign)...)
	}
	n.joined = append(append(n.joined[:0], n.delay...), speech...)
	n.delay = append(n.delay[:0], n.joined[len(n.joined)-nrAlign:]...)
	return n.joined[:len(speech)]
}

// track brings the noise reducer's gain to the AEC level over speech ticks (above two noise floors):
// in silence the noise reducer should be quieter, so the level is not matched on it.
func (n *noiseReducer) track(aec, wet []float32, floor float64) {
	ra, rw := dsp.RMS16(aec), dsp.RMS16(wet)
	if ra < max(2*floor, speechMinRMS) || rw <= 0 {
		return
	}
	const a = 0.1 // ~0.3 s of speech on the Midi
	n.pAEC += a * (ra*ra - n.pAEC)
	n.pNR += a * (rw*rw - n.pNR)
	if n.pNR > 0 {
		n.gain = math.Min(math.Max(math.Sqrt(n.pAEC/n.pNR), 0.05), 4)
	}
}

// nrFail turns the noise reducer off until the process restarts: this turn and the next go as before.
func (e *engine) nrFail(why string, err error) {
	n := e.nr
	if n.failed {
		return
	}
	n.failed, n.armed = true, false
	e.stats.NoiseReducerFailure()
	e.log.Warn("noise reducer: disabled, "+why, "err", err)
}

// nrWindow ends the diagnostics window: the average noise-reduced tick and the budget watchdog.
func (e *engine) nrWindow(lost uint64, period float64) float32 {
	n := e.nr
	if n == nil {
		return 0
	}
	avg := n.ticks.AvgMs()
	grew := lost > n.lost
	n.lost = lost
	n.ticks = stats.Step{}
	if avg == 0 || n.failed {
		return avg
	}
	if budget := nrBudget * period; float64(avg) > budget {
		e.nrFail("tick budget", fmt.Errorf("average tick %.1f ms with a budget of %.1f", avg, budget))
	} else if grew {
		e.nrFail("capture lost audio", fmt.Errorf("capture losses grew to %d", lost))
	}
	return avg
}

// nrSpeechEnhancement tells how the audio of the finished turn was processed.
func (e *engine) nrSpeechEnhancement() string {
	n := e.nr
	if n == nil || !n.turnUsed {
		return ""
	}
	n.turnUsed = false
	return string(n.mode)
}

func finite(v []float32) bool {
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return false
		}
	}
	return true
}

// nrModelFile is the call noise reducer model inside the VQE model directory.
const nrModelFile = "noise_reducer/model_call.nnet"

// noiseReducerStatus is the noise reducer mode for the engine and the Ready line. Without the model or
// the communication mode symbol there is no noise reducer, the turn goes as before.
func noiseReducerStatus(log *slog.Logger, cfg audiodConfig, hasCommMode bool, exists func(string) bool) (nrMode, *stationv1.ModelStatus) {
	dir := cfg.VQEModels
	if dir == "" {
		dir = yevil.DefaultVQEModelsDir
	}
	model := filepath.Join(dir, nrModelFile)
	st := &stationv1.ModelStatus{Name: "noise-reducer", Family: "noise-reducer", Detail: model}
	switch {
	case cfg.NoiseReducer == nrOff || cfg.NoiseReducer == "":
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_NR=off"
		return nrOff, st
	case !exists(model):
		st.State = stationv1.ModelState_MODEL_STATE_ABSENT
		log.Info("noise reducer model absent on this platform", "model", model)
		return nrOff, st
	case !hasCommMode:
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_FAILED, "libyandex_evil without YandexVqeC_SetCommunicationMode"
		log.Warn("noise reducer: library cannot switch communication mode, turns go without it")
		return nrOff, st
	}
	st.State, st.Detail = stationv1.ModelState_MODEL_STATE_ACTIVE, string(cfg.NoiseReducer)+" "+model
	log.Info("noise reducer ready", "mode", cfg.NoiseReducer, "model", model)
	return cfg.NoiseReducer, st
}
