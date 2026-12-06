// voiceprint_model.go builds ECAPA for voiceprints.
package main

import (
	"log/slog"
	"path/filepath"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/biotraits"
	"github.com/alice-and-cheshire/cheshire/internal/audio/ecapa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

const familyVoiceProfile = "voice-profile"

// ecapaVoiceprint is the ECAPA engine behind voiceprintFace: the voiceprint of the whole utterance.
type ecapaVoiceprint struct{ e *ecapa.Engine }

func (v ecapaVoiceprint) Voiceprint(pcm []int16) ([]float32, error) { return v.e.Utterance(pcm) }

// buildVoiceprint returns voiceprints if they are on and the model exists. A failure is not fatal:
// SpeechEnded simply goes without a voiceprint, the status goes into Ready.
func buildVoiceprint(log *slog.Logger, cfg audiodConfig, exists func(string) bool, libs func() (*tflite.Library, error)) (voiceprintFace, *stationv1.ModelStatus) {
	st := &stationv1.ModelStatus{Name: "voiceprint", Family: familyVoiceProfile, Detail: cfg.VoiceprintDir}
	if !cfg.Voiceprint {
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_VOICEPRINT=0"
		return nil, st
	}
	if !exists(filepath.Join(cfg.VoiceprintDir, "body.tflite")) || !exists(filepath.Join(cfg.VoiceprintDir, "head.tflite")) {
		st.State = stationv1.ModelState_MODEL_STATE_ABSENT
		log.Info("voiceprint model absent on this platform", "dir", cfg.VoiceprintDir)
		return nil, st
	}
	lib, err := libs()
	if err != nil {
		return nil, voiceprintFailed(log, st, err)
	}
	engine, err := ecapa.Open(lib, cfg.VoiceprintDir)
	if err != nil {
		return nil, voiceprintFailed(log, st, err)
	}
	// As with RNNT: the library (shared, sharedTFLite) and the graphs live until the process ends.
	// Loading per turn would save 1.5-2 MB on the Mini, but would cost 18-20 ms and
	// ~100 kB of anonymous memory not returned on close (probe 2026-11-29).
	st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
	log.Info("voiceprint ready", "dir", cfg.VoiceprintDir, "timeout", cfg.VoiceprintTimeout)
	return ecapaVoiceprint{engine}, st
}

func voiceprintFailed(log *slog.Logger, st *stationv1.ModelStatus, err error) *stationv1.ModelStatus {
	st.State, st.Detail = stationv1.ModelState_MODEL_STATE_FAILED, err.Error()
	log.Warn("voiceprint model failed to load, turns go without it", "err", err)
	return st
}

// buildSpeakerTraits returns sex and age from the voiceprint if the voiceprint is computed and the
// stock classifiers exist. A failure does not affect the voiceprint: SpeechEnded goes without traits.
func buildSpeakerTraits(log *slog.Logger, cfg audiodConfig, voiceprint bool, exists func(string) bool,
	libs func() (*tflite.Library, error)) (traitsFace, *stationv1.ModelStatus) {
	st := &stationv1.ModelStatus{Name: "speaker-traits", Family: familyVoiceProfile, Detail: cfg.SpeakerTraitsDir}
	switch {
	case !cfg.SpeakerTraits:
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "CHESHIRE_SPEAKER_TRAITS=0"
		return nil, st
	case !voiceprint:
		// without a voiceprint there is nothing to classify
		st.State, st.Detail = stationv1.ModelState_MODEL_STATE_DISABLED, "no voiceprint"
		return nil, st
	}
	for _, p := range biotraits.Paths(cfg.SpeakerTraitsDir) {
		if !exists(p) {
			st.State = stationv1.ModelState_MODEL_STATE_ABSENT
			log.Info("speaker traits models absent on this platform", "missing", p)
			return nil, st
		}
	}
	lib, err := libs()
	if err != nil {
		return nil, traitsFailed(log, st, err)
	}
	clf, err := biotraits.Open(lib, cfg.SpeakerTraitsDir)
	if err != nil {
		return nil, traitsFailed(log, st, err)
	}
	st.State, st.Detail = stationv1.ModelState_MODEL_STATE_ACTIVE, clf.Describe()
	log.Info("speaker traits ready", "models", clf.Describe())
	return clf, st
}

func traitsFailed(log *slog.Logger, st *stationv1.ModelStatus, err error) *stationv1.ModelStatus {
	st.State, st.Detail = stationv1.ModelState_MODEL_STATE_FAILED, err.Error()
	log.Warn("speaker traits failed to load, turns go without them", "err", err)
	return st
}
