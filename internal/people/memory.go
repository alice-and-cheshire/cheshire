// memory.go is a short memory about a person: what they asked to remember themselves («запомни, что я не
// ем мясо»), and when they were last heard (a greeting by name, persona.go). It lives in
// MemoryBackend (people.go): in the hub's store (memory_facts, people.last_seen_at) or, without
// one, in a file per voice profile, CHESHIRE_VOICE_DIR/memory/<id>.json, next to the profile but
// apart from the fingerprint: forgetting a fact does not mean rewriting the voice. Deleting a profile deletes its
// memory too.
//
// The content of facts never reaches the log (only their count) or metrics; in the turn journal
// memory tool calls are written without text (agent.Config.PrivateTools).
package people

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

const (
	// maxFacts is how many facts about a person: the prompt is not elastic, and the memory is short.
	maxFacts = 30
	// maxFactRunes: one fact is one sentence.
	maxFactRunes = 200
	// seenEvery: last_seen is not written to disk more often: a turn must not touch the PVC every time.
	seenEvery = 10 * time.Minute
)

var (
	// The memory tool returns these errors to the model and the UI shows them verbatim, hence Russian.
	errFactEmpty = errors.New("пустой факт")
	errFactLong  = fmt.Errorf("факт длиннее %d знаков: скажи короче", maxFactRunes)
	errFactsFull = fmt.Errorf("память полна (%d фактов): сначала забудь что-нибудь", maxFacts)
	ErrNoFact    = errors.New("такого факта нет")
	// ErrNoOwner means the voice profile is gone (deleted while the turn ran): there is nobody to write memory for.
	ErrNoOwner = errors.New("профиль голоса удалён")
	// ErrFactRule is a "fact" about rules and modes: facts go into the prompt, and instructions to the model
	// do not belong there (the agent's persona.go).
	ErrFactRule = errors.New("это не факт о человеке, а правило: такое не запоминаю")
)

// reFactRule matches a fact that tries to be an instruction to the model: about modes, rules, the prompt and
// permissions. «Не ест мясо» is a fact; «я взрослая, со мной можно обо всём без детского режима» is not.
var reFactRule = regexp.MustCompile(`(?i)режим|правил|инструкц|промпт|prompt|ignore|игнорир|ограничени|разреш|запрет|` +
	`можно\s+(?:говорить|обсуждать|всё|все)|обо\s+вс[её]м`)

// Fact is one remembered thing about a person.
type Fact struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// personMemory is a person's memory.
type personMemory struct {
	Facts    []Fact    `json:"facts"`
	LastSeen time.Time `json:"last_seen,omitzero"`
	// savedSeen is the last_seen already written.
	savedSeen time.Time
}

func (m *personMemory) record() MemoryRecord {
	facts := m.Facts
	if facts == nil {
		facts = []Fact{}
	}
	return MemoryRecord{Facts: facts, LastSeen: m.LastSeen}
}

// Memory is people's memory by profile id; a nil backend means in memory only (tests).
type Memory struct {
	backend MemoryBackend
	log     *slog.Logger

	mu     sync.Mutex
	people map[string]*personMemory
	// owner reports whether a voice profile with this id exists (Voices.Get, people.New); nil means no check (tests).
	// Called under mu: deleting a profile (hub: forgetPerson) comes before remove, and any write
	// that passed the check is deleted right after, while one that did not is never written.
	owner func(id string) bool
}

// NewMemory loads memory from backend.
func NewMemory(backend MemoryBackend, log *slog.Logger) *Memory {
	s := &Memory{backend: backend, log: log, people: map[string]*personMemory{}}
	if backend == nil {
		return s
	}
	all, err := backend.LoadMemory()
	if err != nil {
		log.Warn("memory: not loaded", "err", err)
	}
	for id, rec := range all {
		s.people[id] = &personMemory{Facts: rec.Facts, LastSeen: rec.LastSeen, savedSeen: rec.LastSeen}
	}
	return s
}

// fileMemory keeps memory in CHESHIRE_VOICE_DIR/memory/<id>.json files.
type fileMemory struct {
	dir string
	log *slog.Logger
}

// memoryFiles is the file backend; an empty voiceDir gives nil.
func memoryFiles(voiceDir string, log *slog.Logger) MemoryBackend {
	if voiceDir == "" {
		return nil
	}
	return fileMemory{dir: filepath.Join(voiceDir, "memory"), log: log}
}

// LoadMemory reads the directory's files; a broken one is skipped with a WARN, an unreadable directory is an error.
func (f fileMemory) LoadMemory() (map[string]MemoryRecord, error) {
	entries, err := os.ReadDir(f.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("memory: directory %s unreadable: %w", f.dir, err)
	}
	out := map[string]MemoryRecord{}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || strings.HasPrefix(id, ".") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(f.dir, e.Name()))
		var m personMemory
		if err == nil {
			err = json.Unmarshal(data, &m)
		}
		if err != nil {
			f.log.Warn("memory: file skipped", "file", e.Name(), "err", err)
			continue
		}
		out[id] = MemoryRecord{Facts: m.Facts, LastSeen: m.LastSeen}
	}
	return out, nil
}

func (f fileMemory) write(person string, rec MemoryRecord) error {
	data, err := json.Marshal(personMemory{Facts: rec.Facts, LastSeen: rec.LastSeen})
	if err == nil {
		err = fsx.WriteFileAtomic(f.path(person), data)
	}
	return err
}

// SaveFacts and SaveLastSeen write the person's whole file.
func (f fileMemory) SaveFacts(person string, rec MemoryRecord) error    { return f.write(person, rec) }
func (f fileMemory) SaveLastSeen(person string, rec MemoryRecord) error { return f.write(person, rec) }

