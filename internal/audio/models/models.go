// Package models inventories the models already on the station. The package only
// reads short headers and metadata: weights are neither copied nor hashed,
// so the walk is safe to run on the Midi and Mini 1 without access to the firmware
// sources.
package models

import (
	"fmt"
	"strings"
	"unicode"
)

// Format is detected from the file signature, not the extension: for example,
// noise_reducer/model_call.nnet in the firmware is TFLite.
type Format string

const (
	FormatUnknown    Format = "unknown"
	FormatKaldiNnet3 Format = "kaldi-nnet3"
	FormatTFLite     Format = "tflite"
	FormatVPMN       Format = "vpmn"
)

// Kind describes the role of the model in the audio path. It is derived from meaningful
// path components; an unknown role does not keep the file out of the inventory.
type Kind string

const (
	KindUnknown                Kind = "unknown"
	KindActivation             Kind = "activation"
	KindCommand                Kind = "command"
	KindVAD                    Kind = "vad"
	KindIntonation             Kind = "intonation"
	KindIntonationInterruption Kind = "intonation-interruption"
	KindCounteractivation      Kind = "counteractivation"
	KindNoiseReducer           Kind = "noise-reducer"
	KindUltrasound             Kind = "ultrasound"
	KindASR                    Kind = "asr"
	KindVoiceProfile           Kind = "voice-profile"
	KindAge                    Kind = "age"
	KindGender                 Kind = "gender"
)

// Model is one local weights file. Path is always absolute; SpotterDir
// links helper verifier/intonation models to the spotter configuration.
type Model struct {
	Path       string
	Size       int64
	Format     Format
	Kind       Kind
	SpotterDir string
	Dynamic    bool
	Version    string
}

// SpotterBundle is all files belonging to the nearest flags.txt. A bundle
// should be run as a whole through its configuration, not each .nb separately.
type SpotterBundle struct {
	Dir     string
	Dynamic bool
	Version string
	Models  []Model
}

// Issue records a local walk error. Errors keep the original cause
// so that the caller can check it with errors.Is/As.
type Issue struct {
	Path string
	Op   string
	Err  error
}

// Error keeps the path and operation: the system error text alone is not enough
// to find a model that is damaged or vanished during the walk.
func (i Issue) Error() string {
	return fmt.Sprintf("%s %s: %v", i.Op, i.Path, i.Err)
}

// Unwrap lets an Issue be matched against the system error.
func (i Issue) Unwrap() error { return i.Err }

// Inventory is a deterministically sorted snapshot of the file system.
// Individual errors do not cancel the other results.
type Inventory struct {
	Models   []Model
	Spotters []SpotterBundle
	Issues   []Issue
}

// Standalone returns the models outside a spotter bundle. Helper .nb files from
// Spotters are not in the result and cannot be mistaken for standalone
// spotters.
func (i Inventory) Standalone() []Model {
	out := make([]Model, 0, len(i.Models))
	for _, model := range i.Models {
		if model.SpotterDir == "" {
			out = append(out, model)
		}
	}
	return out
}

// kindFromPath uses word boundaries so that, for example, the counteractivation directory
// is not misclassified as a plain activation.
func kindFromPath(path string) Kind {
	words := strings.FieldsFunc(strings.ToLower(path), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	found := make(map[string]bool, len(words))
	for _, word := range words {
		found[word] = true
	}
	has := func(want ...string) bool {
		for _, word := range want {
			if !found[word] {
				return false
			}
		}
		return true
	}

	switch {
	case has("interruption") || has("intonationinterruption"):
		return KindIntonationInterruption
	case has("counteractivation") || has("counter", "activation"):
		return KindCounteractivation
	case has("noisereducer") || has("noise", "reducer") || has("noise", "reduction") || has("denoise"):
		return KindNoiseReducer
	case has("voiceprofile") || has("voice", "profile") || has("ecapa"):
		return KindVoiceProfile
	case has("age"):
		return KindAge
	case has("gender"):
		return KindGender
	case has("asr") || has("rnnt") || has("recognizer"):
		return KindASR
	case has("command") || has("spotterrecognizer") || has("general") || has("music") ||
		has("video") || has("navi") || has("navigation") || has("stop"):
		return KindCommand
	case has("vad"):
		return KindVAD
	case has("intonation"):
		return KindIntonation
	case has("ultrasound"):
		return KindUltrasound
	case has("activation") || has("spotter"):
		return KindActivation
	default:
		return KindUnknown
	}
}
