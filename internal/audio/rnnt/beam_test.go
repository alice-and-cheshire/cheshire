package rnnt

import (
	"math"
	"reflect"
	"testing"
)

func TestBeamEmitsOnlyDictionaryTokensAndCachesPrediction(t *testing.T) {
	sequence := []int{4, 5, 9}
	calls := 0
	decodeCalls := 0
	decode := func(tokens []int, states [][]float32) ([][]float32, [][]float32, error) {
		decodeCalls++
		outputs := make([][]float32, len(tokens))
		nextStates := make([][]float32, len(tokens))
		for i, token := range tokens {
			outputs[i] = []float32{float32(token)}
			nextStates[i] = []float32{float32(token)}
		}
		return outputs, nextStates, nil
	}
	join := func(_ []float32, decoders [][]float32) ([][]float32, error) {
		best := sequence[calls]
		calls++
		out := make([][]float32, len(decoders))
		for i := range out {
			out[i] = logitsWithBest(best, 10)
		}
		return out, nil
	}
	beam := NewBeam(9, 2, 7, 3, 32, Prediction{})
	if err := beam.Frame([]float32{1}, decode, join); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beam.BestIDs(), []int{4, 5}) {
		t.Fatalf("ids=%v", beam.BestIDs())
	}
	if decodeCalls != 3 {
		t.Fatalf("decode calls=%d, want 3", decodeCalls)
	}

	// On a new blank frame the decoder is again not called.
	join = func(_ []float32, decoders [][]float32) ([][]float32, error) {
		out := make([][]float32, len(decoders))
		for i := range out {
			out[i] = logitsWithBest(9, 10)
		}
		return out, nil
	}
	if err := beam.Frame([]float32{2}, decode, join); err != nil {
		t.Fatal(err)
	}
	if decodeCalls != 3 {
		t.Fatalf("blank called the decoder: %d", decodeCalls)
	}
	ids, score, err := beam.Finalize(func(_ []float32, decoders [][]float32) ([][]float32, error) {
		out := make([][]float32, len(decoders))
		for i := range out {
			out[i] = logitsWithBest(2, 10)
		}
		return out, nil
	})
	if err != nil || !reflect.DeepEqual(ids, []int{4, 5}) || score != 5 {
		t.Fatalf("finalize ids=%v score=%v err=%v", ids, score, err)
	}
}

func TestBeamSkipsSpecialIDs(t *testing.T) {
	decode := func(tokens []int, states [][]float32) ([][]float32, [][]float32, error) {
		outputs := make([][]float32, len(tokens))
		nextStates := make([][]float32, len(tokens))
		for i := range outputs {
			outputs[i] = []float32{1}
			nextStates[i] = []float32{1}
		}
		return outputs, nextStates, nil
	}
	beam := NewBeam(9, 2, 7, 3, 32, Prediction{})
	if err := beam.Frame(nil, decode, func(_ []float32, decoders [][]float32) ([][]float32, error) {
		out := make([][]float32, len(decoders))
		for i := range out {
			out[i] = logitsWithBest(2, 10)
		}
		return out, nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(beam.BestIDs()) != 0 {
		t.Fatalf("special ID got into the text: %v", beam.BestIDs())
	}
}

func TestMergeBeamUsesLogAdd(t *testing.T) {
	a := math.Log(0.25)
	b := math.Log(0.5)
	merged := mergeBeam([]beamHypothesis{{ids: []int{4}, score: a}, {ids: []int{4}, score: b}}, 7)
	if len(merged) != 1 || math.Abs(merged[0].score-math.Log(0.75)) > 1e-9 {
		t.Fatalf("merged=%v", merged)
	}
}
