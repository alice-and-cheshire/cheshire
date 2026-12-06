// voices.go holds people's voices (the owner allowed storing fingerprints in the cluster): a profile is a name,
// the average ECAPA fingerprint and how many utterances went into it. VoiceBackend (people.go) decides where
// profiles live: in the hub's store (people + voiceprints) or, without one, a JSON file per profile
// in CHESHIRE_VOICE_DIR; deleting a profile deletes its record. Fingerprints never reach the log,
// the turn journal or the UI: only the name and the similarity go out.
package people

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

// Default recognition thresholds: cosine with the best profile and the margin over the second. Below them
// it is "not recognised": a wrong name is worse than none. The threshold is above 0.75, the cosine that
// different VoxForge men reach on whole-utterance ECAPA fingerprints (docs/alice-models.md): the turn's
// name drives the person's memory, «забудь мой голос» and child mode. 0.6 was tuned
// for the old fingerprints.
const (
	DefaultThreshold = 0.8
	DefaultMargin    = 0.05
)

// minVoiceprintDim: anything shorter is not a fingerprint but garbage in the field.
const minVoiceprintDim = 16

// ErrNoProfile is an id that does not exist (deleted or never was). The UI shows its text verbatim, hence Russian.
var ErrNoProfile = errors.New("voices: нет такого профиля")

