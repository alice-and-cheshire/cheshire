// Package hubstate is the hub storage acting as its backends (the ports of internal/people,
// internal/stations and internal/musicaccounts): people with voices, memory, schedule owners, the
// station registry and Spotify accounts.
//
// Everything the hub reads at startup is loaded here up front (Open): a database error stops the
// startup instead of turning into "no profiles", otherwise the very first memory edit would
// overwrite a person's facts with an empty list. Writes go straight to the database; the hub's calls
// carry no context, so each write has its own time limit.
package hubstate

import (
	"context"
	"fmt"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// writeTimeout caps one write: a turn must not hang on the database.
const writeTimeout = 10 * time.Second

// Adapter is the storage for the hub.
type Adapter struct {
	st *store.Store

	people   []store.PersonVoice
	facts    map[string][]store.Fact
	owners   []store.ScheduleOwner
	stations []store.Station
}

// Open loads the hub's state from the storage.
func Open(ctx context.Context, st *store.Store) (*Adapter, error) {
	a := &Adapter{st: st}
	var err error
	if a.people, err = st.ListPeople(ctx); err != nil {
		return nil, fmt.Errorf("people: %w", err)
	}
	if a.facts, err = st.AllFacts(ctx); err != nil {
		return nil, fmt.Errorf("memory: %w", err)
	}
	if a.owners, err = st.ScheduleOwners(ctx); err != nil {
		return nil, fmt.Errorf("schedule owners: %w", err)
	}
	if a.stations, err = st.Stations(ctx); err != nil {
		return nil, fmt.Errorf("stations: %w", err)
	}
	return a, nil
}

// People returns the hub's people backends (hub.Deps.People).
func (a *Adapter) People() people.Backends {
	return people.Backends{Voices: a, Memory: a, Owners: a}
}

// Registry returns the live station registry over the database (hub.Deps.Stations). stationsEnv is
// CHESHIRE_STATIONS from the environment: when set, the registry comes from it and is read-only
// (docs/architecture.md §4.5). Spotify accounts are the Adapter itself (musicaccounts.AccountStore).
func (a *Adapter) Registry(stationsEnv string) (*stations.Registry, error) {
	return stations.NewRegistry(stationsEnv, a)
}

func ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), writeTimeout)
}

