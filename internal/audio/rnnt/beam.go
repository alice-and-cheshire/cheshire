package rnnt

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const firstDictionaryTokenID = 4

// Beam is a streaming RNNT beam search with the parameters of the factory config. The prediction
// output stays in the hypothesis between blank frames, and service IDs never reach the text.
type Beam struct {
	BlankID           int
	EOSID             int
	Size              int
	TopK              int
	MaxTokensPerFrame int

	hypotheses []beamHypothesis
	lastFrame  []float32
}

type beamHypothesis struct {
	ids        []int
	score      float64
	prediction Prediction
}

func NewBeam(blankID, eosID, size, topK, maxTokens int, prediction Prediction) *Beam {
	if size <= 0 {
		size = 7
	}
	if topK <= 0 {
		topK = 8
	}
	if maxTokens <= 0 {
		maxTokens = 32
	}
	b := &Beam{BlankID: blankID, EOSID: eosID, Size: size, TopK: topK, MaxTokensPerFrame: maxTokens}
	b.Reset(prediction)
	return b
}

func (b *Beam) Reset(prediction Prediction) {
	b.hypotheses = []beamHypothesis{{prediction: prediction}}
	b.lastFrame = nil
}

// Frame extends the hypotheses on one encoder vector. Blank ends the frame;
// special IDs (SOS/EOS and service ones) do not run the prediction network like subwords.
func (b *Beam) Frame(encoder []float32, decode BatchDecodeFunc, join BatchJoinFunc) error {
	if len(b.hypotheses) == 0 {
		return fmt.Errorf("rnnt: empty beam")
	}
	b.lastFrame = append(b.lastFrame[:0], encoder...)
	active := b.hypotheses
	var finished []beamHypothesis
	for range b.MaxTokensPerFrame {
		expanded, more, err := b.step(encoder, active, finished, decode, join)
		if err != nil {
			return err
		}
		finished = mergeBeam(more, b.Size)
		active = mergeBeam(expanded, b.Size)
		if len(active) == 0 {
			b.hypotheses = finished
			return nil
		}
	}
	// After the limit the factory decoder ends the frame with the best blank hypotheses:
	// no blank in the current active set is not a model error.
	if len(finished) > 0 {
		b.hypotheses = finished
	} else {
		b.hypotheses = active
	}
	return nil
}

// step is one step of a frame: each active hypothesis is continued with the best tokens.
// Continuations with subword tokens go to expanded, blank ones are appended to finished.
func (b *Beam) step(encoder []float32, active, finished []beamHypothesis, decode BatchDecodeFunc, join BatchJoinFunc) ([]beamHypothesis, []beamHypothesis, error) {
	predictions, logitsBatch, err := scoreBatch(encoder, active, decode, join)
	if err != nil {
		return nil, nil, err
	}
	var expanded []beamHypothesis
	for index, hypothesis := range active {
		h := hypothesis
		h.prediction = predictions[index]
		logits := logitsBatch[index]
		if b.BlankID < 0 || b.BlankID >= len(logits) {
			return nil, nil, fmt.Errorf("rnnt: blank id %d outside %d logits", b.BlankID, len(logits))
		}
		expanded, finished = b.extend(h, logits, expanded, finished)
	}
	return expanded, finished, nil
}

// scoreBatch runs the prediction network for hypotheses without output and the joint over all hypotheses
// in one batch: predictions[i] and logits[i] belong to active[i].
func scoreBatch(encoder []float32, active []beamHypothesis, decode BatchDecodeFunc, join BatchJoinFunc) ([]Prediction, [][]float32, error) {
	predictions := make([]Prediction, len(active))
	for i := range active {
		predictions[i] = active[i].prediction
	}
	if err := ensurePredictionBatch(predictions, decode); err != nil {
		return nil, nil, err
	}
	decoders := make([][]float32, len(active))
	for i := range predictions {
		decoders[i] = predictions[i].Output
	}
	logitsBatch, err := join(encoder, decoders)
	if err != nil {
		return nil, nil, err
	}
	if len(logitsBatch) != len(active) {
		return nil, nil, fmt.Errorf("rnnt: joint batch %d instead of %d", len(logitsBatch), len(active))
	}
	return predictions, logitsBatch, nil
}

