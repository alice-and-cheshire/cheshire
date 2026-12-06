package ipc

import (
	"bytes"
	"errors"
	"io"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"google.golang.org/protobuf/proto"
)

// rw is a duplex for frame tests: writes go to one buffer, reads come from another.
type rw struct {
	r io.Reader
	w *bytes.Buffer
}

func (x *rw) Read(p []byte) (int, error)  { return x.r.Read(p) }
func (x *rw) Write(p []byte) (int, error) { return x.w.Write(p) }

// frameOfSize returns an AudioFrame whose body on the wire is exactly n bytes (n ≥ 2).
func frameOfSize(t *testing.T, n int) *stationv1.AudioFrame {
	t.Helper()
	if n == 2 {
		return &stationv1.AudioFrame{StreamId: 1}
	}
	for d := n; d >= 0; d-- {
		m := &stationv1.AudioFrame{Data: bytes.Repeat([]byte{0xA5}, d)}
		if proto.Size(m) == n {
			return m
		}
	}
	t.Fatalf("no AudioFrame of size %d", n)
	return nil
}

func uvarint(v uint64) []byte {
	var b []byte
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// A frame on the wire is a varint length and a body, and reads back as the same message: at the
// varint length boundaries (127/128), the read buffer (64 KB) and the limit.
func TestFrameRoundTripSizes(t *testing.T) {
	for _, n := range []int{2, 127, 128, 64<<10 - 1, 64<<10 + 1, MaxMessage} {
		var wire bytes.Buffer
		w := NewConn(&rw{r: bytes.NewReader(nil), w: &wire})
		m := frameOfSize(t, n)
		if err := w.WriteMessage(m); err != nil {
			t.Fatalf("%d: write: %v", n, err)
		}
		want := append(uvarint(uint64(n)), mustMarshal(t, m)...)
		if !bytes.Equal(wire.Bytes(), want) {
			t.Fatalf("%d: not varint+body on the wire", n)
		}
		r := NewConn(&rw{r: bytes.NewReader(append(wire.Bytes(), wire.Bytes()...)), w: &bytes.Buffer{}})
		for i := range 2 {
			var got stationv1.AudioFrame
			if err := r.ReadMessage(&got); err != nil {
				t.Fatalf("%d/%d: read: %v", n, i, err)
			}
			if !proto.Equal(&got, m) {
				t.Fatalf("%d/%d: message corrupted", n, i)
			}
		}
		var tail stationv1.AudioFrame
		if err := r.ReadMessage(&tail); err != io.EOF {
			t.Fatalf("%d: wanted io.EOF after the last frame, got %v", n, err)
		}
	}
}

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Above the limit is rejected both on write (nothing goes to the stream) and on read.
func TestFrameOverLimit(t *testing.T) {
	var wire bytes.Buffer
	w := NewConn(&rw{r: bytes.NewReader(nil), w: &wire})
	if err := w.WriteMessage(frameOfSize(t, MaxMessage+1)); err == nil {
		t.Fatal("a write above the limit must be rejected")
	}
	if wire.Len() != 0 {
		t.Fatalf("the rejected frame still went to the stream: %d bytes", wire.Len())
	}
	raw := append(uvarint(MaxMessage+1), make([]byte, MaxMessage+1)...)
	r := NewConn(&rw{r: bytes.NewReader(raw), w: &bytes.Buffer{}})
	var m stationv1.AudioFrame
	if err := r.ReadMessage(&m); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("read above the limit: wanted a non-EOF error, got %v", err)
	}
}

// An empty frame (length 0) is an error: neither end sends empty messages, and a zero in the
// header means the stream is out of sync.
func TestFrameEmptyRejected(t *testing.T) {
	r := NewConn(&rw{r: bytes.NewReader([]byte{0}), w: &bytes.Buffer{}})
	var m stationv1.AudioFrame
	if err := r.ReadMessage(&m); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("empty frame: wanted a non-EOF error, got %v", err)
	}
}

