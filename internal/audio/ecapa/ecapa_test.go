package ecapa

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/fbank"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

func testEmbedding(indices ...int) []float32 {
	out := make([]float32, Embedding)
	for _, i := range indices {
		out[i] = 1
	}
	return out
}

func TestNormalizeAndCompare(t *testing.T) {
	a := testEmbedding(0)
	b := testEmbedding(0)
	c := testEmbedding(1)
	if similarity, err := Compare(a, b); err != nil || similarity != 1 {
		t.Fatalf("self = %v, %v", similarity, err)
	}
	if similarity, err := Compare(a, c); err != nil || similarity != 0 {
		t.Fatalf("orthogonal = %v, %v", similarity, err)
	}
	if _, err := Normalize(make([]float32, Embedding)); err == nil {
		t.Fatal("a zero embedding must give an error")
	}
}

func TestVoiceprintsIdentify(t *testing.T) {
	v := NewVoiceprints()
	if err := v.Set("owner", testEmbedding(0)); err != nil {
		t.Fatal(err)
	}
	name, score, ok, err := v.Identify(testEmbedding(0))
	if err != nil || !ok || name != "owner" || score != 1 {
		t.Fatalf("identify = %s %v %v %v", name, score, ok, err)
	}
	if _, _, ok, _ := v.Identify(testEmbedding(1)); ok {
		t.Fatal("an orthogonal embedding must not pass the threshold")
	}
	v.Remove("owner")
	if v.Len() != 0 {
		t.Fatal("enrollment not removed")
	}
}

// fakeGraph is a graph with a fixed input shape: SetInput takes exactly as many
// bytes as the last ResizeInput says, like real TFLite.
type fakeGraph struct {
	inBytes int
	out     func(in []float32) []float32
	resizes [][]int
	lastIn  []float32
	invokes int
	closed  bool
}

func (g *fakeGraph) SetInput(_ int, data []byte) error {
	if len(data) != g.inBytes {
		return fmt.Errorf("fake: input of %d bytes, want %d", len(data), g.inBytes)
	}
	g.lastIn, _ = pcmle.DecodeFloat32(data)
	return nil
}
func (g *fakeGraph) Invoke() error { g.invokes++; return nil }
func (g *fakeGraph) Output(int) ([]byte, error) {
	return pcmle.Float32Bytes(g.out(g.lastIn)), nil
}
func (g *fakeGraph) ResizeInput(_ int, shape []int) error {
	g.resizes = append(g.resizes, append([]int(nil), shape...))
	n := 4
	for _, d := range shape {
		n *= d
	}
	g.inBytes = n
	return nil
}
func (g *fakeGraph) Close() error { g.closed = true; return nil }

// fakeBody: every body frame = the call number, the head must get them in order.
func fakeBody() *fakeGraph {
	calls := 0
	return &fakeGraph{inBytes: bodyFrames * 80 * 4, out: func([]float32) []float32 {
		calls++
		out := make([]float32, bodyFrames*bodyWidth)
		for i := range out {
			out[i] = float32(calls)
		}
		return out
	}}
}

// fakeHead: 512 values, the first is the number of input frames, the second the first frame.
func fakeHead() *fakeGraph {
	return &fakeGraph{inBytes: bodyWidth * 4, out: func(in []float32) []float32 {
		out := make([]float32, Embedding)
		out[0] = float32(len(in) / bodyWidth)
		out[1] = in[0]
		out[2] = in[len(in)-1]
		return out
	}}
}

// The head gets the whole sequence of body frames of the utterance, not their mean:
// otherwise attentive pooling loses the deviation and people's voiceprints merge.
func TestUtteranceFeedsWholeSequenceToHead(t *testing.T) {
	body, head := fakeBody(), fakeHead()
	e, err := newEngine(testFeatures, body, head)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, 2*16000) // 2 s: 83 fbank frames → 4 body blocks of 20
	for i := range pcm {
		pcm[i] = int16(1000 * math.Sin(float64(i)/7))
	}
	vp, err := e.Utterance(pcm)
	if err != nil {
		t.Fatal(err)
	}
	if body.invokes != 4 || head.invokes != 1 {
		t.Fatalf("body %d, head %d calls", body.invokes, head.invokes)
	}
	if len(head.resizes) != 1 || fmt.Sprint(head.resizes[0]) != "[1 80 128]" {
		t.Fatalf("head resize %v", head.resizes)
	}
	// the first frame comes from the first body block, the last from the fourth
	if head.lastIn[0] != 1 || head.lastIn[len(head.lastIn)-1] != 4 {
		t.Fatalf("frame order: %v … %v", head.lastIn[0], head.lastIn[len(head.lastIn)-1])
	}
	if n := norm(vp); math.Abs(n-1) > 1e-5 {
		t.Fatalf("norm %v", n)
	}
	// An utterance of the same length does not reallocate the head tensors.
	if _, err := e.Utterance(pcm); err != nil {
		t.Fatal(err)
	}
	if len(head.resizes) != 1 {
		t.Fatalf("extra resize: %v", head.resizes)
	}
}

func TestUtteranceTooShort(t *testing.T) {
	e, err := newEngine(testFeatures, fakeBody(), fakeHead())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Utterance(make([]int16, 4000)); !errors.Is(err, ErrTooShort) {
		t.Fatalf("err = %v", err)
	}
}

// The streaming window is 300 whole frames.
func TestPushPCMWindowIsStockShape(t *testing.T) {
	body, head := fakeBody(), fakeHead()
	e, err := newEngine(testFeatures, body, head)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.PushPCM(make([]int16, 8*16000))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 || fmt.Sprint(head.resizes) != "[[1 300 128]]" {
		t.Fatalf("windows %d, resize %v", len(out), head.resizes)
	}
}

// testFeatures are synthetic fbank parameters: 80 bands, like the body input, with a window and
// hop such that 2 s give 83 frames (4 body blocks of 20).
var testFeatures = fbank.Config{SampleRate: 16000, FrameLength: 30 * time.Millisecond,
	FrameShift: 24 * time.Millisecond, NumBins: 80, Preemphasis: 0.95, RemoveDC: true, SnipEdges: true}

func norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}
