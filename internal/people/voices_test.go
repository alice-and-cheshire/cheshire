package people

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestVoiceStore(t *testing.T) {
	dir := t.TempDir()
	s := newVoiceStore(dir, discardLog())
	glasha, err := s.Add("Глаша", "", [][]float32{print32(0, 1, 0.1), print32(0, 2, 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("Федя", "", [][]float32{print32(5, 6, 0.1)}); err != nil {
		t.Fatal(err)
	}
	if again, err := s.Add("глаша", "", [][]float32{print32(0, 3, 0.1)}); err != nil || again.ID != glasha.ID || again.Samples != 3 {
		t.Fatalf("adding to the same name: %+v %v", again, err)
	}
	reloaded := newVoiceStore(dir, discardLog())
	if got := reloaded.List(); len(got) != 2 || got[0].Name != "Глаша" || got[0].Samples != 3 {
		t.Fatalf("after restart: %+v", got)
	}
	m, ok := reloaded.Match(print32(0, 4, 0.15), "", 0.6, 0.05)
	if !ok || !m.Known || m.Name != "Глаша" {
		t.Fatalf("recognition: %+v", m)
	}
	if m, _ := reloaded.Match(print32(10, 11, 0.1), "", 0.6, 0.05); m.Known {
		t.Fatalf("a stranger recognised: %+v", m)
	}
	// Margin: two equally similar profiles mean nobody is recognised.
	if m, _ := reloaded.Match(print32(0, 5, 0.5), "", 0.3, 0.2); m.Known {
		t.Fatalf("recognised without a margin: %+v", m)
	}
	if _, err := reloaded.Remove(glasha.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, glasha.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("profile file left behind: %v", err)
	}
	// No fingerprint in the list: the UI sees only the name and the number of utterances.
	data, _ := os.ReadDir(dir)
	if len(data) != 1 {
		t.Fatalf("%d files", len(data))
	}
}

func TestDecodeVoiceprint(t *testing.T) {
	v := print32(1, 2, 0.3)
	got := DecodeVoiceprint(encodePrint(v))
	if len(got) != 32 || got[1] != v[1] {
		t.Fatalf("fingerprint: %v", got)
	}
	for _, bad := range [][]byte{nil, {1, 2, 3}, make([]byte, 4*8), encodePrint([]float32{float32(math.NaN())})} {
		if DecodeVoiceprint(bad) != nil {
			t.Fatalf("garbage parsed: %v", bad)
		}
	}
}

// Profile edits are not lost and do not resurrect a deleted one: setChild next to remove and rewrite.
func TestVoiceStoreConcurrentEdits(t *testing.T) {
	for range 50 {
		dir := t.TempDir()
		s := newVoiceStore(dir, discardLog())
		p, _ := s.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = s.SetChild(p.ID, true) }()
		go func() { defer wg.Done(); _, _ = s.Remove(p.ID) }()
		wg.Wait()
		if _, ok := s.Get(p.ID); ok {
			t.Fatal("a deleted profile came back into memory")
		}
		if _, err := os.Stat(filepath.Join(dir, p.ID+".json")); !os.IsNotExist(err) {
			t.Fatalf("file of a deleted profile: %v", err)
		}

		q, _ := s.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = s.SetChild(q.ID, true) }()
		go func() { defer wg.Done(); _, _ = s.Rewrite("Федя", "", [][]float32{print32(5, 7, 0.1)}) }()
		wg.Wait()
		if got, _ := s.Get(q.ID); !got.Child || got.Samples != 1 {
			t.Fatalf("an edit was lost: %+v", got)
		}
	}
}

// A profile of another fingerprint version neither recognises nor averages: «запомни мой голос» overwrites it.
func TestVoiceModelVersion(t *testing.T) {
	s := newVoiceStore(t.TempDir(), discardLog())
	old, _ := s.Add("Глаша", "", [][]float32{print32(0, 1, 0.1), print32(0, 2, 0.1), print32(0, 3, 0.1)})
	if m, _ := s.Match(print32(0, 1, 0.1), "ecapa-tdnn-seq-1", 0.6, 0.05); m.Known {
		t.Fatalf("an old profile recognised a new fingerprint: %+v", m)
	}
	p, err := s.Add("глаша", "ecapa-tdnn-seq-1", [][]float32{print32(10, 11, 0.1)})
	if err != nil || p.ID != old.ID || p.Samples != 1 || p.Model != "ecapa-tdnn-seq-1" {
		t.Fatalf("adding a different version: %+v %v", p, err)
	}
	if m, _ := s.Match(print32(10, 12, 0.1), "ecapa-tdnn-seq-1", 0.6, 0.05); !m.Known || m.ID != old.ID {
		t.Fatalf("the new one is not recognised: %+v", m)
	}
	if m, _ := s.Match(print32(10, 12, 0.1), "", 0.6, 0.05); m.Known {
		t.Fatalf("old firmware recognised by a new profile: %+v", m)
	}
}

// «Перезапиши мой голос»: the fingerprint is replaced, the id (and with it memory and the flag) stays.
func TestVoiceRewrite(t *testing.T) {
	s := newVoiceStore(t.TempDir(), discardLog())
	old, _ := s.Add("Глаша", "", [][]float32{print32(0, 1, 0.1), print32(0, 2, 0.1)})
	if _, err := s.SetChild(old.ID, true); err != nil {
		t.Fatal(err)
	}
	again, err := s.Rewrite("глаша", "", [][]float32{print32(10, 11, 0.1)})
	if err != nil || again.ID != old.ID || again.Samples != 1 || !again.Child {
		t.Fatalf("rewrite: %+v %v", again, err)
	}
	if m, _ := s.Match(print32(10, 12, 0.1), "", 0.6, 0.05); !m.Known || m.ID != old.ID {
		t.Fatalf("the new voice is not recognised: %+v", m)
	}
	if m, _ := s.Match(print32(0, 1, 0.1), "", 0.6, 0.05); m.Known {
		t.Fatalf("the old fingerprint is still recognised: %+v", m)
	}
}
