package rnnt

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/fbank"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

const (
	encoderInputFrames  = 52
	encoderStrideFrames = 40 // 10 outputs with time-striding 4; 12 frames stay as context
	encoderOutputFrames = 10
	encoderWidth        = 512
	decoderStateValues  = 4 * 192
	kvCacheValues       = 10 * 8 * 80 * 64
)

// Config is the full dynamic set from custom_asr_lingware_models.
// EndpointFrame, SkipASR and Debug are diagnostics for cmd/rnnt-check (analysing the
// model on a live station); audiod does not set them, zero values are the working mode.
type Config struct {
	Dir               string
	BlankID           int
	MaxTokensPerFrame int
	BeamSize          int
	FrameTopLimit     int
	EOSID             int
	EncoderOutput     int  // in this model 0 and 2 have the same shape; 0 is out_2_joint_proj
	EndpointFrame     int  // diagnostic: the last index processed; 0 means all frames
	UseEOU            bool // run the EOU graphs; the boundary decision stays with the VAD
	SkipASR           bool // diagnostic EOU-only: do not run decoder/joint
	Debug             bool // top logits in the rnnt-check diagnostics
}

// Engine is a stateful offline/beam-search RNNT. One Engine serves one utterance
// and is not thread-safe. The speech boundary comes from an external VAD; LM is off in Yandex's config.
type Engine struct {
	cfg      Config
	dict     Dictionary
	features *fbank.Computer
	encoder  graph
	decoder  graph
	joint    graph
	eou      *EOU
	beam     *Beam

	pending        [][]float32
	pendingNew     int // excluding the 12 frames that already took part in the previous chunk
	chunkPos       int32
	encoderFrames  int
	beamBatchSize  int
	decoderResized bool
	jointResized   bool
	kvCache        []float32
	joinCalls      int
}

// Open creates the three graphs through the FULL resolver and initialises empty states.
func Open(lib *tflite.Library, cfg Config) (_ *Engine, err error) {
	if cfg.Dir == "" {
		return nil, fmt.Errorf("rnnt: empty model directory")
	}
	e := newEngine(cfg)
	defer func() {
		if err != nil {
			_ = e.Close()
		}
	}()

	file, err := os.Open(filepath.Join(cfg.Dir, "rnnt_recognizer", "subword_dict.txt"))
	if err != nil {
		return nil, err
	}
	e.dict, err = ReadDictionary(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	e.features, err = fbank.New(fbank.Config{
		SampleRate: 16000, FrameLength: 20 * time.Millisecond, FrameShift: 10 * time.Millisecond,
		NumBins: 80, Preemphasis: 0.97, Dither: 0.001, RemoveDC: true, SnipEdges: true,
	})
	if err != nil {
		return nil, err
	}
	for _, model := range []struct {
		name string
		dst  *graph
	}{
		{"encoder_fp32_opt_pc.tflite", &e.encoder},
		{"decoder_fp32_opt_pc.tflite", &e.decoder},
		{"joint_fp32_opt_pc.tflite", &e.joint},
	} {
		m, err := lib.NewModelWithResolverThreads(filepath.Join(cfg.Dir, "rnnt_recognizer", model.name), "FULL", true, false, 2)
		if err != nil {
			return nil, fmt.Errorf("rnnt: %s: %w", model.name, err)
		}
		*model.dst = m
	}
	if cfg.UseEOU {
		e.eou, err = OpenEOU(lib, cfg.Dir)
		if err != nil {
			return nil, err
		}
	}
	return e, nil
}

// newEngine builds an Engine without graphs, dictionary and fbank: default values, an empty
// KV cache and beam.
func newEngine(cfg Config) *Engine {
	if cfg.BlankID == 0 {
		cfg.BlankID = 1003 // the last logit; confirmed with top logits on the live model
	}
	if cfg.EOSID == 0 {
		cfg.EOSID = 2
	}
	e := &Engine{cfg: cfg, chunkPos: 1}
	e.beamBatchSize = cfg.BeamSize
	if e.beamBatchSize <= 0 {
		e.beamBatchSize = 7
	}
	e.kvCache = make([]float32, kvCacheValues)
	// Token zero is start-of-sequence in this model; blank=1003 is never fed to the prediction
	// network separately, not even at the start of an utterance.
	e.beam = NewBeam(cfg.BlankID, cfg.EOSID, cfg.BeamSize, cfg.FrameTopLimit, cfg.MaxTokensPerFrame,
		Prediction{State: make([]float32, decoderStateValues)})
	return e
}

// Close frees the graphs but does not unload the Library passed in.
func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	for _, model := range []graph{e.encoder, e.decoder, e.joint} {
		if model != nil {
			_ = model.Close()
		}
	}
	e.encoder, e.decoder, e.joint = nil, nil, nil
	if e.eou != nil {
		_ = e.eou.Close()
		e.eou = nil
	}
	return nil
}

