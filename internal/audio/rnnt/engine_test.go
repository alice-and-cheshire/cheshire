package rnnt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/golden"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

// fakeGraph is a deterministic graph: the outputs are pseudo-random numbers from a hash of all
// inputs, and every call is written to a shared log (hash). fail fails the call with that
// name ("SetInput1", "Invoke", "Output2"), short shortens the output by one value.
type fakeGraph struct {
	name    string
	log     hash.Hash64
	sizes   func(batch int) map[int]int // output → number of float32
	batch   int
	inputs  map[int][]byte
	outputs map[int][]byte
	fail    string
	short   int
	calls   int
}

var errFake = errors.New("fake: refused")

func newFakeGraph(name string, log hash.Hash64, sizes func(batch int) map[int]int) *fakeGraph {
	return &fakeGraph{name: name, log: log, sizes: sizes, batch: 1, inputs: map[int][]byte{}, short: -1}
}

func (g *fakeGraph) note(op string, index int, data []byte) error {
	g.calls++
	fmt.Fprintf(g.log, "%s.%s%d:", g.name, op, index)
	g.log.Write(data)
	if g.fail == fmt.Sprintf("%s%d", op, index) || (op == "Invoke" && g.fail == "Invoke") {
		return errFake
	}
	return nil
}

func (g *fakeGraph) SetInput(index int, data []byte) error {
	if err := g.note("SetInput", index, data); err != nil {
		return err
	}
	g.inputs[index] = append([]byte(nil), data...)
	return nil
}

func (g *fakeGraph) ResizeInput(index int, shape []int) error {
	if err := g.note("ResizeInput", index, []byte(fmt.Sprint(shape))); err != nil {
		return err
	}
	if index == 0 {
		g.batch = shape[0]
	}
	return nil
}

func (g *fakeGraph) Invoke() error {
	if err := g.note("Invoke", 0, nil); err != nil {
		return err
	}
	seed := fnv.New64a()
	keys := make([]int, 0, len(g.inputs))
	for k := range g.inputs {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		seed.Write(g.inputs[k])
	}
	x := seed.Sum64()
	g.outputs = map[int][]byte{}
	for index, n := range g.sizes(g.batch) {
		if index == g.short {
			n--
		}
		out := make([]byte, 4*n)
		s := x + uint64(index)*0x9e3779b97f4a7c15
		for i := range n {
			s += 0x9e3779b97f4a7c15
			z := s
			z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
			z = (z ^ (z >> 27)) * 0x94d049bb133111eb
			z ^= z >> 31
			v := float32(z>>40)/float32(1<<24)*2 - 1 // [-1, 1)
			binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(v))
		}
		g.outputs[index] = out
	}
	return nil
}

func (g *fakeGraph) Output(index int) ([]byte, error) {
	if err := g.note("Output", index, nil); err != nil {
		return nil, err
	}
	return g.outputs[index], nil
}

func (g *fakeGraph) Close() error { return nil }

// fakeEngine is an Engine on fake graphs with a dictionary of 1000 tokens "▁t<id>".
type fakeEngine struct {
	*Engine
	log                                 hash.Hash64
	encoder, decoder, joint, eouE, eouF *fakeGraph
}

