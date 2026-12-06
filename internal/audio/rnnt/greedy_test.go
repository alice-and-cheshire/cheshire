package rnnt

import (
	"math"
	"reflect"
	"testing"
)

func logitsWithBest(best, n int) []float32 {
	out := make([]float32, n)
	out[best] = 1
	return out
}

func TestGreedyFrameCommitsOnlyNonBlank(t *testing.T) {
	sequence := []int{5, 7, 9}
	calls := 0
	decodeCalls := 0
	decode := func(token int, state []float32) ([]float32, []float32, error) {
		decodeCalls++
		return []float32{float32(token)}, []float32{float32(token)}, nil
	}
	join := func(_, _ []float32) ([]float32, error) {
		best := sequence[calls]
		calls++
		return logitsWithBest(best, 10), nil
	}
	prediction := Prediction{Token: 3, State: []float32{3}}
	ids, err := (Greedy{BlankID: 9}).Frame([]float32{1}, &prediction, decode, join)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []int{5, 7}) || prediction.Token != 7 || !reflect.DeepEqual(prediction.State, []float32{7}) {
		t.Fatalf("ids=%v token=%d state=%v", ids, prediction.Token, prediction.State)
	}
	if decodeCalls != 3 { // the initial token and two emitted tokens, but not blank
		t.Fatalf("decode calls=%d, want 3", decodeCalls)
	}

	// On the next blank frame the prediction network is not called again.
	sequence = []int{9}
	calls = 0
	ids, err = (Greedy{BlankID: 9}).Frame([]float32{2}, &prediction, decode, join)
	if err != nil || len(ids) != 0 || decodeCalls != 3 {
		t.Fatalf("second blank: ids=%v decode=%d err=%v", ids, decodeCalls, err)
	}
}

func TestGreedyBlankKeepsState(t *testing.T) {
	decode := func(token int, state []float32) ([]float32, []float32, error) {
		return nil, state, nil
	}
	join := func(_, _ []float32) ([]float32, error) { return logitsWithBest(9, 10), nil }
	prediction := Prediction{Token: 3, State: []float32{3}}
	ids, err := (Greedy{BlankID: 9}).Frame(nil, &prediction, decode, join)
	if err != nil || len(ids) != 0 || prediction.Token != 3 || !reflect.DeepEqual(prediction.State, []float32{3}) {
		t.Fatalf("blank: ids=%v token=%d state=%v err=%v", ids, prediction.Token, prediction.State, err)
	}
}

func TestGreedyRejectsEndlessTokens(t *testing.T) {
	decode := func(token int, state []float32) ([]float32, []float32, error) { return nil, state, nil }
	join := func(_, _ []float32) ([]float32, error) { return logitsWithBest(4, 10), nil }
	prediction := Prediction{}
	_, err := (Greedy{BlankID: 9, MaxTokensPerFrame: 2}).Frame(nil, &prediction, decode, join)
	if err == nil {
		t.Fatal("want the token limit")
	}
}

// Frames: frames one after another with a shared prediction state; a frame error stops everything.
func TestGreedyFrames(t *testing.T) {
	sequence := []int{5, 9, 9, 7, 9}
	calls := 0
	decode := func(token int, _ []float32) ([]float32, []float32, error) {
		return []float32{float32(token)}, []float32{float32(token)}, nil
	}
	join := func(_, _ []float32) ([]float32, error) {
		best := sequence[calls]
		calls++
		return logitsWithBest(best, 10), nil
	}
	p := Prediction{Token: 3, State: []float32{3}}
	ids, err := (Greedy{BlankID: 9}).Frames([][]float32{{1}, {2}, {3}}, &p, decode, join)
	if err != nil || !reflect.DeepEqual(ids, []int{5, 7}) || p.Token != 7 {
		t.Fatalf("ids=%v token=%d err=%v", ids, p.Token, err)
	}
	calls = 0
	if _, err := (Greedy{BlankID: 10}).Frames([][]float32{{1}}, &p, decode, join); err == nil {
		t.Fatal("a blank id outside the logits must give an error")
	}
}

func TestLogAdd(t *testing.T) {
	inf := math.Inf(-1)
	if got := logAdd(inf, -2); got != -2 {
		t.Fatalf("logAdd(-inf, -2) = %v", got)
	}
	if got := logAdd(-3, inf); got != -3 {
		t.Fatalf("logAdd(-3, -inf) = %v", got)
	}
	if got, want := logAdd(math.Log(0.25), math.Log(0.5)), math.Log(0.75); math.Abs(got-want) > 1e-12 {
		t.Fatalf("logAdd = %v, want %v", got, want)
	}
}