// Reset starts a new utterance without recreating the interpreters.
func (e *Engine) Reset() {
	e.pending = nil
	e.pendingNew = 0
	e.chunkPos = 1
	e.encoderFrames = 0
	clear(e.kvCache)
	e.beam.Reset(Prediction{State: make([]float32, decoderStateValues)})
	if e.eou != nil {
		e.eou.Reset()
	}
	e.joinCalls = 0
	e.features.Reset()
}

// EOUResults returns the diagnostic probabilities on the new fbank frames.
func (e *Engine) EOUResults() []EOUResult {
	if e.eou == nil {
		return nil
	}
	return e.eou.Results()
}

// PushPCM processes full 52-frame chunks and returns only the new text.
func (e *Engine) PushPCM(pcm []int16) (string, error) {
	return e.PushFeatures(e.features.PushPCM(pcm))
}

// PushFeatures feeds ready Kaldi frames directly, bypassing the Computer. This
// is used to check feature extraction independently and for diagnostics.
func (e *Engine) PushFeatures(frames [][]float32) (string, error) {
	e.pending = append(e.pending, frames...)
	e.pendingNew += len(frames)
	var out string
	for len(e.pending) >= encoderInputFrames {
		chunk := e.pending[:encoderInputFrames]
		// The next call gets 40 new frames and 12 frames of left
		// context, like the streaming encoder in maind.
		e.pending = e.pending[encoderStrideFrames:]
		e.pendingNew -= encoderStrideFrames
		newFrames := encoderStrideFrames
		if e.chunkPos == 1 {
			newFrames = encoderInputFrames
		}
		text, err := e.processChunk(chunk, encoderOutputFrames, newFrames)
		if err != nil {
			return "", err
		}
		out = text
	}
	return out, nil
}

// Flush processes the incomplete tail and adds the EOS score on the last frame
// of speech, not on an artificial padding tail.
func (e *Engine) Flush() (string, error) {
	if e.cfg.SkipASR {
		return "", nil
	}
	if e.pendingNew > 0 {
		chunk := append([][]float32(nil), e.pending...)
		for len(chunk) < encoderInputFrames {
			frame := make([]float32, 80)
			for i := range frame {
				frame[i] = -16
			}
			chunk = append(chunk, frame)
		}
		validOutputs := min(encoderOutputFrames, (e.pendingNew+3)/4)
		newFrames := e.pendingNew
		e.pending = nil
		e.pendingNew = 0
		if _, err := e.processChunk(chunk, validOutputs, newFrames); err != nil {
			return "", err
		}
	}
	ids, _, err := e.beam.Finalize(e.joinBatch)
	if err != nil {
		return "", err
	}
	return e.dict.Text(ids)
}

func (e *Engine) processChunk(frames [][]float32, outputLimit, newFeatureFrames int) (string, error) {
	features, err := chunkFeatures(frames, newFeatureFrames)
	if err != nil {
		return "", err
	}
	encodedValues, err := e.encode(features)
	if err != nil {
		return "", err
	}
	e.chunkPos++ // the chunk index, not the absolute fbank frame: GATHER confirmed this

	if e.eou != nil {
		if err := e.pushEOU(frames, outputLimit, newFeatureFrames); err != nil {
			return "", err
		}
	}
	if e.cfg.SkipASR {
		return "", nil
	}
	if err := e.decodeFrames(encodedValues, outputLimit); err != nil {
		return "", err
	}
	return e.dict.Text(e.beam.BestIDs())
}