func newFakeEngine(t *testing.T, cfg Config) *fakeEngine {
	t.Helper()
	log := fnv.New64a()
	f := &fakeEngine{Engine: newEngine(cfg), log: log}
	f.encoder = newFakeGraph("encoder", log, func(int) map[int]int {
		return map[int]int{0: encoderOutputFrames * encoderWidth, 1: kvCacheValues, 2: encoderOutputFrames * encoderWidth}
	})
	f.decoder = newFakeGraph("decoder", log, func(b int) map[int]int {
		return map[int]int{0: b * encoderWidth, 1: b * decoderStateValues}
	})
	f.joint = newFakeGraph("joint", log, func(b int) map[int]int { return map[int]int{0: b * 1004} })
	f.Engine.encoder, f.Engine.decoder, f.Engine.joint = f.encoder, f.decoder, f.joint
	var dict strings.Builder
	for id := firstDictionaryTokenID; id < 1004; id++ {
		fmt.Fprintf(&dict, "▁t%d 1\n", id)
	}
	d, err := ReadDictionary(strings.NewReader(dict.String()))
	if err != nil {
		t.Fatal(err)
	}
	f.dict = d
	if cfg.UseEOU {
		f.eouE = newFakeGraph("eou-encoder", log, func(int) map[int]int { return map[int]int{0: 64, 1: eouStateValues, 2: 32} })
		f.eouF = newFakeGraph("eou-fbank", log, func(int) map[int]int { return map[int]int{2: 4, 3: eouStateValues} })
		initial := pcmle.Float32Bytes(make([]float32, 64))
		agg, _ := pcmle.DecodeFloat32(initial)
		f.eou = &EOU{encoder: f.eouE, fbank: f.eouF, initial: initial, aggregation: agg,
			encoderState: make([]float32, eouStateValues), fbankState: make([]float32, eouStateValues)}
	}
	return f
}

// fakeFrames returns n fbank frames of 80 values, deterministically.
func fakeFrames(n int) [][]float32 {
	out := make([][]float32, n)
	for i := range out {
		out[i] = make([]float32, 80)
		for j := range out[i] {
			out[i][j] = float32(math.Sin(float64(i*80+j))) * 8
		}
	}
	return out
}

// run feeds frames in pieces and returns the log (texts, number of EOU results and the hash of graph
// calls) and the EOU results themselves. They are compared with a tolerance, not a hash: the last bits of float32
// depend on the architecture (arm64 fuses multiply and add, amd64 does not).
func (f *fakeEngine) run(frames [][]float32, step int) (string, []EOUResult) {
	var b strings.Builder
	for i := 0; i < len(frames); i += step {
		text, err := f.PushFeatures(frames[i:min(i+step, len(frames))])
		fmt.Fprintf(&b, "push %d: %q %v\n", i, text, err)
	}
	text, err := f.Flush()
	fmt.Fprintf(&b, "flush: %q %v\n", text, err)
	results := f.EOUResults()
	fmt.Fprintf(&b, "eou: %d results\n", len(results))
	fmt.Fprintf(&b, "graphs: hash %x, calls encoder=%d decoder=%d joint=%d, encoder frames %d\n",
		f.log.Sum64(), f.encoder.calls, f.decoder.calls, f.joint.calls, f.encoderFrames)
	return b.String(), results
}

// eouTolerance is the tolerance for comparing EOU results with testdata/engine.eou.txt: between arm64 and
// amd64 they differ by ~2e-6 (values up to ~25), while behaviour changes move them by orders of magnitude more.
const eouTolerance = 1e-4

// checkEOU compares the lines "case frame EOUHead Partial Aggregation" with the file: frames and
// the line count exactly, probabilities within eouTolerance.
func checkEOU(t *testing.T, path, got string) {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
	if len(gl) != len(wl) {
		t.Fatalf("EOU: %d lines, %s has %d", len(gl), path, len(wl))
	}
	for i := range gl {
		g, w := strings.Fields(gl[i]), strings.Fields(wl[i])
		if len(g) != len(w) {
			t.Fatalf("EOU, line %d: %q, %s has %q", i+1, gl[i], path, wl[i])
		}
		for j := range g {
			if g[j] == w[j] {
				continue
			}
			gv, gerr := strconv.ParseFloat(g[j], 64)
			wv, werr := strconv.ParseFloat(w[j], 64)
			if j < 2 || gerr != nil || werr != nil || math.Abs(gv-wv) > eouTolerance {
				t.Errorf("EOU, line %d: %q, %s has %q", i+1, gl[i], path, wl[i])
				break
			}
		}
	}
}

