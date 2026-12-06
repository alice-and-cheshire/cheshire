// Package biotraits runs the stock bio_lingware age and gender classifiers
// (tflite-linear-age-classifier, tflite-linear-gender-classifier) on the ECAPA voiceprint
// of an utterance. Both are in the Midi and Mini 1 rootfs (identical md5).
//
// Each is a tiny graph: FC 512→16 (age) or 512→8 (gender) with int8 weights, ReLU,
// FC to 1, sigmoid. The input is the voiceprint in the shape of the stock NormalizedMeanVector:
// L2 norm sqrt(512), i.e. our L2-normalised voiceprint ×22.63. With
// norm 1 the gender score wanders around the 0.55 threshold at random; with the right norm it is decisive
// (probe 2026-11-29: gender right for 13 of 13 Russian VoxForge voices).
//
// Meaning of the classes: gender score > threshold → female
// (enum male=0, female=1), age score > threshold → child (adult=0, child=1), and
// score < confidence_threshold is a second flag, "confidently adult" (the type of its enum is not
// confirmed). There is no "elderly" class.
//
// The biometrics stay with the caller: the package writes nothing to disk or the log.
// Classifier is not thread-safe.
package biotraits

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"path/filepath"

	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// DefaultDir is bio_lingware of the stock firmware.
const DefaultDir = "/system/vendor/quasar/bio_lingware"

// Classifier directories inside bio_lingware (config.json next to the model).
const (
	ageDir      = "tflite-linear-age-classifier"
	ageModel    = "age_classifier.tflite"
	genderDir   = "tflite-linear-gender-classifier"
	genderModel = "gender_classifier.tflite"
)

// Dim is the voiceprint length the classifiers expect.
const Dim = 512

// Traits are the scores of one utterance.
type Traits struct {
	ChildScore  float32 // P(child)
	FemaleScore float32 // P(female)
	Child       bool    // ChildScore > the age threshold
	Female      bool    // FemaleScore > the gender threshold
	// AdultConfident: ChildScore < the age confidence_threshold.
	AdultConfident bool
	ModelVersion   string
}

// graph is what Classifier takes from a TFLite model; *tflite.Model implements it,
// tests substitute a fake.
type graph interface {
	SetInput(index int, data []byte) error
	Invoke() error
	Output(index int) ([]byte, error)
	Close() error
}

// Classifier is the pair of stock classifiers with their thresholds.
type Classifier struct {
	age, gender       graph
	ageCfg, genderCfg Config
	input             []float32
}

// Paths lists the files without which there is no classifier (to check before loading).
func Paths(dir string) []string {
	return []string{
		filepath.Join(dir, ageDir, ageModel), filepath.Join(dir, ageDir, "config.json"),
		filepath.Join(dir, genderDir, genderModel), filepath.Join(dir, genderDir, "config.json"),
	}
}

// Open loads both classifiers from bio_lingware. Resolver: "clf": "next" does not
// know LOGISTIC.
func Open(lib *tflite.Library, dir string) (_ *Classifier, err error) {
	ageCfg, err := ReadConfig(filepath.Join(dir, ageDir, "config.json"))
	if err != nil {
		return nil, err
	}
	genderCfg, err := ReadConfig(filepath.Join(dir, genderDir, "config.json"))
	if err != nil {
		return nil, err
	}
	age, err := lib.NewModelWithResolver(filepath.Join(dir, ageDir, ageModel), "clf", false, false)
	if err != nil {
		return nil, fmt.Errorf("age classifier: %w", err)
	}
	gender, err := lib.NewModelWithResolver(filepath.Join(dir, genderDir, genderModel), "clf", false, false)
	if err != nil {
		_ = age.Close()
		return nil, fmt.Errorf("gender classifier: %w", err)
	}
	return newClassifier(age, gender, ageCfg, genderCfg), nil
}

func newClassifier(age, gender graph, ageCfg, genderCfg Config) *Classifier {
	return &Classifier{age: age, gender: gender, ageCfg: ageCfg, genderCfg: genderCfg, input: make([]float32, Dim)}
}

// ModelVersion is the versions of both models: "next-age-0.2-thr60+next-gender-0.2".
func (c *Classifier) ModelVersion() string {
	return c.ageCfg.ModelVersion + "+" + c.genderCfg.ModelVersion
}

// Describe gives the versions and thresholds in one line (ModelStatus.detail).
func (c *Classifier) Describe() string {
	return fmt.Sprintf("%s thr=%.2f conf=%.2f, %s thr=%.2f", c.ageCfg.ModelVersion, c.ageCfg.Threshold,
		c.ageCfg.ConfidenceThreshold, c.genderCfg.ModelVersion, c.genderCfg.Threshold)
}

// ErrNotNumber: the classifier returned NaN or infinity, so this utterance has no score.
var ErrNotNumber = errors.New("biotraits: non-numeric score")

// Traits returns the scores for a voiceprint (any norm, length Dim).
func (c *Classifier) Traits(vp []float32) (Traits, error) {
	if err := stockNormalized(c.input, vp); err != nil {
		return Traits{}, err
	}
	child, err := score(c.age, c.input)
	if err != nil {
		return Traits{}, fmt.Errorf("age classifier: %w", err)
	}
	female, err := score(c.gender, c.input)
	if err != nil {
		return Traits{}, fmt.Errorf("gender classifier: %w", err)
	}
	return Traits{
		ChildScore: child, FemaleScore: female,
		Child:          child > c.ageCfg.Threshold,
		Female:         female > c.genderCfg.Threshold,
		AdultConfident: c.ageCfg.ConfidenceThreshold > 0 && child < c.ageCfg.ConfidenceThreshold,
		ModelVersion:   c.ModelVersion(),
	}, nil
}

// Close frees the models. The Library is closed by its owner.
func (c *Classifier) Close() error {
	if c == nil {
		return nil
	}
	if c.age != nil {
		_ = c.age.Close()
	}
	if c.gender != nil {
		_ = c.gender.Close()
	}
	c.age, c.gender = nil, nil
	return nil
}

// stockNormalized is the stock NormalizedMeanVector over one voiceprint: norm sqrt(dim).
// The stock firmware turns a zero vector into ones; for us it is an error, there is no voiceprint.
func stockNormalized(dst, vp []float32) error {
	if len(vp) != Dim {
		return fmt.Errorf("biotraits: voiceprint of length %d, want %d", len(vp), Dim)
	}
	var sum float64
	for _, v := range vp {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return ErrNotNumber
		}
		sum += float64(v) * float64(v)
	}
	if sum < 1e-18 {
		return errors.New("biotraits: zero voiceprint")
	}
	k := math.Sqrt(Dim) / math.Sqrt(sum)
	for i, v := range vp {
		dst[i] = float32(float64(v) * k)
	}
	return nil
}

// score is one classifier call: input [1,512], output [1,1] sigmoid.
func score(g graph, input []float32) (float32, error) {
	if err := g.SetInput(0, pcmle.Float32Bytes(input)); err != nil {
		return 0, err
	}
	if err := g.Invoke(); err != nil {
		return 0, err
	}
	out, err := g.Output(0)
	if err != nil {
		return 0, err
	}
	if len(out) != 4 {
		return 0, fmt.Errorf("output is %d bytes, want 4", len(out))
	}
	s := math.Float32frombits(binary.LittleEndian.Uint32(out))
	if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
		return 0, ErrNotNumber
	}
	return s, nil
}
