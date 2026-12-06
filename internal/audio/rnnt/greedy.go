package rnnt

import "fmt"

// DecodeFunc runs the prediction network: token+state → decoder output and
// the next state. The returned slices must not change after the return.
type DecodeFunc func(token int, state []float32) (output, nextState []float32, err error)

// JoinFunc runs the joint network over one encoder and one decoder vector.
type JoinFunc func(encoder, decoder []float32) (logits []float32, err error)

// Prediction keeps the prediction network output between acoustic frames. Blank is not
// its input: until a new token is emitted, output and state do not change.
type Prediction struct {
	Token  int
	State  []float32
	Output []float32
}

func (p *Prediction) ensure(decode DecodeFunc) error {
	if p.Output != nil {
		return nil
	}
	output, nextState, err := decode(p.Token, p.State)
	if err != nil {
		return err
	}
	p.Output, p.State = output, nextState
	return nil
}

// Greedy is a streaming RNNT greedy decoder. After a non-empty token the same
// encoder vector is used again; after blank it moves on to the next one
// without an extra prediction network call.
type Greedy struct {
	BlankID           int
	MaxTokensPerFrame int
}

func (g Greedy) limits(logits int) error {
	if g.BlankID < 0 || g.BlankID >= logits {
		return fmt.Errorf("rnnt: blank id %d outside %d logits", g.BlankID, logits)
	}
	return nil
}

// Frame decodes one encoder vector and keeps the prediction state in p.
func (g Greedy) Frame(encoder []float32, p *Prediction, decode DecodeFunc, join JoinFunc) (ids []int, err error) {
	if p == nil {
		return nil, fmt.Errorf("rnnt: nil prediction state")
	}
	if err := p.ensure(decode); err != nil {
		return nil, err
	}
	maxTokens := g.MaxTokensPerFrame
	if maxTokens <= 0 {
		maxTokens = 32
	}
	for range maxTokens {
		logits, err := join(encoder, p.Output)
		if err != nil {
			return nil, err
		}
		if err := g.limits(len(logits)); err != nil {
			return nil, err
		}
		best := 0
		for i := 1; i < len(logits); i++ {
			if logits[i] > logits[best] {
				best = i
			}
		}
		if best == g.BlankID || best < firstDictionaryTokenID {
			return ids, nil
		}
		ids = append(ids, best)
		p.Token = best
		p.Output = nil
		if err := p.ensure(decode); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("rnnt: more than %d tokens on one encoder frame", maxTokens)
}

// Frames decodes the encoder output in sequence, carrying the prediction state over.
func (g Greedy) Frames(frames [][]float32, p *Prediction, decode DecodeFunc, join JoinFunc) ([]int, error) {
	var out []int
	for _, frame := range frames {
		ids, err := g.Frame(frame, p, decode, join)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	return out, nil
}