// LoadVoices returns the people; a person without a voice is a profile without a print.
func (a *Adapter) LoadVoices() ([]people.VoiceProfile, error) {
	out := make([]people.VoiceProfile, 0, len(a.people))
	for _, p := range a.people {
		v := people.VoiceProfile{ID: p.ID, Name: p.Name, Child: p.Child, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
		if p.Voice != nil {
			v.Count, v.Embedding, v.Model = p.Voice.Samples, p.Voice.Embedding, p.Voice.Model
		}
		out = append(out, v)
	}
	return out, nil
}

// SaveVoice saves a person and their voice.
func (a *Adapter) SaveVoice(p people.VoiceProfile) error {
	c, cancel := ctx()
	defer cancel()
	var voice *store.Voiceprint
	if len(p.Embedding) > 0 {
		voice = &store.Voiceprint{Model: p.Model, Samples: p.Count, Embedding: p.Embedding, UpdatedAt: p.UpdatedAt}
	}
	return a.st.SavePerson(c, store.Person{ID: p.ID, Name: p.Name, Child: p.Child, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}, voice)
}

// DeleteVoice forgets a person: voice, memory and marks go by cascade.
func (a *Adapter) DeleteVoice(id string) error {
	c, cancel := ctx()
	defer cancel()
	return a.st.DeletePerson(c, id)
}

// LoadMemory returns the facts and "last heard" of those who have them.
func (a *Adapter) LoadMemory() (map[string]people.MemoryRecord, error) {
	out := map[string]people.MemoryRecord{}
	for _, p := range a.people {
		fs := a.facts[p.ID]
		if len(fs) == 0 && p.LastSeenAt.IsZero() {
			continue
		}
		rec := people.MemoryRecord{LastSeen: p.LastSeenAt, Facts: make([]people.Fact, 0, len(fs))}
		for _, f := range fs {
			rec.Facts = append(rec.Facts, people.Fact{ID: f.ID, Text: f.Text, CreatedAt: f.CreatedAt})
		}
		out[p.ID] = rec
	}
	return out, nil
}

// SaveFacts saves a person's whole list of facts.
func (a *Adapter) SaveFacts(person string, rec people.MemoryRecord) error {
	c, cancel := ctx()
	defer cancel()
	fs := make([]store.Fact, 0, len(rec.Facts))
	for _, f := range rec.Facts {
		fs = append(fs, store.Fact{ID: f.ID, Text: f.Text, CreatedAt: f.CreatedAt})
	}
	return a.st.ReplaceFacts(c, person, fs)
}

// SaveLastSeen records when the person was heard.
func (a *Adapter) SaveLastSeen(person string, rec people.MemoryRecord) error {
	c, cancel := ctx()
	defer cancel()
	return a.st.SetLastSeen(c, person, rec.LastSeen)
}

// DeleteMemory deletes a person's facts (the person was already deleted by DeleteVoice; a repeat is harmless).
func (a *Adapter) DeleteMemory(person string) error {
	c, cancel := ctx()
	defer cancel()
	return a.st.ReplaceFacts(c, person, nil)
}

// LoadOwners returns the marks by station.
func (a *Adapter) LoadOwners() (map[string]map[string]people.ScheduleOwner, error) {
	out := map[string]map[string]people.ScheduleOwner{}
	for _, o := range a.owners {
		m := out[o.DeviceID]
		if m == nil {
			m = map[string]people.ScheduleOwner{}
			out[o.DeviceID] = m
		}
		m[o.ScheduleID] = people.ScheduleOwner{Person: o.PersonID, Kind: o.Kind, Deadline: o.Deadline, SetAt: o.SetAt}
	}
	return out, nil
}

// SaveOwners writes all marks at once.
func (a *Adapter) SaveOwners(all map[string]map[string]people.ScheduleOwner) error {
	c, cancel := ctx()
	defer cancel()
	var list []store.ScheduleOwner
	for dev, m := range all {
		for id, o := range m {
			list = append(list, store.ScheduleOwner{DeviceID: dev, ScheduleID: id, PersonID: o.Person, Kind: o.Kind, Deadline: o.Deadline, SetAt: o.SetAt})
		}
	}
	return a.st.ReplaceScheduleOwners(c, list)
}

// LoadStations returns the registry from the database.
func (a *Adapter) LoadStations() ([]stations.Record, error) {
	out := make([]stations.Record, 0, len(a.stations))
	for _, s := range a.stations {
		out = append(out, stations.Record{DeviceID: s.DeviceID, Name: s.Name, Room: s.Room, TokenHash: s.TokenHash})
	}
	return out, nil
}

// SaveStations writes the whole registry.
func (a *Adapter) SaveStations(list []stations.Record) error {
	c, cancel := ctx()
	defer cancel()
	out := make([]store.Station, 0, len(list))
	for _, s := range list {
		out = append(out, store.Station{DeviceID: s.DeviceID, Name: s.Name, Room: s.Room, TokenHash: s.TokenHash})
	}
	return a.st.ReplaceStations(c, out)
}

// LoadAccounts returns the Spotify accounts.
func (a *Adapter) LoadAccounts() ([]musicaccounts.Account, error) {
	c, cancel := ctx()
	defer cancel()
	list, err := a.st.SpotifyAccounts(c)
	if err != nil {
		return nil, err
	}
	out := make([]musicaccounts.Account, 0, len(list))
	for _, x := range list {
		out = append(out, musicaccounts.Account{ID: x.ID, SpotifyUserID: x.SpotifyUserID, DisplayName: x.DisplayName,
			DeviceName: x.DeviceName, PersonID: x.PersonID, Default: x.Default, RefreshToken: x.RefreshToken,
			CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt})
	}
	return out, nil
}

// SaveAccounts writes the whole set of accounts. A person who was already deleted (the database
// removed the link from the account, while the set in the hub's memory remembers it until a
// restart) is not written: otherwise the foreign key would refuse every following edit.
func (a *Adapter) SaveAccounts(list []musicaccounts.Account) error {
	c, cancel := ctx()
	defer cancel()
	out := make([]store.SpotifyAccount, 0, len(list))
	for _, x := range list {
		person := x.PersonID
		if person != "" {
			ok, err := a.st.PersonExists(c, person)
			if err != nil {
				return err
			}
			if !ok {
				person = ""
			}
		}
		out = append(out, store.SpotifyAccount{ID: x.ID, SpotifyUserID: x.SpotifyUserID, DisplayName: x.DisplayName,
			DeviceName: x.DeviceName, PersonID: person, Default: x.Default, RefreshToken: x.RefreshToken,
			CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt})
	}
	return a.st.ReplaceSpotifyAccounts(c, out)
}

var (
	_ people.VoiceBackend        = (*Adapter)(nil)
	_ people.MemoryBackend       = (*Adapter)(nil)
	_ people.OwnerBackend        = (*Adapter)(nil)
	_ stations.Backend           = (*Adapter)(nil)
	_ musicaccounts.AccountStore = (*Adapter)(nil)
)
