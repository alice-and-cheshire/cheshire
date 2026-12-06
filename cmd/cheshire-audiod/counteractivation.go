// counteractivation.go: local counter-activation of «Алиса»: the number by which
// neighbouring speakers decide which of them answers.
//
// libyandex_evil computes it by itself on every confirmed word if MultiConf
// was created with use=1 (which is what we set for «Алиса»); nobody used to read
// the result. The built-in linear model client_fallback takes the fbank features of the activation
// window (omni and the raw microphone) and adds a correction for the speaker type from the MultiConf
// preset (cucumber +0.871, yandexmini 0): so the Midi's number is comparable with the Mini's.
// Higher means a louder and closer voice (probe 2026-11-29: a clean «Алиса» 10.9, -24 dB 8.2,
// a distant echo 9.0). It is not a TV detector and not a detector of our own sound:
// the reference is not among the features, and with the phrase in the reference the score is the same (7.924 versus 7.925);
// that is what self_wake.go is for.
//
// husky (the Midi's tflite) is not wired in: the Mini does not have it, and the comparison has to work across types.
package main

import (
	"errors"
	"math"
	"slices"
	"strings"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// caModel is the built-in counter-activation model, present on both speakers.
const caModel = "client_fallback"

// caMaxFailures: after this many errors in a row the score is no longer read until a restart. CounteractivationScore
// does not free the library's error (spErrKeep): on a rare error that is cheap,
// but an error on every «Алиса» is a leak for the whole life of the process.
const caMaxFailures = 3

// caScorer is the optional part of spotterFace: the counter-activation score of the last
// confirmed detection.
type caScorer interface {
	CounteractivationScore(model string) (float32, error)
}

// wakeCAScore returns the score of the «Алиса» just confirmed; nil if there is none
// (off, the library cannot, an error): then the hub compares loudness.
// The audio thread, ~0.2 ms once per word.
func (e *engine) wakeCAScore() *float32 {
	if !e.caScore {
		return nil
	}
	sc, ok := e.sp.(caScorer)
	if !ok {
		return nil
	}
	v, err := sc.CounteractivationScore(caModel)
	if err == nil && (math.IsNaN(float64(v)) || math.IsInf(float64(v), 0)) {
		err = errNotNumber
	}
	if err != nil {
		e.stats.Counteractivation(0, false)
		e.log.Debug("counteractivation score unavailable", "err", err)
		if e.caFailures++; e.caFailures >= caMaxFailures {
			e.caScore = false
			e.log.Warn("counteractivation score keeps failing, reading turned off", "failures", e.caFailures, "err", err)
		}
		return nil
	}
	e.caFailures = 0
	e.stats.Counteractivation(v, true)
	return &v
}

// caReadable reports whether to read the score on every word: only when Ready says ACTIVE. ABSENT
// (no client_fallback in MultiConf) would answer with an error on every «Алиса».
func caReadable(st *stationv1.ModelStatus) bool {
	return st.GetState() == stationv1.ModelState_MODEL_STATE_ACTIVE
}

var errNotNumber = errors.New("counteractivation: non-numeric score")

// caStatus is what to say about counter-activation in Ready: whether it is on, whether the
// library can do it, whether client_fallback is among the models of the «Алиса» MultiConf.
func caStatus(enabled bool, wake spotterFace) *stationv1.ModelStatus {
	st := &stationv1.ModelStatus{Name: "counteractivation", Family: familyCounteractivation, Detail: caModel}
	if !enabled {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_CA_SCORE=0"
		return st
	}
	a, ok := wake.(*spotterAdapter)
	switch {
	case !ok || a.s == nil:
		st.State = stationv1.ModelState_MODEL_STATE_FAILED
		st.Detail = "wake spotter has no counteractivation"
	case !a.caCapable:
		st.State = stationv1.ModelState_MODEL_STATE_FAILED
		st.Detail = "libyandex_evil without spotter_get_local_counteractivation_score"
	case a.caModels != nil && !slices.Contains(a.caModels, caModel):
		st.State = stationv1.ModelState_MODEL_STATE_ABSENT
		st.Detail = "models: " + strings.Join(a.caModels, ",")
	default:
		st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
		if len(a.caModels) > 0 {
			st.Detail = strings.Join(a.caModels, ",")
		}
	}
	return st
}
