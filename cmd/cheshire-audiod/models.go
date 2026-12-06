// models.go: which Alice models to attach and what to tell cheshired about them.
//
// Every optional model has the same life: a switch in env, a directory
// (stock, the version downloaded by the firmware, or an override), a presence check,
// opening the spotter, a log line. This used to be six copies of one piece of code;
// now it is the modelSpec table and one openModels, and the outcome of each table row
// goes into Ready.models.
package main

import (
	"log/slog"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/models"
)

const (
	familyActivation = "activation"
	familyCommand    = "command"
	familyVAD        = "vad"
	familyIntonation = "intonation"
	familyASR        = "asr"
	// familyCounteractivation is counter-activation and the watchdog of our own sound.
	familyCounteractivation = "counteractivation"
)

// Firmware model directories.
const (
	stockSpotterRoot = "/system/vendor/quasar/spotter_models/"
	dynamicModelRoot = "/data/quasar/data" // downloaded by the firmware (spotter.json)
	contextModelRoot = "/data/cheshire/models/"
)

// modelSpec is one optional model.
type modelSpec struct {
	name    string // ModelStatus.name: yandex, context:music, vad…
	family  string
	enabled bool
	envName string // the switch, for the detail of DISABLED
	dir     string
	// channels are the model's feed channels; counteractivation means its own MultiConf
	// with counter-activation (wake words and commands).
	channels          []int
	counteractivation bool
	// requires is a file in dir without which the model is useless (the word map of a context
	// model); without it the model is ABSENT, as without the directory.
	requires string
	// attach is where to put the opened spotter.
	attach func(spotterFace)
}

// modelEnv is what the table needs from the platform: open a spotter and find a directory.
type modelEnv struct {
	open    func(dir string, channels []int, counteractivation bool) (spotterFace, error)
	exists  func(path string) bool
	resolve func(modelType string) (string, bool)
	log     *slog.Logger
}

// dirOf returns the model directory: explicit (env), downloaded by the firmware, or stock.
func (m modelEnv) dirOf(override, modelType, stock string) string {
	if override != "" {
		return override
	}
	if m.resolve != nil {
		if dynamic, ok := m.resolve(modelType); ok {
			return dynamic
		}
	}
	return stock
}

// openModels opens the table's models in order; each one's status goes into Ready.
// A failure of an optional model keeps the previous setup instead of crashing the engine.
func openModels(env modelEnv, specs []modelSpec) []*stationv1.ModelStatus {
	out := make([]*stationv1.ModelStatus, 0, len(specs))
	for _, s := range specs {
		st := &stationv1.ModelStatus{Name: s.name, Family: s.family, Detail: s.dir}
		switch {
		case !s.enabled:
			st.State = stationv1.ModelState_MODEL_STATE_DISABLED
			st.Detail = s.envName + "=0"
		case !env.exists(s.dir):
			st.State = stationv1.ModelState_MODEL_STATE_ABSENT
			env.log.Info("model absent on this platform", "model", s.name, "dir", s.dir)
		case s.requires != "" && !env.exists(s.dir+"/"+s.requires):
			st.State = stationv1.ModelState_MODEL_STATE_ABSENT
			st.Detail = s.dir + "/" + s.requires + " missing"
			env.log.Warn("model files incomplete", "model", s.name, "missing", s.requires, "dir", s.dir)
		default:
			sp, err := env.open(s.dir, s.channels, s.counteractivation)
			if err != nil {
				st.State = stationv1.ModelState_MODEL_STATE_FAILED
				st.Detail = err.Error()
				env.log.Warn("model failed to load", "model", s.name, "dir", s.dir, "err", err)
				break
			}
			st.State = stationv1.ModelState_MODEL_STATE_ACTIVE
			env.log.Info("model ready", "model", s.name, "dir", s.dir)
			s.attach(sp)
		}
		out = append(out, st)
	}
	return out
}

// modelSpecs is the table of audiod's optional models. It writes what it finds into m.
func modelSpecs(cfg audiodConfig, env modelEnv, m *engineModels) []modelSpec {
	specs := []modelSpec{{
		// The command model (barge-in and the remote): during our own TTS the tts blocker
		// mutes «Алиса», and «стоп»/«хватит»/«пауза» ("stop"/"enough"/"pause") cut the answer. Its own MultiConf:
		// command events do not mix with the events of «Алиса». Without the directory
		// the platform works as before (the full tts blocker).
		name: "command", family: familyCommand, enabled: true,
		// Without counter-activation: its features need a type 4 channel, while the command model
		// has a feed of one AEC channel; the library wrote "Failed to
		// create inner computer … channel count doesn't match" on every build, it has nothing to compute.
		dir:      env.dirOf(cfg.StopwordDir, "command", stockSpotterRoot+"command"),
		channels: []int{0},
		attach:   func(sp spotterFace) { m.stopword = sp },
	}}
	for _, word := range []string{"yandex", "yasmina"} {
		specs = append(specs, modelSpec{
			name: word, family: familyActivation, enabled: cfg.ExtraWake, envName: "CHESHIRE_EXTRA_WAKE",
			dir: env.dirOf("", "activation/"+word, stockSpotterRoot+"activation/"+word),
			// the same interleaved feed as «Алиса», hence the same channels
			channels: cfg.SpotterChannels, counteractivation: true,
			attach: func(sp spotterFace) { m.wakeExtras = append(m.wakeExtras, wakeModel{word: word, sp: sp}) },
		})
	}
	for _, context := range models.CommandContexts {
		dir := contextModelRoot + context
		specs = append(specs, modelSpec{
			name: "context:" + context, family: familyCommand, enabled: cfg.ContextCommands,
			envName: "CHESHIRE_CONTEXT_COMMANDS", dir: dir, channels: []int{0},
			// a phrase_id of a phoneme model means nothing without the word map.
			requires: models.ContextWordsFile,
			attach: func(sp spotterFace) {
				if m.contextCommands == nil {
					m.contextCommands = map[string]spotterFace{}
					m.contextWords = map[string]map[int]string{}
				}
				m.contextCommands[context] = sp
				m.contextWords[context] = models.ReadCommandWords(dir)
			},
		})
	}
	specs = append(specs,
		modelSpec{
			name: "vad", family: familyVAD, enabled: cfg.VADModel, envName: "CHESHIRE_VAD_MODEL",
			dir: env.dirOf(cfg.VADModelDir, "vad", stockSpotterRoot+"vad"), channels: []int{0},
			attach: func(sp spotterFace) { m.vad = sp },
		},
		// NPU endpointing and Kaldi barge-in; the Mini has no files for them.
		modelSpec{
			name: "intonation", family: familyIntonation, enabled: cfg.Intonation, envName: "CHESHIRE_INTONATION",
			dir: stockSpotterRoot + "intonation", channels: []int{0, 4},
			attach: func(sp spotterFace) { m.intonation = sp },
		},
		modelSpec{
			name: "intonation_interruption", family: familyIntonation, enabled: cfg.Intonation,
			envName: "CHESHIRE_INTONATION", dir: stockSpotterRoot + "intonationInterruption", channels: []int{0},
			attach: func(sp spotterFace) { m.interruption = sp },
		},
	)
	return specs
}

// wakeWords returns the active wake words for Ready.
func wakeWords(m engineModels) []string {
	words := []string{"alisa"}
	for _, w := range m.wakeExtras {
		words = append(words, w.word)
	}
	return words
}
