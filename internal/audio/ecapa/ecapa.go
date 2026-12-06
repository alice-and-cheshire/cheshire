// Package ecapa runs Yandex's local ECAPA-TDNN body/head models.
// The biometrics stay in the caller's memory: the package writes nothing to disk
// and sends no embeddings over the network.
package ecapa

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"

	"github.com/alice-and-cheshire/cheshire/internal/audio/fbank"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

const (
	bodyBins   = 80 // mel bands at the body input
	bodyFrames = 20
	bodyWidth  = 128
	headFrames = 300
	headHop    = 75 // intersection=0.75 in Yandex's configuration
	Embedding  = 512
)

// graph is what Engine takes from a TFLite model. *tflite.Model implements it, tests
// substitute a fake: the head input layout is checked without a station.
type graph interface {
	SetInput(index int, data []byte) error
	Invoke() error
	Output(index int) ([]byte, error)
	ResizeInput(index int, shape []int) error
	Close() error
}

// Engine is one voice stream. Not thread-safe.
type Engine struct {
	features *fbank.Computer
	body     graph
	head     graph
	// headT is how many body frames the head input currently expects: ResizeInput reallocates
	// the tensors, and there is no point calling it for every utterance of the same length.
	headT   int
	pending [][]float32
	window  []float32
}

// Open loads body/head from dir; the fbank parameters come from features_config.json next
// to them (features.go).
func Open(lib *tflite.Library, dir string) (_ *Engine, err error) {
	e := &Engine{headT: 1} // the head is created with input [1,1,128]
	defer func() {
		if err != nil {
			_ = e.Close()
		}
	}()
	fcfg, err := LoadFeaturesConfig(dir)
	if err != nil {
		return nil, err
	}
	if fcfg.NumBins != bodyBins {
		return nil, fmt.Errorf("ecapa features: %d mel bins, body takes %d", fcfg.NumBins, bodyBins)
	}
	if e.features, err = fbank.New(fcfg); err != nil {
		return nil, err
	}
	body, err := lib.NewModelWithResolver(filepath.Join(dir, "body.tflite"), "next", false, false)
	if err != nil {
		return nil, fmt.Errorf("ecapa body: %w", err)
	}
	e.body = body
	head, err := lib.NewModelWithResolver(filepath.Join(dir, "head.tflite"), "next", false, false)
	if err != nil {
		return nil, fmt.Errorf("ecapa head: %w", err)
	}
	e.head = head
	return e, nil
}

// newEngine builds an Engine over ready graphs (tests).
func newEngine(fcfg fbank.Config, body, head graph) (*Engine, error) {
	features, err := fbank.New(fcfg)
	if err != nil {
		return nil, err
	}
	return &Engine{features: features, body: body, head: head, headT: 1}, nil
}

func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	if e.body != nil {
		_ = e.body.Close()
	}
	if e.head != nil {
		_ = e.head.Close()
	}
	e.body, e.head = nil, nil
	return nil
}

func (e *Engine) Reset() {
	e.pending = nil
	e.window = nil
	e.features.Reset()
}

// PushPCM returns a voiceprint for each full 300-frame window.
// Incomplete windows stay in the Engine until the next call or Reset.
func (e *Engine) PushPCM(pcm []int16) ([][]float32, error) {
	e.pending = append(e.pending, e.features.PushPCM(pcm)...)
	var out [][]float32
	for len(e.pending) >= bodyFrames {
		bodyOut, err := e.bodyChunk(e.pending[:bodyFrames])
		e.pending = e.pending[bodyFrames:]
		if err != nil {
			return nil, err
		}
		e.window = append(e.window, bodyOut...)
		for len(e.window) >= headFrames*bodyWidth {
			embedding, err := e.headWindow(e.window[:headFrames*bodyWidth])
			if err != nil {
				return nil, err
			}
			out = append(out, embedding)
			e.window = e.window[headHop*bodyWidth:]
		}
	}
	return out, nil
}

// bodyChunk runs body over bodyFrames fbank frames: bodyFrames×bodyWidth values.
func (e *Engine) bodyChunk(chunk [][]float32) ([]float32, error) {
	values := make([]float32, bodyFrames*80)
	for i, frame := range chunk {
		copy(values[i*80:], frame)
	}
	if err := e.body.SetInput(0, pcmle.Float32Bytes(values)); err != nil {
		return nil, err
	}
	if err := e.body.Invoke(); err != nil {
		return nil, fmt.Errorf("ecapa body invoke: %w", err)
	}
	data, err := e.body.Output(0)
	if err != nil {
		return nil, err
	}
	bodyOut, err := pcmle.DecodeFloat32(data)
	if err != nil || len(bodyOut) != bodyFrames*bodyWidth {
		return nil, fmt.Errorf("ecapa body output: %d values, err=%v", len(bodyOut), err)
	}
	return bodyOut, nil
}

