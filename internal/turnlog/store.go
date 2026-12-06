package turnlog

import (
	"context"
	"sync"
)

// Store is where the UI reads turns from.
type Store interface {
	// List returns turns newest first.
	List(ctx context.Context, q Query) ([]Turn, error)
	// Get returns a turn by id; nil, nil when there is none.
	Get(ctx context.Context, id string) (*Turn, error)
	// Name is database | memory (the store field in UI responses).
	Name() string
}

// Recorder is the storage the hub writes finished turns to (the turns table of its database).
// Repeating the same id changes nothing: false, nil.
type Recorder interface {
	Put(ctx context.Context, t Turn) (bool, error)
}

const (
	// MemoryTurns is how many turns the ring keeps.
	MemoryTurns = 200
	// MemoryAudio is how many of the latest turns keep their microphone recording (~50 KB each).
	MemoryAudio = 50
)

// Memory is a ring of the latest turns with their recordings in the hub's memory.
type Memory struct {
	mu    sync.Mutex
	turns []Turn            // oldest first
	audio map[string][]byte // id → ogg, only the latest MemoryAudio
	order []string          // ids of turns with a recording, oldest first
}

// NewMemory returns an empty ring.
func NewMemory() *Memory { return &Memory{audio: map[string][]byte{}} }

// Name — memory.
func (m *Memory) Name() string { return "memory" }

// Add stores a finished turn and its recording (empty ogg means no recording).
func (m *Memory) Add(t Turn, ogg []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(ogg) > 0 {
		m.audio[t.ID] = ogg
		m.order = append(m.order, t.ID)
		for len(m.order) > MemoryAudio {
			delete(m.audio, m.order[0])
			m.order = m.order[1:]
		}
	}
	m.turns = append(m.turns, t)
	if len(m.turns) > MemoryTurns {
		m.turns = append([]Turn(nil), m.turns[len(m.turns)-MemoryTurns:]...)
	}
}

// Audio returns the turn's recording while it is in memory.
func (m *Memory) Audio(id string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ogg, ok := m.audio[id]
	return ogg, ok
}

// HasAudio reports whether the turn's recording is still in memory.
func (m *Memory) HasAudio(id string) bool {
	_, ok := m.Audio(id)
	return ok
}

// List returns turns newest first.
func (m *Memory) List(_ context.Context, q Query) ([]Turn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := q.Limit
	if limit <= 0 || limit > MemoryTurns {
		limit = MemoryTurns
	}
	var out []Turn
	for i := len(m.turns) - 1; i >= 0 && len(out) < limit; i-- {
		t := m.turns[i]
		if q.match(&t) {
			_, t.HasAudio = m.audio[t.ID]
			out = append(out, t)
		}
	}
	return out, nil
}

// Get returns a turn by id.
func (m *Memory) Get(_ context.Context, id string) (*Turn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.turns) - 1; i >= 0; i-- {
		if m.turns[i].ID == id {
			t := m.turns[i]
			_, t.HasAudio = m.audio[t.ID]
			return &t, nil
		}
	}
	return nil, nil
}