// VoiceProfile is a voice profile: as it lies in the file and as the store returns it. A person without
// a voice (created in the store before recording a voice) is a profile with an empty Embedding: it
// recognises nobody, and recording a voice under their name fills it in.
type VoiceProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Count     int       `json:"count"`     // how many utterances are averaged
	Embedding []float32 `json:"embedding"` // the fingerprints' mean (not normalised)
	// Model is the fingerprint version (SpeechEnded.voiceprint_model); "" means firmware before 2026-11-29.
	// Fingerprints of different versions have the same length but are not comparable: a profile recognises only its own version.
	Model string `json:"model,omitempty"`
	// Child marks a child's profile (a flag on the «Люди» page): its turns go in child mode
	// (childmode.go), whatever the age classifier says.
	Child     bool      `json:"child,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// VoiceSummary is a profile for the UI: without the fingerprint.
type VoiceSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Samples int    `json:"samples"`
	Child   bool   `json:"child"`
	// Model is the profile's fingerprint version; a profile of another version than the stations send
	// recognises nobody until the voice is recorded again.
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *VoiceProfile) summary() VoiceSummary {
	return VoiceSummary{ID: p.ID, Name: p.Name, Samples: p.Count, Child: p.Child, Model: p.Model,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

// Voices holds the profiles in memory and in backend; a nil backend means memory only (tests).
type Voices struct {
	backend VoiceBackend
	log     *slog.Logger

	// writeMu allows one profile edit at a time: read, write and publish into the map. Without it
	// setChild next to remove brought back a deleted profile (file and fingerprint), and two edits
	// of one profile lost one of them. mu under it is held only for reading and publishing:
	// a turn's match does not wait for the disk or the database.
	writeMu sync.Mutex

	mu       sync.Mutex
	profiles map[string]*VoiceProfile
}

// NewVoices loads the profiles from backend.
func NewVoices(backend VoiceBackend, log *slog.Logger) *Voices {
	s := &Voices{backend: backend, log: log, profiles: map[string]*VoiceProfile{}}
	if backend == nil {
		return s
	}
	list, err := backend.LoadVoices()
	if err != nil {
		log.Warn("voices: profiles not loaded", "err", err)
	}
	for _, p := range list {
		s.profiles[p.ID] = &p
	}
	return s
}

// fileVoices keeps profiles as JSON files in a directory (CHESHIRE_VOICE_DIR): that is how the hub lived before
// the store, and how the one-time import reads them.
type fileVoices struct {
	dir string
	log *slog.Logger
}

// voiceFiles is the file backend; an empty dir gives nil (memory only).
func voiceFiles(dir string, log *slog.Logger) VoiceBackend {
	if dir == "" {
		return nil
	}
	return fileVoices{dir: dir, log: log}
}

// LoadVoices reads the directory's files; a broken file or a profile without a name and fingerprint is skipped with
// a WARN (as always), an unreadable directory is an error.
func (f fileVoices) LoadVoices() ([]VoiceProfile, error) {
	entries, err := os.ReadDir(f.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("voices: directory %s unreadable: %w", f.dir, err)
	}
	var out []VoiceProfile
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(f.dir, e.Name()))
		var p VoiceProfile
		if err == nil {
			err = json.Unmarshal(data, &p)
		}
		if err != nil || p.ID == "" || p.Name == "" || len(p.Embedding) < minVoiceprintDim {
			f.log.Warn("voices: profile skipped", "file", e.Name(), "err", err)
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// SaveVoice writes a profile to its file (atomically).
func (f fileVoices) SaveVoice(p VoiceProfile) error {
	data, err := json.Marshal(p)
	if err == nil {
		err = fsx.WriteFileAtomic(filepath.Join(f.dir, p.ID+".json"), data)
	}
	return err
}

// DeleteVoice removes the profile's file; if it was not there, that is not an error.
func (f fileVoices) DeleteVoice(id string) error {
	if err := os.Remove(filepath.Join(f.dir, filepath.Base(filepath.Clean("/"+id))+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns the profiles by name.
func (s *Voices) List() []VoiceSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]VoiceSummary, 0, len(s.profiles))
	for _, p := range s.profiles {
		out = append(out, p.summary())
	}
	slices.SortFunc(out, func(a, b VoiceSummary) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

func (s *Voices) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.profiles)
}

// Add puts person name's utterances (fingerprints of version model) into their profile: a new one, or one with the same
// name (case-insensitive), in which case the fingerprints are added to the mean. A profile of another version
// is overwritten, not averaged: a mean of old and new recognises nobody.
func (s *Voices) Add(name, model string, samples [][]float32) (VoiceSummary, error) {
	return s.Enroll(name, model, samples, false, false)
}

// Rewrite records the voice of the same name anew: the profile's fingerprint is replaced with these utterances, while the id,
// the "child" flag, memory and schedule labels stay. Needed when the station started computing
// fingerprints differently (ECAPA over the whole utterance, 2026-11-29). By voice only for whoever was recognised
// as this profile (speaker.go): otherwise a stranger's voice would get its memory.
func (s *Voices) Rewrite(name, model string, samples [][]float32) (VoiceSummary, error) {
	return s.Enroll(name, model, samples, true, false)
}

// ByName returns the profile with this name (case-insensitive).
func (s *Voices) ByName(name string) (VoiceSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.profiles {
		if strings.EqualFold(q.Name, strings.TrimSpace(name)) {
			return q.summary(), true
		}
	}
	return VoiceSummary{}, false
}

// HasChild reports whether there is a profile with the "child" flag (childmode.go).
func (s *Voices) HasChild() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.profiles {
		if p.Child {
			return true
		}
	}
	return false
}

// Enroll records a profile; child is the "child" flag of a new profile (an existing profile's flag
// is not cleared: only the UI clears it).
func (s *Voices) Enroll(name, model string, samples [][]float32, replace, child bool) (VoiceSummary, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(samples) == 0 {
		return VoiceSummary{}, errors.New("voices: a name and at least one utterance are required")
	}
	dim := len(samples[0])
	for _, v := range samples {
		if len(v) != dim || dim < minVoiceprintDim {
			return VoiceSummary{}, errors.New("voices: fingerprints of different lengths")
		}
	}
	now := time.Now().UTC()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	var p *VoiceProfile
	for _, q := range s.profiles {
		if strings.EqualFold(q.Name, name) {
			p = q
			break
		}
	}
	var next VoiceProfile
	switch {
	case p != nil && (replace || p.Model != model || len(p.Embedding) != dim):
		next = *p
		next.Embedding, next.Count, next.Model = make([]float32, dim), 0, model
		next.Child = p.Child || child
	case p != nil:
		next = *p
		next.Embedding = slices.Clone(p.Embedding)
		for i := range next.Embedding {
			next.Embedding[i] *= float32(p.Count)
		}
		next.Child = p.Child || child
	default:
		next = VoiceProfile{ID: newVoiceID(), Name: name, Model: model, Child: child, Embedding: make([]float32, dim), CreatedAt: now}
	}
	for _, v := range samples {
		for i, x := range v {
			next.Embedding[i] += x
		}
	}
	next.Count += len(samples)
	for i := range next.Embedding {
		next.Embedding[i] /= float32(next.Count)
	}
	next.UpdatedAt = now
	s.mu.Unlock()

	if err := s.save(&next); err != nil {
		return VoiceSummary{}, err
	}
	s.mu.Lock()
	s.profiles[next.ID] = &next
	s.mu.Unlock()
	return next.summary(), nil
}

// save writes the profile to backend; without one, nothing.
func (s *Voices) save(p *VoiceProfile) error {
	if s.backend == nil {
		return nil
	}
	if err := s.backend.SaveVoice(*p); err != nil {
		return fmt.Errorf("voices: %w", err)
	}
	return nil
}

// Get returns a profile by id, without the fingerprint.
func (s *Voices) Get(id string) (VoiceSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[id]
	if !ok {
		return VoiceSummary{}, false
	}
	return p.summary(), true
}

// SetChild marks a profile as a child's (or clears the mark).
func (s *Voices) SetChild(id string, child bool) (VoiceSummary, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	p, ok := s.profiles[id]
	var next VoiceProfile
	if ok {
		next = *p
	}
	s.mu.Unlock()
	if !ok {
		return VoiceSummary{}, ErrNoProfile
	}
	next.Child = child
	next.UpdatedAt = time.Now().UTC()
	if err := s.save(&next); err != nil {
		return VoiceSummary{}, err
	}
	s.mu.Lock()
	s.profiles[id] = &next
	s.mu.Unlock()
	return next.summary(), nil
}

// Remove forgets a profile: its record is deleted (in the store, with memory and labels).
func (s *Voices) Remove(id string) (VoiceSummary, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	p, ok := s.profiles[id]
	s.mu.Unlock()
	if !ok {
		return VoiceSummary{}, ErrNoProfile
	}
	if s.backend != nil {
		if err := s.backend.DeleteVoice(id); err != nil {
			return VoiceSummary{}, fmt.Errorf("voices: %w", err)
		}
	}
	s.mu.Lock()
	delete(s.profiles, id)
	s.mu.Unlock()
	return p.summary(), nil
}

// VoiceMatch is who spoke: the best profile and the similarity; known means it passed the threshold and the margin.
type VoiceMatch struct {
	ID, Name string
	Child    bool
	Score    float64
	Known    bool
}

// Match compares a fingerprint of version model with all profiles of the same version (cosine).
func (s *Voices) Match(v []float32, model string, threshold, margin float64) (VoiceMatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	best, second := VoiceMatch{Score: -2}, -2.0
	for _, p := range s.profiles {
		if len(p.Embedding) != len(v) || p.Model != model {
			continue
		}
		c := cosine(v, p.Embedding)
		switch {
		case c > best.Score:
			second = best.Score
			best = VoiceMatch{ID: p.ID, Name: p.Name, Child: p.Child, Score: c}
		case c > second:
			second = c
		}
	}
	if best.ID == "" {
		return VoiceMatch{}, false
	}
	best.Known = best.Score >= threshold && best.Score-second >= margin
	return best, true
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// DecodeVoiceprint decodes SpeechEnded.voiceprint: float32 LE. Empty or garbage gives nil.
func DecodeVoiceprint(b []byte) []float32 {
	if len(b) < 4*minVoiceprintDim || len(b)%4 != 0 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		f := math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return nil
		}
		out[i] = f
	}
	return out
}

func newVoiceID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
