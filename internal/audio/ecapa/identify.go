package ecapa

import (
	"fmt"
	"sort"
)

// Voiceprints holds in-memory enrollment only. Persistent storage and export
// of biometrics are deliberately not implemented.
type Voiceprints struct {
	Threshold  float32
	Difference float32
	entries    map[string][]float32
}

func NewVoiceprints() *Voiceprints {
	return &Voiceprints{Threshold: 0.66, Difference: 0.02, entries: make(map[string][]float32)}
}

// Set adds or replaces a local enrollment with a normalised copy.
func (v *Voiceprints) Set(name string, embedding []float32) error {
	if name == "" {
		return fmt.Errorf("ecapa: empty enrollment name")
	}
	normalized, err := Normalize(embedding)
	if err != nil {
		return err
	}
	v.entries[name] = normalized
	return nil
}

func (v *Voiceprints) Remove(name string) { delete(v.entries, name) }

func (v *Voiceprints) Len() int { return len(v.entries) }

// Identify returns a winner only if it passes the guest threshold and
// leads the second result by enough.
func (v *Voiceprints) Identify(embedding []float32) (name string, score float32, ok bool, err error) {
	type candidate struct {
		name  string
		score float32
	}
	var candidates []candidate
	for enrolled, vector := range v.entries {
		similarity, err := Compare(embedding, vector)
		if err != nil {
			return "", 0, false, err
		}
		candidates = append(candidates, candidate{name: enrolled, score: similarity})
	}
	if len(candidates) == 0 {
		return "", 0, false, nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	best := candidates[0]
	threshold, difference := v.Threshold, v.Difference
	if threshold == 0 {
		threshold = 0.66
	}
	if difference == 0 {
		difference = 0.02
	}
	if best.score < threshold {
		return best.name, best.score, false, nil
	}
	if len(candidates) > 1 && best.score-candidates[1].score < difference {
		return best.name, best.score, false, nil
	}
	return best.name, best.score, true, nil
}
