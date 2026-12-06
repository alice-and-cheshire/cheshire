// Package stations is the hub's station registry: device_id → name, room, token. Two sources
// (docs/architecture.md §4.5): CHESHIRE_STATIONS=id:name:room:token;… wins while it is set (the
// registry is then read-only in the UI), and the hub storage, where stations are added in the UI.
// The storage registry is live: a station added in the UI connects without a restart.
//
// Tokens are kept only as sha256: in memory, in the database and in the comparison when a station
// logs in. The hub issues station tokens, when a station is added in the UI or paired by code
// (pairing.go); a revoked token is a hash of all zeros (RevokedHash): nothing lets such a station
// in until it is paired again.
//
// Errors returned to the registry page are shown verbatim in the web UI, so they stay Russian.
package stations

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Station is a registry station. Fields never change after publishing: an edit in the UI
// replaces the whole station, and an open session lives with the old one until it reconnects.
type Station struct {
	DeviceID string
	Name     string
	Room     string
	// tokenHash is the sha256 of the station token; hasToken says it exists (a revoked one does not).
	tokenHash [32]byte
	hasToken  bool
}

// HasToken reports whether the station has a token (not revoked).
func (s *Station) HasToken() bool { return s.hasToken }

// RevokedHash is the "hash" of a revoked token: 32 zero bytes with no known preimage. Not an
// empty string, for the sake of rollback: a hub without pairing reads such a record as a normal
// one (and does not let the station in), while it would take an empty hash as broken and not start.
var RevokedHash = strings.Repeat("0", 2*sha256.Size)

// Record is a station as it is stored: the token only as sha256 (hex); RevokedHash (or empty, as
// the first builds with pairing wrote it) means revoked.
type Record struct {
	DeviceID  string
	Name      string
	Room      string
	TokenHash string
}

// Backend is where the editable registry lives. The whole list: its order is the registry order.
type Backend interface {
	LoadStations() ([]Record, error)
	SaveStations(list []Record) error
}

// Where the registry comes from (Registry.Managed).
const (
	ManagedByEnv   = "env"   // CHESHIRE_STATIONS: read-only in the UI
	ManagedByStore = "store" // added in the UI
)

// Registry holds the stations in registry order: the UI, ListStations and Spotify walk them in
// this order (walking a map gave a random one, and the cards in the UI jumped around).
type Registry struct {
	// writeMu allows one edit at a time: the write to the backend and the publish.
	writeMu sync.Mutex

	mu    sync.RWMutex
	byID  map[string]*Station
	order []*Station

	backend Backend // nil means read-only (CHESHIRE_STATIONS, tests)
	managed string
}

// ErrReadOnly: the registry is set by the environment.
// UI text: "the station registry is set by CHESHIRE_STATIONS: edit it in the deployment environment".
var ErrReadOnly = errors.New("реестр станций задан CHESHIRE_STATIONS: правится в окружении деплоя")

// ErrNoStation: no such station in the registry. UI text: "no such station".
var ErrNoStation = errors.New("нет такой станции")

// NewRegistry returns the hub registry with a storage: if env (CHESHIRE_STATIONS) is set it wins
// and is read-only; otherwise the stations come from backend and are edited in the UI. An empty
// registry is not an error: a fresh install adds stations in the UI.
func NewRegistry(env string, backend Backend) (*Registry, error) {
	if strings.TrimSpace(env) != "" {
		return ParseRegistry(env)
	}
	r := &Registry{byID: map[string]*Station{}, backend: backend, managed: ManagedByStore}
	if backend == nil {
		return r, nil
	}
	list, err := backend.LoadStations()
	if err != nil {
		return nil, fmt.Errorf("stations: %w", err)
	}
	if err := r.publish(list); err != nil {
		return nil, err
	}
	return r, nil
}

// ParseRegistry parses "id:name:room:token;…". Name and room have no colons.
func ParseRegistry(s string) (*Registry, error) {
	if strings.TrimSpace(s) == "" {
		return nil, fmt.Errorf("CHESHIRE_STATIONS is empty: the station registry is required")
	}
	list, err := ParseRecords(s)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("CHESHIRE_STATIONS has no stations")
	}
	r := &Registry{byID: map[string]*Station{}, managed: ManagedByEnv}
	if err := r.publish(list); err != nil {
		return nil, err
	}
	return r, nil
}

