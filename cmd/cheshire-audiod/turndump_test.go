package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The preroll ring returns the last samples in order, the turn buffer does not grow past its capacity.
func TestDumpTrack(t *testing.T) {
	tr := &dumpTrack{ring: make([]float32, 4), cur: make([]float32, 0, 6)}
	tr.push([]float32{1, 2, 3}, false)
	tr.push([]float32{4, 5, 6}, false)
	tr.open()
	if got := tr.cur; len(got) != 4 || got[0] != 3 || got[3] != 6 {
		t.Fatalf("preroll %v, want [3 4 5 6]", got)
	}
	tr.push([]float32{7, 8, 9}, true)
	if len(tr.cur) != 6 || tr.cur[5] != 8 {
		t.Fatalf("turn %v", tr.cur)
	}
}

// A turn is written as a float WAV, the turn limit is respected.
func TestTurnDumpFlush(t *testing.T) {
	dir := t.TempDir()
	d := newTurnDump(dir, 1)
	d.tracks = []*dumpTrack{{name: "aec", rate: 16000, cur: []float32{0.1, 0.2, 0.3}}}
	d.turnID, d.started = 7, time.Unix(100, 0)
	d.flush()
	select {
	case <-d.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the write did not finish")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "turn-*", "*"))
	if len(files) != 2 {
		t.Fatalf("turn files: %v", files)
	}
	if st, _ := os.Stat(filepath.Join(filepath.Dir(files[0]), "aec.wav")); st.Size() != 44+3*4 {
		t.Fatalf("WAV size %d", st.Size())
	}
	if d.left != 0 {
		t.Fatalf("limit: %d left", d.left)
	}
	// interleaved microphones are split into channels
	d2 := newTurnDump(t.TempDir(), 1)
	d2.tracks = []*dumpTrack{{name: "raw", rate: 2, chans: 2, cur: []float32{1, 10, 2, 20, 3, 30}}}
	d2.turnID = 1
	d2.flush()
	<-d2.done
	raw1, _ := filepath.Glob(filepath.Join(d2.dir, "turn-*", "raw1.wav"))
	if b, err := os.ReadFile(raw1[0]); err != nil || len(b) != 44+3*4 || b[44+3] != 0x41 { // 10.0 = 0x41200000
		t.Fatalf("raw1.wav: %v %x", err, b)
	}
	if newTurnDump("", 5) != nil || newTurnDump(dir, 0) != nil {
		t.Fatal("without a directory or a limit recording is off")
	}
}

// A recording tick allocates no memory and does not copy the preroll (the live case: a 35 ms Midi tick).
func BenchmarkDumpTrackPush(b *testing.B) {
	tr := newDumpTrack("mic0", 96000)
	v := make([]float32, 3072)
	b.ReportAllocs()
	for b.Loop() {
		tr.push(v, false)
	}
}
