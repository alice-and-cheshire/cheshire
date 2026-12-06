package rnnt

import (
	"fmt"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// BatchDecodeFunc runs the prediction network for a set of hypotheses at once.
type BatchDecodeFunc func(tokens []int, states [][]float32) (outputs, nextStates [][]float32, err error)

// BatchJoinFunc runs the joint network for one encoder vector and a set of
// decoder vectors: logits[i] corresponds to decoders[i].
type BatchJoinFunc func(encoder []float32, decoders [][]float32) (logits [][]float32, err error)

func ensurePredictionBatch(predictions []Prediction, decode BatchDecodeFunc) error {
	var indices, tokens []int
	var states [][]float32
	for i := range predictions {
		if predictions[i].Output == nil {
			indices = append(indices, i)
			tokens = append(tokens, predictions[i].Token)
			states = append(states, predictions[i].State)
		}
	}
	if len(indices) == 0 {
		return nil
	}
	outputs, nextStates, err := decode(tokens, states)
	if err != nil {
		return err
	}
	if len(outputs) != len(indices) || len(nextStates) != len(indices) {
		return fmt.Errorf("rnnt: decoder batch %d/%d instead of %d", len(outputs), len(nextStates), len(indices))
	}
	for i, index := range indices {
		predictions[index].Output = outputs[i]
		predictions[index].State = nextStates[i]
	}
	return nil
}

func (e *Engine) decodeBatch(tokens []int, states [][]float32) ([][]float32, [][]float32, error) {
	n := len(tokens)
	if n != len(states) {
		return nil, nil, fmt.Errorf("rnnt: decoder batch tokens=%d states=%d", n, len(states))
	}
	batchSize := e.beamBatchSize
	if !e.decoderResized {
		if err := e.decoder.ResizeInput(0, []int{batchSize}); err != nil {
			return nil, nil, err
		}
		if err := e.decoder.ResizeInput(1, []int{batchSize, 4, 192}); err != nil {
			return nil, nil, err
		}
		e.decoderResized = true
	}
	tokenData := make([]byte, batchSize*4)
	stateData := make([]byte, batchSize*decoderStateValues*4)
	for i, token := range tokens {
		copy(tokenData[i*4:], pcmle.Int32Bytes(int32(token)))
		copy(stateData[i*decoderStateValues*4:], pcmle.Float32Bytes(states[i]))
	}
	if err := e.decoder.SetInput(0, tokenData); err != nil {
		return nil, nil, err
	}
	if err := e.decoder.SetInput(1, stateData); err != nil {
		return nil, nil, err
	}
	if err := e.decoder.Invoke(); err != nil {
		return nil, nil, fmt.Errorf("rnnt decoder batch: %w", err)
	}
	output, err := e.decoder.Output(0)
	if err != nil {
		return nil, nil, err
	}
	next, err := e.decoder.Output(1)
	if err != nil {
		return nil, nil, err
	}
	decoderOut, err := pcmle.DecodeFloat32(output)
	if err != nil || len(decoderOut) != batchSize*encoderWidth {
		return nil, nil, fmt.Errorf("rnnt: decoder batch output: %d, err=%v", len(decoderOut), err)
	}
	nextState, err := pcmle.DecodeFloat32(next)
	if err != nil || len(nextState) != batchSize*decoderStateValues {
		return nil, nil, fmt.Errorf("rnnt: decoder batch state: %d, err=%v", len(nextState), err)
	}
	outputs := make([][]float32, n)
	nextStates := make([][]float32, n)
	for i := range n {
		outputs[i] = decoderOut[i*encoderWidth : (i+1)*encoderWidth]
		nextStates[i] = nextState[i*decoderStateValues : (i+1)*decoderStateValues]
	}
	return outputs, nextStates, nil
}

func (e *Engine) joinBatch(encoder []float32, decoders [][]float32) ([][]float32, error) {
	n := len(decoders)
	batchSize := e.beamBatchSize
	if !e.jointResized {
		if err := e.joint.ResizeInput(0, []int{batchSize, encoderWidth}); err != nil {
			return nil, err
		}
		if err := e.joint.ResizeInput(1, []int{batchSize, encoderWidth}); err != nil {
			return nil, err
		}
		e.jointResized = true
	}
	encoderData := make([]byte, 0, batchSize*encoderWidth*4)
	decoderData := make([]byte, 0, batchSize*encoderWidth*4)
	for range batchSize {
		encoderData = append(encoderData, pcmle.Float32Bytes(encoder)...)
	}
	for _, decoder := range decoders {
		decoderData = append(decoderData, pcmle.Float32Bytes(decoder)...)
	}
	decoderData = append(decoderData, make([]byte, (batchSize-n)*encoderWidth*4)...)
	if err := e.joint.SetInput(0, decoderData); err != nil {
		return nil, err
	}
	if err := e.joint.SetInput(1, encoderData); err != nil {
		return nil, err
	}
	if err := e.joint.Invoke(); err != nil {
		return nil, fmt.Errorf("rnnt joint batch: %w", err)
	}
	data, err := e.joint.Output(0)
	if err != nil {
		return nil, err
	}
	logits, err := pcmle.DecodeFloat32(data)
	if err == nil && e.cfg.Debug && e.joinCalls < 10 {
		fmt.Printf("rnnt joint top=%v\n", topLogits(logits[:1004], 8))
	}
	e.joinCalls++
	if err != nil || len(logits) != batchSize*1004 {
		return nil, fmt.Errorf("rnnt: joint batch output: %d, err=%v", len(logits), err)
	}
	out := make([][]float32, n)
	for i := range n {
		out[i] = logits[i*1004 : (i+1)*1004]
	}
	return out, nil
}