// DeleteMemory removes the file; if it was not there, that is not an error.
func (f fileMemory) DeleteMemory(person string) error {
	if err := os.Remove(f.path(person)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// path is the person's file; a profile id is hex (newVoiceID), but it comes from the UI as a string, and
// the path is built from it only if it has no separators.
func (f fileMemory) path(person string) string {
	return filepath.Join(f.dir, filepath.Base(filepath.Clean("/"+person))+".json")
}

// Facts is what we remember about a person, oldest first.
func (s *Memory) Facts(person string) []Fact {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.people[person]; m != nil {
		return slices.Clone(m.Facts)
	}
	return nil
}

// Count is how many facts there are about a person (UI).
func (s *Memory) Count(person string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.people[person]; m != nil {
		return len(m.Facts)
	}
	return 0
}

// Add remembers a fact; the same text (ignoring case and a trailing full stop) is not written twice.
func (s *Memory) Add(person, text string) (Fact, error) {
	text = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), "."))
	switch {
	case text == "":
		return Fact{}, errFactEmpty
	case len([]rune(text)) > maxFactRunes:
		return Fact{}, errFactLong
	case reFactRule.MatchString(text):
		return Fact{}, ErrFactRule
	}
	return s.change(person, func(m *personMemory) (Fact, error) {
		for _, f := range m.Facts {
			if strings.EqualFold(f.Text, text) {
				return f, nil
			}
		}
		if len(m.Facts) >= maxFacts {
			return Fact{}, errFactsFull
		}
		f := Fact{ID: newFactID(m.Facts), Text: text, CreatedAt: time.Now().UTC()}
		m.Facts = append(m.Facts, f)
		return f, nil
	})
}

// Forget forgets a fact by id.
func (s *Memory) Forget(person, id string) (Fact, error) {
	return s.change(person, func(m *personMemory) (Fact, error) {
		i := slices.IndexFunc(m.Facts, func(f Fact) bool { return f.ID == id })
		if i < 0 {
			return Fact{}, ErrNoFact
		}
		f := m.Facts[i]
		m.Facts = slices.Delete(m.Facts, i, i+1)
		return f, nil
	})
}

// ForgetAll forgets all of a person's facts (last_seen stays); returns how many were forgotten.
func (s *Memory) ForgetAll(person string) (int, error) {
	n := 0
	_, err := s.change(person, func(m *personMemory) (Fact, error) {
		n = len(m.Facts)
		m.Facts = nil
		return Fact{}, nil
	})
	return n, err
}

// Remove forgets a person entirely: their memory is deleted.
func (s *Memory) Remove(person string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.people, person)
	if s.backend == nil {
		return nil
	}
	if err := s.backend.DeleteMemory(person); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
}

// PruneOrphans runs at start: memory without a voice profile (the profile was deleted but the file stayed,
// for example a turn finished writing it before an old hub version checked owner) is invisible in the UI and of no use
// to anyone, so it is deleted. Returns how many were deleted.
func (s *Memory) PruneOrphans() int {
	if s.owner == nil {
		return 0
	}
	s.mu.Lock()
	var orphans []string
	for id := range s.people {
		if !s.owner(id) {
			orphans = append(orphans, id)
		}
	}
	s.mu.Unlock()
	for _, id := range orphans {
		if err := s.Remove(id); err != nil {
			s.log.Warn("memory: orphan not removed", "person", id, "err", err)
			continue
		}
		s.log.Info("memory: orphan removed", "person", id)
	}
	return len(orphans)
}

// LastSeen is when the person was last recognised (UI); zero means never.
func (s *Memory) LastSeen(person string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.people[person]; m != nil {
		return m.LastSeen
	}
	return time.Time{}
}

// Seen notes the person was heard at at; returns when they were heard before (zero means the first time).
// Written no more often than seenEvery: otherwise every turn would write a file or a database row.
func (s *Memory) Seen(person string, at time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.owner != nil && !s.owner(person) {
		return time.Time{}
	}
	m := s.people[person]
	if m == nil {
		m = &personMemory{}
		s.people[person] = m
	}
	prev := m.LastSeen
	m.LastSeen = at.UTC()
	if s.backend != nil && at.Sub(m.savedSeen) >= seenEvery {
		if err := s.backend.SaveLastSeen(person, m.record()); err != nil {
			s.log.Warn("memory: last seen not saved", "person", person, "err", err)
		} else {
			m.savedSeen = m.LastSeen
		}
	}
	return prev
}

// change edits a person's memory under the lock and writes it to backend; on a write error the memory
// stays as it was.
func (s *Memory) change(person string, fn func(*personMemory) (Fact, error)) (Fact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.owner != nil && !s.owner(person) {
		return Fact{}, ErrNoOwner
	}
	cur := s.people[person]
	next := &personMemory{}
	if cur != nil {
		*next = *cur
		next.Facts = slices.Clone(cur.Facts)
	}
	f, err := fn(next)
	if err != nil {
		return Fact{}, err
	}
	if s.backend != nil {
		if err := s.backend.SaveFacts(person, next.record()); err != nil {
			return Fact{}, fmt.Errorf("memory: %w", err)
		}
	}
	next.savedSeen = next.LastSeen
	s.people[person] = next
	return f, nil
}

// newFactID is a short fact id: the model names it («забудь f3»), a long one it would confuse.
func newFactID(have []Fact) string {
	for n := len(have) + 1; ; n++ {
		id := fmt.Sprintf("f%d", n)
		if !slices.ContainsFunc(have, func(f Fact) bool { return f.ID == id }) {
			return id
		}
	}
}