// ModelVersion is the version of Utterance voiceprints (SpeechEnded.voiceprint_model). All
// versions have the same length (512), but they cannot be compared with each other: before 2026-11-29 the head saw one
// mean frame, and such voiceprints match nobody's current ones. Whenever what comes
// out of Utterance changes, the version changes.
const ModelVersion = "ecapa-tdnn-seq-1"

// ErrTooShort: the utterance is shorter than one body block (20 fbank frames, ~0.5 s).
var ErrTooShort = errors.New("ecapa: utterance shorter than one body block")

// Utterance gives one voiceprint for the whole utterance: the head sees all body frames at once.
// The head is attentive statistics pooling (input [1,-1,128]: convolutions, softmax over
// time, weighted mean and standard deviation, FC to 512), so it needs the whole
// sequence. Before 2026-11-29 it was fed one averaged frame (T=1): the deviation
// was zero, voiceprints of different people converged to a cosine of ~0.94, and the stock
// age/gender classifiers called everyone a woman (probe on VoxForge: with the
// sequence, 0.48 between people and 13 of 13 right for gender). Yandex's head window is
// 300 frames (7.2 s) and a command is shorter: the whole utterance is one window, and at 300
// frames it is exactly the stock window. Resets the stream state.
func (e *Engine) Utterance(pcm []int16) ([]float32, error) {
	e.Reset()
	defer e.Reset()
	frames := e.features.PushPCM(pcm)
	var seq []float32
	for len(frames) >= bodyFrames {
		out, err := e.bodyChunk(frames[:bodyFrames])
		frames = frames[bodyFrames:]
		if err != nil {
			return nil, err
		}
		seq = append(seq, out...)
	}
	if len(seq) == 0 {
		return nil, ErrTooShort
	}
	return e.headSeq(seq)
}

func (e *Engine) headWindow(window []float32) ([]float32, error) {
	return e.headSeq(window[:headFrames*bodyWidth])
}

// headSeq runs the head over a sequence of body frames (T×bodyWidth): a normalised
// voiceprint.
func (e *Engine) headSeq(seq []float32) ([]float32, error) {
	t := len(seq) / bodyWidth
	if t == 0 || len(seq)%bodyWidth != 0 {
		return nil, fmt.Errorf("ecapa head: %d values is not a multiple of %d", len(seq), bodyWidth)
	}
	if t != e.headT {
		if err := e.head.ResizeInput(0, []int{1, t, bodyWidth}); err != nil {
			e.headT = 0 // shape unknown: the next call reallocates again
			return nil, fmt.Errorf("ecapa head resize %d: %w", t, err)
		}
		e.headT = t
	}
	if err := e.head.SetInput(0, pcmle.Float32Bytes(seq)); err != nil {
		return nil, err
	}
	if err := e.head.Invoke(); err != nil {
		return nil, fmt.Errorf("ecapa head invoke: %w", err)
	}
	data, err := e.head.Output(0)
	if err != nil {
		return nil, err
	}
	embedding, err := pcmle.DecodeFloat32(data)
	if err != nil || len(embedding) != Embedding {
		return nil, fmt.Errorf("ecapa head output: %d, err=%v", len(embedding), err)
	}
	return Normalize(embedding)
}

// Normalize returns an L2-normalised copy of the embedding.
func Normalize(embedding []float32) ([]float32, error) {
	if len(embedding) != Embedding {
		return nil, fmt.Errorf("ecapa: embedding has %d values", len(embedding))
	}
	out := append([]float32(nil), embedding...)
	var sum float64
	for _, value := range out {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return nil, fmt.Errorf("ecapa: non-numeric embedding")
		}
		sum += float64(value) * float64(value)
	}
	if sum == 0 {
		return nil, fmt.Errorf("ecapa: zero embedding")
	}
	norm := math.Sqrt(sum)
	for i := range out {
		out[i] /= float32(norm)
	}
	return out, nil
}

// Compare is the cosine similarity of two normalised or raw voiceprints.
func Compare(a, b []float32) (float32, error) {
	if len(a) != Embedding || len(b) != Embedding {
		return 0, fmt.Errorf("ecapa: incompatible embeddings")
	}
	var dot, aa, bb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		aa += float64(a[i]) * float64(a[i])
		bb += float64(b[i]) * float64(b[i])
	}
	if aa == 0 || bb == 0 {
		return 0, fmt.Errorf("ecapa: zero embedding")
	}
	return float32(dot / math.Sqrt(aa*bb)), nil
}
