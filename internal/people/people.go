// Package people is the hub's people: voices (profiles and recognition, voices.go), their short memory
// (memory.go) and "whose schedule" labels (owners.go), together with thresholds, limits and rules
// ("memory only for live profiles"). The backends below decide where it all lives: the hub's store
// (internal/store/hubstate) or files in CHESHIRE_VOICE_DIR (how the hub lived before the store; the
// one-time import reads them too, internal/store/legacy). The turn, i.e. recognising the speaker, recording a voice,
// personalising the agent's request, stays in the hub (speaker.go, persona.go).
//
// people.go holds the storage ports and the assembly. Without a backend, memory only (tests).
package people

import (
	"log/slog"
	"time"
)

// VoiceBackend holds voice profiles. Load is called once at start; a profile without a fingerprint is
// a person without a voice.
type VoiceBackend interface {
	LoadVoices() ([]VoiceProfile, error)
	SaveVoice(p VoiceProfile) error
	// DeleteVoice forgets a person; the store takes their memory and schedule labels with them.
	DeleteVoice(id string) error
}

// MemoryRecord is one person's memory.
type MemoryRecord struct {
	Facts    []Fact
	LastSeen time.Time
}

// MemoryBackend is people's memory by profile id. Save* get the whole record: a file needs all
// of it, a database writes only its own part (facts or time).
type MemoryBackend interface {
	LoadMemory() (map[string]MemoryRecord, error)
	SaveFacts(person string, rec MemoryRecord) error
	SaveLastSeen(person string, rec MemoryRecord) error
	DeleteMemory(person string) error
}

// OwnerBackend holds schedule owners: device_id → schedule id → label. There are dozens of labels, and
// they are all written at once.
type OwnerBackend interface {
	LoadOwners() (map[string]map[string]ScheduleOwner, error)
	SaveOwners(all map[string]map[string]ScheduleOwner) error
}

// Backends is where people live. An empty field means memory only.
type Backends struct {
	Voices VoiceBackend
	Memory MemoryBackend
	Owners OwnerBackend
}

// Files keeps profiles, memory and labels in files of directory voiceDir (a profile is <id>.json, memory
// memory/<id>.json, labels owners/schedules.json); an empty voiceDir gives nothing (memory only).
// That is how the hub lived before the store, and how the one-time import reads them, with the same code and the same
// checks.
func Files(voiceDir string, log *slog.Logger) Backends {
	return Backends{Voices: voiceFiles(voiceDir, log), Memory: memoryFiles(voiceDir, log), Owners: ownerFile(voiceDir)}
}

// OrFiles returns these backends, with the missing ones as files in voiceDir (Files): that is how a hub without a store keeps
// people in CHESHIRE_VOICE_DIR.
func (b Backends) OrFiles(voiceDir string, log *slog.Logger) Backends {
	files := Files(voiceDir, log)
	if b.Voices == nil {
		b.Voices = files.Voices
	}
	if b.Memory == nil {
		b.Memory = files.Memory
	}
	if b.Owners == nil {
		b.Owners = files.Owners
	}
	return b
}

// HasVoices reports whether there is at least one voice profile. A store that cannot be read counts
// as yes: whoever asks wants to know whether an unknown voice may be trusted, and "maybe" is no.
func (b Backends) HasVoices() bool {
	if b.Voices == nil {
		return false
	}
	p, err := b.Voices.LoadVoices()
	return err != nil || len(p) > 0
}

// People are one hub's voices, memory and labels.
type People struct {
	Voices *Voices
	Memory *Memory
	Owners *Owners
}

// New builds people from the backends. Memory is written only for a person who has a voice: a turn
// started before «забудь меня» does not resurrect a deleted profile's record (Memory.change), and memory
// without a profile left over from the previous run is deleted right here.
func New(b Backends, log *slog.Logger) *People {
	p := &People{
		Voices: NewVoices(b.Voices, log),
		Memory: NewMemory(b.Memory, log),
		Owners: NewOwners(b.Owners, log),
	}
	p.Memory.owner = func(id string) bool { _, ok := p.Voices.Get(id); return ok }
	p.Memory.PruneOrphans()
	return p
}