// chunkFeatures checks a chunk and lays its frames out back to back: the encoder input.
func chunkFeatures(frames [][]float32, newFeatureFrames int) ([]float32, error) {
	if len(frames) != encoderInputFrames {
		return nil, fmt.Errorf("rnnt: chunk has %d frames", len(frames))
	}
	features := make([]float32, encoderInputFrames*80)
	for i, frame := range frames {
		if len(frame) != 80 {
			return nil, fmt.Errorf("rnnt: fbank frame has %d values", len(frame))
		}
		copy(features[i*80:], frame)
	}
	if newFeatureFrames < 0 || newFeatureFrames > len(frames) {
		return nil, fmt.Errorf("rnnt: %d new fbank frames of %d", newFeatureFrames, len(frames))
	}
	return features, nil
}

// encode runs the encoder on a chunk: it updates the KV cache and returns the output
// cfg.EncoderOutput (encoderOutputFrames vectors of encoderWidth).
func (e *Engine) encode(features []float32) ([]float32, error) {
	if err := e.encoder.SetInput(0, pcmle.Int32Bytes(e.chunkPos)); err != nil {
		return nil, err
	}
	if err := e.encoder.SetInput(1, pcmle.Float32Bytes(features)); err != nil {
		return nil, err
	}
	if err := e.encoder.SetInput(2, pcmle.Float32Bytes(e.kvCache)); err != nil {
		return nil, err
	}
	if err := e.encoder.Invoke(); err != nil {
		return nil, fmt.Errorf("rnnt encoder: %w", err)
	}
	cache, err := e.encoder.Output(1)
	if err != nil {
		return nil, err
	}
	e.kvCache, err = pcmle.DecodeFloat32(cache)
	if err != nil || len(e.kvCache) != kvCacheValues {
		return nil, fmt.Errorf("rnnt: KV cache: %d values, err=%v", len(e.kvCache), err)
	}
	encoded, err := e.encoder.Output(e.cfg.EncoderOutput)
	if err != nil {
		return nil, err
	}
	encodedValues, err := pcmle.DecodeFloat32(encoded)
	if err != nil || len(encodedValues) != encoderOutputFrames*encoderWidth {
		return nil, fmt.Errorf("rnnt: encoder output: %d values, err=%v", len(encodedValues), err)
	}
	return encodedValues, nil
}

// pushEOU feeds encoder output 2 and the chunk's new fbank frames to EOU.
func (e *Engine) pushEOU(frames [][]float32, outputLimit, newFeatureFrames int) error {
	raw, err := e.encoder.Output(2)
	if err != nil {
		return err
	}
	eouValues, err := pcmle.DecodeFloat32(raw)
	if err != nil || len(eouValues) != encoderOutputFrames*encoderWidth {
		return fmt.Errorf("rnnt: EOU encoder output: %d values, err=%v", len(eouValues), err)
	}
	firstNew := len(frames) - newFeatureFrames
	for i, bounds := range eouFrameRanges(min(outputLimit, encoderOutputFrames), newFeatureFrames) {
		if err := e.eou.PushEncoder(eouValues[i*encoderWidth : (i+1)*encoderWidth]); err != nil {
			return err
		}
		// One encoder frame corresponds to four fbank frames.
		// The left context is not part of this range and is not duplicated.
		for _, frame := range frames[firstNew+bounds[0] : firstNew+bounds[1]] {
			if _, err := e.eou.PushFbank(frame); err != nil {
				return err
			}
		}
	}
	return nil
}

// decodeFrames runs the beam over the first outputLimit encoder vectors (up to EndpointFrame,
// if set).
func (e *Engine) decodeFrames(encodedValues []float32, outputLimit int) error {
	for i := range min(outputLimit, encoderOutputFrames) {
		if e.cfg.EndpointFrame > 0 && e.encoderFrames > e.cfg.EndpointFrame {
			break
		}
		frame := encodedValues[i*encoderWidth : (i+1)*encoderWidth]
		if err := e.beam.Frame(frame, e.decodeBatch, e.joinBatch); err != nil {
			return err
		}
		e.encoderFrames++
	}
	return nil
}

func topLogits(logits []float32, n int) []int {
	ids := make([]int, len(logits))
	for i := range ids {
		ids[i] = i
	}
	sort.SliceStable(ids, func(i, j int) bool { return logits[ids[i]] > logits[ids[j]] })
	return ids[:min(n, len(ids))]
}