// ParseRecords parses CHESHIRE_STATIONS records with sha256 of the tokens (the storage imports the
// same). An empty string is an empty list.
func ParseRecords(s string) ([]Record, error) {
	var out []Record
	seen := map[string]bool{}
	for i, ent := range strings.Split(s, ";") {
		if strings.TrimSpace(ent) == "" {
			continue // a trailing ";" is not an error
		}
		f := strings.SplitN(ent, ":", 4)
		// The token never gets into the error message: it goes to the pod log.
		if len(f) != 4 {
			return nil, fmt.Errorf("CHESHIRE_STATIONS entry %d: want id:name:room:token", i+1)
		}
		id := strings.TrimSpace(f[0])
		switch {
		case id == "":
			return nil, fmt.Errorf("CHESHIRE_STATIONS entry %d: empty device id", i+1)
		case f[3] == "":
			return nil, fmt.Errorf("CHESHIRE_STATIONS entry %d (%s): empty token", i+1, id)
		case seen[id]:
			return nil, fmt.Errorf("CHESHIRE_STATIONS entry %d: duplicate device id %s", i+1, id)
		}
		seen[id] = true
		out = append(out, Record{DeviceID: id, Name: f[1], Room: f[2], TokenHash: HashToken(f[3])})
	}
	return out, nil
}

// HashToken returns the sha256 of a station token, hex.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// publish replaces the stations with the list (under writeMu or before the registry is published).
func (r *Registry) publish(list []Record) error {
	byID := make(map[string]*Station, len(list))
	order := make([]*Station, 0, len(list))
	for _, rec := range list {
		st := &Station{DeviceID: rec.DeviceID, Name: rec.Name, Room: rec.Room,
			hasToken: rec.TokenHash != "" && rec.TokenHash != RevokedHash}
		raw, err := hex.DecodeString(rec.TokenHash)
		if st.hasToken && (err != nil || len(raw) != len(st.tokenHash)) {
			return fmt.Errorf("station %s: bad token hash", rec.DeviceID)
		}
		copy(st.tokenHash[:], raw)
		if byID[st.DeviceID] != nil {
			return fmt.Errorf("station %s: duplicate device id", st.DeviceID)
		}
		byID[st.DeviceID] = st
		order = append(order, st)
	}
	r.mu.Lock()
	r.byID, r.order = byID, order
	r.mu.Unlock()
	return nil
}

// Auth returns the device by id+token; nil if they do not match.
func (r *Registry) Auth(deviceID, token string) *Station {
	r.mu.RLock()
	st, ok := r.byID[deviceID]
	r.mu.RUnlock()
	if !ok || !st.hasToken {
		return nil
	}
	got := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(st.tokenHash[:], got[:]) != 1 {
		return nil
	}
	return st
}

// List returns the stations in registry order.
func (r *Registry) List() []*Station {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]*Station(nil), r.order...)
}

// Get returns a station by device_id; nil if it is not in the registry.
func (r *Registry) Get(deviceID string) *Station {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byID[deviceID]
}

// Managed says where the registry comes from: ManagedByEnv or ManagedByStore.
func (r *Registry) Managed() string { return r.managed }

// Editable reports whether the registry is edited in the UI.
func (r *Registry) Editable() bool { return r.backend != nil && r.managed == ManagedByStore }

// records returns the current list for writing.
func (r *Registry) records() []Record {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Record, 0, len(r.order))
	for _, st := range r.order {
		rec := Record{DeviceID: st.DeviceID, Name: st.Name, Room: st.Room, TokenHash: RevokedHash}
		if st.hasToken {
			rec.TokenHash = hex.EncodeToString(st.tokenHash[:])
		}
		out = append(out, rec)
	}
	return out
}

