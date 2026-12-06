// rnnt_model.go builds the local ASR.
package main

import (
	"log/slog"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/rnnt"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

// buildRNNT turns local ASR on only with an explicit opt-in. The model and the library
// stay on the device, they never get into OTA or git. A failure is not fatal:
// the hub recognises with Whisper, and the FAILED status goes into Ready.
func buildRNNT(log *slog.Logger, cfg audiodConfig, exists func(string) bool, libs func() (*tflite.Library, error)) (rnntFace, *stationv1.ModelStatus) {
	st := &stationv1.ModelStatus{Name: "rnnt", Family: familyASR, Detail: cfg.RNNTDir}
	if !cfg.RNNT {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_RNNT=0"
		return nil, st
	}
	if !exists(cfg.RNNTDir) {
		st.State = stationv1.ModelState_MODEL_STATE_ABSENT
		log.Warn("RNNT enabled but model is absent", "dir", cfg.RNNTDir)
		return nil, st
	}
	lib, err := libs()
	if err != nil {
		return nil, rnntFailed(log, st, err)
	}
	engine, err := rnnt.Open(lib, rnnt.Config{Dir: cfg.RNNTDir, BlankID: 1003, EOSID: 2, FrameTopLimit: 4})
	if err != nil {
		return nil, rnntFailed(log, st, err)
	}
	// The engine lives as long as audiod: the Library must not be unloaded before
	// the graphs, so the OS frees both together with the process.
	st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
	log.Info("RNNT ready", "dir", cfg.RNNTDir, "timeout", cfg.RNNTTimeout)
	return engine, st
}

func rnntFailed(log *slog.Logger, st *stationv1.ModelStatus, err error) *stationv1.ModelStatus {
	st.State, st.Detail = stationv1.ModelState_MODEL_STATE_FAILED, err.Error()
	log.Warn("RNNT failed to load, Whisper on the hub stays", "err", err)
	return st
}
