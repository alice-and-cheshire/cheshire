package hub

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/people"
)

// memState — in-memory backends: this is how the hub sees the store.
type memState struct {
	mu     sync.Mutex
	voices map[string]people.VoiceProfile
	memory map[string]people.MemoryRecord
	owners map[string]map[string]people.ScheduleOwner
}

func newMemState() *memState {
	return &memState{voices: map[string]people.VoiceProfile{}, memory: map[string]people.MemoryRecord{}}
}

func (m *memState) LoadVoices() ([]people.VoiceProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []people.VoiceProfile
	for _, p := range m.voices {
		out = append(out, p)
	}
	return out, nil
}
func (m *memState) SaveVoice(p people.VoiceProfile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.voices[p.ID] = p
	return nil
}
func (m *memState) DeleteVoice(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.voices, id)
	return nil
}
func (m *memState) LoadMemory() (map[string]people.MemoryRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]people.MemoryRecord{}
	for k, v := range m.memory {
		out[k] = v
	}
	return out, nil
}
func (m *memState) SaveFacts(p string, rec people.MemoryRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.memory[p] = rec
	return nil
}
func (m *memState) SaveLastSeen(p string, rec people.MemoryRecord) error { return m.SaveFacts(p, rec) }
func (m *memState) DeleteMemory(p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.memory, p)
	return nil
}
func (m *memState) LoadOwners() (map[string]map[string]people.ScheduleOwner, error) {
	return m.owners, nil
}
func (m *memState) SaveOwners(all map[string]map[string]people.ScheduleOwner) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.owners = map[string]map[string]people.ScheduleOwner{}
	for d, mm := range all {
		m.owners[d] = map[string]people.ScheduleOwner{}
		for k, v := range mm {
			m.owners[d][k] = v
		}
	}
	return nil
}

// A hub with a store writes people, memory and labels into it, not into CHESHIRE_VOICE_DIR, and
// after a restart reads them from there; a person without a voice is visible but recognises nobody.
func TestHubUsesStateBackends(t *testing.T) {
	ms := newMemState()
	ms.voices["p0"] = people.VoiceProfile{ID: "p0", Name: "Без голоса", CreatedAt: time.Now()}
	dir := t.TempDir()
	cfg := Config{VoiceDir: dir}
	deps := Deps{Stations: testRegistry(t), People: people.Backends{Voices: ms, Memory: ms, Owners: ms}}
	h := newTestHubWith(discardLog(), cfg, deps)
	p, err := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn.voices.people.Memory.Add(p.ID, "любит джаз"); err != nil {
		t.Fatal(err)
	}
	h.turn.voices.people.Owners.Set(testDevice, "t1", people.ScheduleOwner{Person: p.ID, Kind: "timer", SetAt: time.Now()})
	if _, ok := ms.voices[p.ID]; !ok || len(ms.memory[p.ID].Facts) != 1 || ms.owners[testDevice]["t1"].Person != p.ID {
		t.Fatalf("not in the store: %+v %+v %+v", ms.voices, ms.memory, ms.owners)
	}
	if got := len(h.turn.voices.people.Voices.List()); got != 2 {
		t.Fatalf("%d profiles", got)
	}
	if m, ok := h.turn.voices.people.Voices.Match(print32(0, 1, 0.1), "", 0.5, 0); !ok || m.ID != p.ID {
		t.Fatalf("recognition: %+v", m)
	}
	// «Без голоса» records a voice: the same person is filled in.
	if q, err := h.turn.voices.people.Voices.Add("без голоса", "", [][]float32{print32(5, 6, 0.1)}); err != nil || q.ID != "p0" || q.Samples != 1 {
		t.Fatal(q, err)
	}

	h2 := newTestHubWith(discardLog(), cfg, deps)
	if f := h2.turn.voices.people.Memory.Facts(p.ID); len(f) != 1 || f[0].Text != "любит джаз" {
		t.Fatalf("memory after a restart: %+v", f)
	}
	if _, err := h2.turn.voices.forgetPerson(context.Background(), p.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ms.voices[p.ID]; ok || len(ms.memory[p.ID].Facts) != 0 || len(ms.owners[testDevice]) != 0 {
		t.Fatalf("forget: %+v %+v %+v", ms.voices, ms.memory, ms.owners)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files in CHESHIRE_VOICE_DIR with a store: %v", entries)
	}
}
