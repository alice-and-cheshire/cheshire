package people

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// New: memory only for live profiles; memory without a profile from the previous run is deleted.
func TestNewLivingProfilesOnly(t *testing.T) {
	dir := t.TempDir()
	p := New(Files(dir, discardLog()), discardLog())
	g, err := p.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Memory.Add(g.ID, "любит джаз"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Memory.Add("nobody", "не ест мясо"); !errors.Is(err, ErrNoOwner) {
		t.Fatalf("memory without a profile: %v", err)
	}
	if prev := p.Memory.Seen("nobody", time.Now()); !prev.IsZero() || !p.Memory.LastSeen("nobody").IsZero() {
		t.Fatal("\"heard\" without a profile")
	}
	orphan := filepath.Join(dir, "memory", "orphan.json")
	if err := os.WriteFile(orphan, []byte(`{"facts":[{"id":"f1","text":"секрет"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	again := New(Files(dir, discardLog()), discardLog())
	if _, err := os.Stat(orphan); !os.IsNotExist(err) || again.Memory.Count("orphan") != 0 {
		t.Fatalf("orphan left behind: %v", err)
	}
	if again.Memory.Count(g.ID) != 1 || again.Voices.Count() != 1 {
		t.Fatal("a live profile lost its memory")
	}
	if New(Files("", discardLog()), discardLog()).Voices.Count() != 0 {
		t.Fatal("without a directory, memory only")
	}
}

func TestVoicesByNameAndChild(t *testing.T) {
	s := NewVoices(nil, discardLog())
	if s.HasChild() {
		t.Fatal("there are no children")
	}
	p, _ := s.Add("Федя", "", [][]float32{print32(5, 6, 0.1)})
	if got, ok := s.ByName(" федя "); !ok || got.ID != p.ID {
		t.Fatalf("by name: %+v %v", got, ok)
	}
	if _, ok := s.ByName("Глаша"); ok {
		t.Fatal("wrong name")
	}
	if _, err := s.SetChild(p.ID, true); err != nil || !s.HasChild() || s.Count() != 1 {
		t.Fatal("child flag", err)
	}
	if _, err := s.SetChild("nope", true); !errors.Is(err, ErrNoProfile) {
		t.Fatal(err)
	}
}

func TestOwnersGetDrop(t *testing.T) {
	o := NewOwners(nil, discardLog())
	o.Set("D", "t1", ScheduleOwner{Person: "p1", Kind: "timer", SetAt: time.Now()})
	if ow, ok := o.Get("D", "t1"); !ok || ow.Person != "p1" {
		t.Fatalf("label: %+v %v", ow, ok)
	}
	o.Drop("D", "t1")
	o.Drop("D", "t1")
	if _, ok := o.Get("D", "t1"); ok {
		t.Fatal("label not removed")
	}
}

// OrFiles: the given backends stay, the missing ones become files in the directory.
func TestOrFiles(t *testing.T) {
	dir := t.TempDir()
	own := Files(t.TempDir(), discardLog())
	b := Backends{Voices: own.Voices}.OrFiles(dir, discardLog())
	if b.Voices != own.Voices || b.Memory == nil || b.Owners == nil {
		t.Fatalf("backends: %+v", b)
	}
	if _, err := New(b, discardLog()).Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the voice went to the wrong backend: %v", entries)
	}
	if !b.HasVoices() || Files(t.TempDir(), discardLog()).HasVoices() || (Backends{}).HasVoices() {
		t.Fatal("HasVoices: one profile, an empty directory, no backend")
	}
	notDir := filepath.Join(dir, "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !Files(notDir, discardLog()).HasVoices() {
		t.Fatal("an unreadable store counts as having voices")
	}
}