// extend continues hypothesis h with the best TopK tokens and blank (which is always among
// the candidates): blank ends it on this frame, a subword makes a new active hypothesis.
func (b *Beam) extend(h beamHypothesis, logits []float32, expanded, finished []beamHypothesis) ([]beamHypothesis, []beamHypothesis) {
	top := topLogits(logits, b.TopK)
	if !slices.Contains(top, b.BlankID) {
		top = append(top, b.BlankID)
	}
	baseScore := h.score
	for _, token := range top {
		score := baseScore + float64(logits[token])
		switch {
		case token == b.BlankID:
			h.score = score
			finished = append(finished, h)
		case token < firstDictionaryTokenID:
			// SOS/EOS affect only score/finalization, not the prediction state.
			continue
		default:
			p := h.prediction
			p.Token = token
			p.Output = nil
			ids := make([]int, len(h.ids)+1)
			copy(ids, h.ids)
			ids[len(h.ids)] = token
			expanded = append(expanded, beamHypothesis{ids: ids, score: score, prediction: p})
		}
	}
	return expanded, finished
}

func (b *Beam) BestIDs() []int {
	if len(b.hypotheses) == 0 {
		return nil
	}
	return b.hypotheses[0].ids
}

// Finalize adds the EOS score on the last encoder frame actually processed.
// Padding after speech is not used for this.
func (b *Beam) Finalize(join BatchJoinFunc) ([]int, float64, error) {
	if b.lastFrame != nil {
		decoders := make([][]float32, len(b.hypotheses))
		for i := range b.hypotheses {
			decoders[i] = b.hypotheses[i].prediction.Output
		}
		logitsBatch, err := join(b.lastFrame, decoders)
		if err != nil {
			return nil, 0, err
		}
		if len(logitsBatch) != len(b.hypotheses) {
			return nil, 0, fmt.Errorf("rnnt: joint batch %d instead of %d", len(logitsBatch), len(b.hypotheses))
		}
		for i := range b.hypotheses {
			h := &b.hypotheses[i]
			if b.EOSID < 0 || b.EOSID >= len(logitsBatch[i]) {
				return nil, 0, fmt.Errorf("rnnt: EOS id %d outside the logits", b.EOSID)
			}
			h.score += float64(logitsBatch[i][b.EOSID])
		}
		sort.SliceStable(b.hypotheses, func(i, j int) bool {
			return b.hypotheses[i].score > b.hypotheses[j].score
		})
	}
	if len(b.hypotheses) == 0 {
		return nil, math.Inf(-1), nil
	}
	return b.hypotheses[0].ids, b.hypotheses[0].score, nil
}

func mergeBeam(hypotheses []beamHypothesis, size int) []beamHypothesis {
	byIDs := make(map[string]int, len(hypotheses))
	merged := make([]beamHypothesis, 0, len(hypotheses))
	for _, h := range hypotheses {
		key := beamKey(h.ids)
		if index, ok := byIDs[key]; ok {
			old := &merged[index]
			old.score = logAdd(old.score, h.score)
			continue
		}
		byIDs[key] = len(merged)
		merged = append(merged, h)
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].score > merged[j].score })
	return merged[:min(size, len(merged))]
}

func beamKey(ids []int) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(strconv.Itoa(id))
		b.WriteByte(',')
	}
	return b.String()
}

func logAdd(a, b float64) float64 {
	if math.IsInf(a, -1) {
		return b
	}
	if math.IsInf(b, -1) {
		return a
	}
	m := max(a, b)
	return m + math.Log(math.Exp(a-m)+math.Exp(b-m))
}
