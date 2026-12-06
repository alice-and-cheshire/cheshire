package rnnt

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

const eouStateValues = 2 * 64

// EOUResult holds the probabilities of the two classifiers on one fbank frame. EOUHead
// is used for the end of an utterance, Partial for an early hint to the decoder.
type EOUResult struct {
	Frame       int
	EOUHead     float32
	Partial     float32
	Aggregation float32 // aggregation norm, for checking the encoder EOU path
}

// EOU runs encoder_eou_rnn and fbank_eou_rnn and does not affect the ASR beam.
// The decision to finish stays with the calling code/external VAD.
type EOU struct {
	encoder      graph
	fbank        graph
	encoderState []float32
	fbankState   []float32
	aggregation  []float32
	buffer       []float32
	initial      []byte
	pos          int32
	results      []EOUResult
}

func OpenEOU(lib *tflite.Library, dir string) (_ *EOU, err error) {
	e := &EOU{}
	defer func() {
		if err != nil {
			_ = e.Close()
		}
	}()
	for _, item := range []struct {
		name string
		dst  *graph
	}{
		{"encoder_eou_rnn_fp32_opt_pc.tflite", &e.encoder},
		{"fbank_eou_rnn_fp32_opt_pc.tflite", &e.fbank},
	} {
		m, err := lib.NewModelWithResolverThreads(filepath.Join(dir, "rnnt_recognizer", item.name), "FULL", true, false, 2)
		if err != nil {
			return nil, fmt.Errorf("rnnt eou: %s: %w", item.name, err)
		}
		*item.dst = m
	}
	e.initial, err = os.ReadFile(filepath.Join(dir, "rnnt_recognizer", "aggregation_init_state.bin"))
	if err != nil {
		return nil, err
	}
	e.aggregation, err = pcmle.DecodeFloat32(e.initial)
	if err != nil || len(e.aggregation) != 64 {
		return nil, fmt.Errorf("rnnt eou: aggregation init: %d values, err=%v", len(e.aggregation), err)
	}
	e.initial = append([]byte(nil), e.initial...)
	e.encoderState = make([]float32, eouStateValues)
	e.fbankState = make([]float32, eouStateValues)
	return e, nil
}

func (e *EOU) Close() error {
	if e == nil {
		return nil
	}
	for _, model := range []graph{e.encoder, e.fbank} {
		if model != nil {
			_ = model.Close()
		}
	}
	e.encoder, e.fbank = nil, nil
	return nil
}

func (e *EOU) Reset() {
	clear(e.encoderState)
	clear(e.fbankState)
	e.aggregation, _ = pcmle.DecodeFloat32(e.initial)
	e.buffer = nil
	e.pos = 0
	e.results = nil
}

// PushEncoder aggregates one out_0_logits frame (not the joint projection).
func (e *EOU) PushEncoder(frame []float32) error {
	if len(frame) != encoderWidth {
		return fmt.Errorf("rnnt eou: encoder frame has %d values", len(frame))
	}
	if err := e.encoder.SetInput(0, pcmle.Float32Bytes(e.buffer)); err != nil {
		return err
	}
	if err := e.encoder.SetInput(1, pcmle.Float32Bytes(e.encoderState)); err != nil {
		return err
	}
	if err := e.encoder.SetInput(2, pcmle.Float32Bytes(frame)); err != nil {
		return err
	}
	if err := e.encoder.Invoke(); err != nil {
		return fmt.Errorf("rnnt eou encoder: %w", err)
	}
	aggregation, err := e.encoder.Output(0)
	if err != nil {
		return err
	}
	state, err := e.encoder.Output(1)
	if err != nil {
		return err
	}
	buffer, err := e.encoder.Output(2)
	if err != nil {
		return err
	}
	e.aggregation, err = pcmle.DecodeFloat32(aggregation)
	if err != nil || len(e.aggregation) != 64 {
		return fmt.Errorf("rnnt eou aggregation: %d, err=%v", len(e.aggregation), err)
	}
	e.encoderState, err = pcmle.DecodeFloat32(state)
	if err != nil || len(e.encoderState) != eouStateValues {
		return fmt.Errorf("rnnt eou encoder state: %d, err=%v", len(e.encoderState), err)
	}
	e.buffer, err = pcmle.DecodeFloat32(buffer)
	if err != nil {
		return err
	}
	return nil
}

// PushFbank returns the probabilities on the next new fbank frame.
func (e *EOU) PushFbank(frame []float32) (EOUResult, error) {
	if len(frame) != 80 {
		return EOUResult{}, fmt.Errorf("rnnt eou: fbank frame has %d values", len(frame))
	}
	if err := e.fbank.SetInput(0, pcmle.Int32Bytes(e.pos)); err != nil {
		return EOUResult{}, err
	}
	if err := e.fbank.SetInput(1, pcmle.Float32Bytes(e.aggregation)); err != nil {
		return EOUResult{}, err
	}
	if err := e.fbank.SetInput(2, pcmle.Float32Bytes(e.fbankState)); err != nil {
		return EOUResult{}, err
	}
	if err := e.fbank.SetInput(3, pcmle.Float32Bytes(frame)); err != nil {
		return EOUResult{}, err
	}
	if err := e.fbank.Invoke(); err != nil {
		return EOUResult{}, fmt.Errorf("rnnt eou fbank: %w", err)
	}
	// Signature: out_0_logits = graph output 2, out_1_state = graph output 3.
	data, err := e.fbank.Output(2)
	if err != nil {
		return EOUResult{}, err
	}
	state, err := e.fbank.Output(3)
	if err != nil {
		return EOUResult{}, err
	}
	logits, err := pcmle.DecodeFloat32(data)
	if err != nil || len(logits) != 4 {
		return EOUResult{}, fmt.Errorf("rnnt eou logits: %d, err=%v", len(logits), err)
	}
	e.fbankState, err = pcmle.DecodeFloat32(state)
	if err != nil || len(e.fbankState) != eouStateValues {
		return EOUResult{}, fmt.Errorf("rnnt eou fbank state: %d, err=%v", len(e.fbankState), err)
	}
	aggregationNorm := float32(0)
	for _, v := range e.aggregation {
		aggregationNorm += v * v
	}
	result := EOUResult{Frame: int(e.pos), EOUHead: logits[1], Partial: logits[3], Aggregation: aggregationNorm}
	e.pos++
	e.results = append(e.results, result)
	return result, nil
}

func (e *EOU) Results() []EOUResult {
	return append([]EOUResult(nil), e.results...)
}

// eouFrameRanges returns the new fbank frames that correspond to an encoder frame.
// The returned indices are relative to the start of the chunk's new part.
func eouFrameRanges(outputLimit, newFeatureFrames int) [][2]int {
	var out [][2]int
	for i := range outputLimit {
		start := i * 4
		end := min(start+4, newFeatureFrames)
		if start < end {
			out = append(out, [2]int{start, end})
		}
	}
	return out
}