// change edits the list: write to the backend, then publish.
func (r *Registry) change(fn func(list []Record) ([]Record, error)) error {
	if !r.Editable() {
		return ErrReadOnly
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	next, err := fn(r.records())
	if err != nil {
		return err
	}
	if err := r.backend.SaveStations(next); err != nil {
		return fmt.Errorf("stations: %w", err)
	}
	return r.publish(next)
}

// validStationField: name and room without ":" and ";", so the registry stays expressible in
// CHESHIRE_STATIONS (and back).
func validStationField(s string) bool { return !strings.ContainsAny(s, ":;\n") }

// PutStation adds a station or edits its name and room. An empty token for a new station makes
// the hub invent one and return it (to show once); an existing station keeps its token. A new
// station goes to the end.
func (r *Registry) PutStation(deviceID, name, room, token string) (issued string, err error) {
	deviceID, name, room = strings.TrimSpace(deviceID), strings.TrimSpace(name), strings.TrimSpace(room)
	switch {
	case deviceID == "" || len(deviceID) > 64 || !validStationField(deviceID) || strings.ContainsAny(deviceID, " /"):
		return "", errors.New("device_id: нужен непустой id без пробелов, «/», «:» и «;»")
	case len(name) > 64 || len(room) > 64 || !validStationField(name) || !validStationField(room):
		return "", errors.New("имя и комната — до 64 знаков, без «:» и «;»")
	case token != "" && len(token) < 16:
		return "", errors.New("токен станции — не короче 16 знаков")
	}
	err = r.change(func(list []Record) ([]Record, error) {
		i := slices.IndexFunc(list, func(s Record) bool { return s.DeviceID == deviceID })
		if i < 0 {
			if token == "" {
				token = NewToken()
				issued = token
			}
			return append(list, Record{DeviceID: deviceID, Name: name, Room: room, TokenHash: HashToken(token)}), nil
		}
		list[i].Name, list[i].Room = name, room
		if token != "" {
			list[i].TokenHash = HashToken(token)
		}
		return list, nil
	})
	return issued, err
}

// RotateStationToken issues a new station token (the old one stops working at the next login).
func (r *Registry) RotateStationToken(deviceID string) (string, error) {
	token := NewToken()
	if err := r.setTokenHash(deviceID, HashToken(token)); err != nil {
		return "", err
	}
	return token, nil
}

// RevokeStationToken makes the station token stop working with no new one: an open session lives
// until it reconnects (the caller cuts it), after that the station only asks for pairing.
func (r *Registry) RevokeStationToken(deviceID string) error {
	return r.setTokenHash(deviceID, RevokedHash)
}

func (r *Registry) setTokenHash(deviceID, hash string) error {
	return r.change(func(list []Record) ([]Record, error) {
		i := slices.IndexFunc(list, func(s Record) bool { return s.DeviceID == deviceID })
		if i < 0 {
			return nil, ErrNoStation
		}
		list[i].TokenHash = hash
		return list, nil
	})
}

// Pair pairs by code (Pairings.Approve): the station joins the registry (a known one with the new
// name and room) with a fresh token; the token is for it alone.
func (r *Registry) Pair(deviceID, name, room string) (string, error) {
	token := NewToken()
	if _, err := r.PutStation(deviceID, name, room, token); err != nil {
		return "", err
	}
	return token, nil
}

// DeleteStation removes a station from the registry; an open session lives until it reconnects.
func (r *Registry) DeleteStation(deviceID string) error {
	return r.change(func(list []Record) ([]Record, error) {
		i := slices.IndexFunc(list, func(s Record) bool { return s.DeviceID == deviceID })
		if i < 0 {
			return nil, ErrNoStation
		}
		return slices.Delete(list, i, i+1), nil
	})
}

// ReorderStations sets a new order: exactly the same device_ids.
func (r *Registry) ReorderStations(ids []string) error {
	return r.change(func(list []Record) ([]Record, error) {
		if len(ids) != len(list) {
			return nil, errors.New("порядок должен назвать все станции реестра")
		}
		next := make([]Record, 0, len(list))
		for _, id := range ids {
			i := slices.IndexFunc(list, func(s Record) bool { return s.DeviceID == id })
			if i < 0 || slices.ContainsFunc(next, func(s Record) bool { return s.DeviceID == id }) {
				return nil, fmt.Errorf("порядок: неизвестная или повторная станция %q", id)
			}
			next = append(next, list[i])
		}
		return next, nil
	})
}

// NewToken returns a random station token (24 bytes, base64url).
func NewToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// DisplayName is the name for people: the registry name, else the room, else the device_id.
func (s *Station) DisplayName() string {
	switch {
	case s.Name != "":
		return s.Name
	case s.Room != "":
		return s.Room
	}
	return s.DeviceID
}