// Truncation: before a frame it is a clean io.EOF (normal close); inside the varint or the body it is
// an error, but not io.EOF, or cheshired would take the truncation for a normal close.
func TestFrameTruncated(t *testing.T) {
	body := mustMarshal(t, frameOfSize(t, 300))
	full := append(uvarint(300), body...)
	cases := map[string][]byte{
		"inside varint": full[:1],
		"inside body":   full[:len(full)-1],
		"after header":  full[:2],
	}
	for name, raw := range cases {
		r := NewConn(&rw{r: bytes.NewReader(raw), w: &bytes.Buffer{}})
		var m stationv1.AudioFrame
		err := r.ReadMessage(&m)
		if err == nil || err == io.EOF {
			t.Fatalf("%s: wanted a non-EOF error, got %v", name, err)
		}
	}
	r := NewConn(&rw{r: bytes.NewReader(nil), w: &bytes.Buffer{}})
	var m stationv1.AudioFrame
	if err := r.ReadMessage(&m); err != io.EOF {
		t.Fatalf("empty stream: wanted io.EOF, got %v", err)
	}
}

// Garbage instead of protobuf in the body is an error, not a silent success.
func TestFrameBadBody(t *testing.T) {
	raw := append(uvarint(3), 0xff, 0xff, 0xff)
	r := NewConn(&rw{r: bytes.NewReader(raw), w: &bytes.Buffer{}})
	var m stationv1.AudioFrame
	if err := r.ReadMessage(&m); err == nil {
		t.Fatal("garbage in the body must give an error")
	}
}

// Reading into a reused message replaces its whole content (not a merge) and
// shares no memory with the read buffer: the next frame does not spoil bytes already read.
func TestFrameReuseAndNoAliasing(t *testing.T) {
	a := &stationv1.AudioFrame{StreamId: 7, Seq: 1, Data: []byte{1, 2, 3}}
	b := &stationv1.AudioFrame{Data: []byte{9, 9, 9}}
	var wire bytes.Buffer
	w := NewConn(&rw{r: bytes.NewReader(nil), w: &wire})
	for _, m := range []proto.Message{a, b} {
		if err := w.WriteMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	r := NewConn(&rw{r: bytes.NewReader(wire.Bytes()), w: &bytes.Buffer{}})
	var m stationv1.AudioFrame
	if err := r.ReadMessage(&m); err != nil {
		t.Fatal(err)
	}
	first := m.Data
	if err := r.ReadMessage(&m); err != nil {
		t.Fatal(err)
	}
	if m.StreamId != 0 || m.Seq != 0 {
		t.Fatalf("the second read merged the fields of the first: %v", &m)
	}
	if !bytes.Equal(first, []byte{1, 2, 3}) {
		t.Fatalf("bytes of the first frame spoiled by the second read: %v", first)
	}
}

// How many allocations reading a 2 KB frame costs (a typical Opus/PCM frame in IPC).
func TestFrameReadAllocs(t *testing.T) {
	m := frameOfSize(t, 2048)
	var wire bytes.Buffer
	w := NewConn(&rw{r: bytes.NewReader(nil), w: &wire})
	if err := w.WriteMessage(m); err != nil {
		t.Fatal(err)
	}
	frame := wire.Bytes()
	src := &loopReader{b: frame}
	r := NewConn(&rw{r: src, w: &bytes.Buffer{}})
	var got stationv1.AudioFrame
	allocs := testing.AllocsPerRun(200, func() {
		if err := r.ReadMessage(&got); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("ReadMessage 2 KB: %.1f allocs", allocs)
	if allocs > maxReadAllocs {
		t.Fatalf("ReadMessage 2 KB: %.1f allocations, wanted at most %d", allocs, maxReadAllocs)
	}
}

// loopReader repeats one frame forever.
type loopReader struct {
	b   []byte
	off int
}

func (l *loopReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		c := copy(p[n:], l.b[l.off:])
		n += c
		l.off = (l.off + c) % len(l.b)
	}
	return n, nil
}

// maxReadAllocs is the allocation ceiling of ReadMessage per 2 KB frame: only the copy of the
// bytes field (the body is parsed from the bufio.Reader buffer; before protodelim it was 2).
const maxReadAllocs = 1

// Writing a frame into a reused buffer: no allocations after the first frame
// (before protodelim there was one per proto.Marshal).
func TestFrameWriteAllocs(t *testing.T) {
	m := frameOfSize(t, 2048)
	w := NewConn(struct {
		io.Reader
		io.Writer
	}{bytes.NewReader(nil), io.Discard})
	if err := w.WriteMessage(m); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(200, func() {
		if err := w.WriteMessage(m); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("WriteMessage 2 KB: %.1f allocations, wanted 0", allocs)
	}
}