// TestEngineCharacterisation pins what the Engine does with the graphs on chunks, the tail and
// EOU (the order and content of calls as a log hash, texts, EOU results) and which
// errors processChunk returns. Recorded from the code before processChunk was split
// (testdata/engine.golden.txt and engine.eou.txt, -update rewrites both); it changes only
// together with behaviour.
func TestEngineCharacterisation(t *testing.T) {
	var b, eou strings.Builder
	for _, c := range []struct {
		name string
		cfg  Config
		n    int
	}{
		{"asr", Config{BeamSize: 4, FrameTopLimit: 4, MaxTokensPerFrame: 3}, 150},
		{"asr+eou", Config{BeamSize: 3, FrameTopLimit: 4, MaxTokensPerFrame: 2, UseEOU: true}, 101},
		{"eou-only", Config{UseEOU: true, SkipASR: true}, 97},
		{"endpoint", Config{BeamSize: 2, FrameTopLimit: 3, MaxTokensPerFrame: 2, EndpointFrame: 7}, 140},
		{"encoder-output-2", Config{BeamSize: 2, MaxTokensPerFrame: 2, EncoderOutput: 2}, 60},
	} {
		journal, results := newFakeEngine(t, c.cfg).run(fakeFrames(c.n), 33)
		fmt.Fprintf(&b, "== %s\n%s", c.name, journal)
		for _, r := range results {
			fmt.Fprintf(&eou, "%s %d %.6f %.6f %.6f\n", c.name, r.Frame, r.EOUHead, r.Partial, r.Aggregation)
		}
	}

	frames := fakeFrames(encoderInputFrames)
	bad := fakeFrames(encoderInputFrames)
	bad[7] = bad[7][:79]
	for _, c := range []struct {
		name   string
		frames [][]float32
		fresh  int
		eou    bool
		breaks func(f *fakeEngine)
	}{
		{"51 frames", frames[:51], 40, false, nil},
		{"short frame", bad, 40, false, nil},
		{"fresh -1", frames, -1, false, nil},
		{"fresh 53", frames, 53, false, nil},
		{"encoder SetInput0", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "SetInput0" }},
		{"encoder SetInput1", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "SetInput1" }},
		{"encoder SetInput2", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "SetInput2" }},
		{"encoder Invoke", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "Invoke" }},
		{"encoder Output1", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "Output1" }},
		{"encoder Output0", frames, 40, false, func(f *fakeEngine) { f.encoder.fail = "Output0" }},
		{"encoder Output2", frames, 40, true, func(f *fakeEngine) { f.encoder.fail = "Output2" }},
		{"short kv cache", frames, 40, false, func(f *fakeEngine) { f.encoder.short = 1 }},
		{"short encoded", frames, 40, false, func(f *fakeEngine) { f.encoder.short = 0 }},
		{"short eou encoded", frames, 40, true, func(f *fakeEngine) { f.encoder.short = 2 }},
		{"eou encoder Invoke", frames, 40, true, func(f *fakeEngine) { f.eouE.fail = "Invoke" }},
		{"eou fbank SetInput0", frames, 40, true, func(f *fakeEngine) { f.eouF.fail = "SetInput0" }},
		{"decoder ResizeInput0", frames, 40, false, func(f *fakeEngine) { f.decoder.fail = "ResizeInput0" }},
		{"joint Invoke", frames, 40, false, func(f *fakeEngine) { f.joint.fail = "Invoke" }},
	} {
		f := newFakeEngine(t, Config{BeamSize: 2, MaxTokensPerFrame: 2, UseEOU: c.eou})
		if c.breaks != nil {
			c.breaks(f)
		}
		text, err := f.processChunk(c.frames, encoderOutputFrames, c.fresh)
		fmt.Fprintf(&b, "== error %s: %q %v; chunk %d, encoder frames %d\n", c.name, text, err, f.chunkPos, f.encoderFrames)
	}

	got := b.String()
	path := filepath.Join("testdata", "engine.golden.txt")
	eouPath := filepath.Join("testdata", "engine.eou.txt")
	if golden.Update() {
		golden.Write(t, eouPath, []byte(eou.String()))
	}
	checkEOU(t, eouPath, eou.String())
	golden.Check(t, path, []byte(got))
}
