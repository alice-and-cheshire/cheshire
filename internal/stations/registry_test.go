package stations

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// memStations is a registry in memory: a backend for tests.
type memStations struct {
	mu   sync.Mutex
	list []Record
	fail error
}

func (m *memStations) LoadStations() ([]Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list), nil
}

func (m *memStations) SaveStations(list []Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.list = slices.Clone(list)
	return nil
}

func ids(r *Registry) []string {
	var out []string
	for _, s := range r.List() {
		out = append(out, s.DeviceID)
	}
	return out
}

func TestRegistryEditable(t *testing.T) {
	back := &memStations{}
	reg, err := NewRegistry("", back)
	if err != nil || !reg.Editable() || reg.Managed() != ManagedByStore || len(reg.List()) != 0 {
		t.Fatal(reg, err)
	}
	tokA, err := reg.PutStation("A1", "Спальня", "bedroom", "")
	if err != nil || len(tokA) < 16 {
		t.Fatal(tokA, err)
	}
	if _, err := reg.PutStation("B2", "Кухня", "kitchen", "given-token-1234"); err != nil {
		t.Fatal(err)
	}
	if reg.Auth("A1", tokA) == nil || reg.Auth("B2", "given-token-1234") == nil {
		t.Fatal("new stations are not let in")
	}
	// Editing the name does not change the token; rotating does.
	if issued, err := reg.PutStation("A1", "Детская", "kids", ""); err != nil || issued != "" {
		t.Fatal(issued, err)
	}
	if st := reg.Auth("A1", tokA); st == nil || st.Name != "Детская" {
		t.Fatal("editing the name broke login", st)
	}
	tok2, err := reg.RotateStationToken("A1")
	if err != nil || reg.Auth("A1", tokA) != nil || reg.Auth("A1", tok2) == nil {
		t.Fatal("token rotation", err)
	}
	if err := reg.ReorderStations([]string{"B2", "A1"}); err != nil || !slices.Equal(ids(reg), []string{"B2", "A1"}) {
		t.Fatal(ids(reg), err)
	}
	if err := reg.ReorderStations([]string{"B2", "B2"}); err == nil {
		t.Fatal("repeat in the order")
	}
	// Restart: the same registry from the backend.
	again, err := NewRegistry("", back)
	if err != nil || !slices.Equal(ids(again), []string{"B2", "A1"}) || again.Auth("A1", tok2) == nil {
		t.Fatal(ids(again), err)
	}
	if err := reg.DeleteStation("B2"); err != nil || reg.Get("B2") != nil {
		t.Fatal(err)
	}
	if err := reg.DeleteStation("B2"); !errors.Is(err, ErrNoStation) {
		t.Fatal(err)
	}
	// The write failed: the registry in memory is unchanged.
	back.fail = errors.New("disk full")
	if _, err := reg.PutStation("C3", "", "", ""); err == nil || reg.Get("C3") != nil {
		t.Fatal("failed write published", err)
	}
	for _, bad := range [][3]string{{"", "a", "b"}, {"A:1", "a", "b"}, {"A1", "a;b", "c"}, {"has space", "", ""}} {
		if _, err := reg.PutStation(bad[0], bad[1], bad[2], ""); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// CHESHIRE_STATIONS beats the storage and is read-only.
func TestRegistryEnvWins(t *testing.T) {
	back := &memStations{list: []Record{{DeviceID: "S1", TokenHash: HashToken("t")}}}
	reg, err := NewRegistry("E1:Зал:hall:tok", back)
	if err != nil || reg.Editable() || reg.Managed() != ManagedByEnv || !slices.Equal(ids(reg), []string{"E1"}) {
		t.Fatal(ids(reg), err)
	}
	if _, err := reg.PutStation("X", "", "", ""); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if _, err := NewRegistry("broken", back); err == nil {
		t.Fatal("broken CHESHIRE_STATIONS")
	}
}

func TestParseRegistry(t *testing.T) {
	reg, err := ParseRegistry("B2:Кухня:kitchen:t2;A1:Спальня:bedroom:t1;")
	if err != nil {
		t.Fatal(err)
	}
	list := reg.List()
	if len(list) != 2 || list[0].DeviceID != "B2" || list[1].DeviceID != "A1" {
		t.Fatalf("registry order not kept: %+v", list)
	}
	if reg.Auth("A1", "t1") == nil || reg.Auth("A1", "t2") != nil || reg.Auth("C3", "t1") != nil {
		t.Fatal("Auth")
	}
	if reg.Get("B2").Name != "Кухня" || reg.Get("nope") != nil {
		t.Fatal("Get")
	}
	for in, want := range map[string]string{
		"":                     "is empty",
		"A1:Спальня:bedroom":   "entry 1: want id:name:room:token",
		":Спальня:bedroom:t":   "empty device id",
		"A1:Спальня:bedroom:":  "empty token",
		"A1:a:b:t1;A1:c:d:t2":  "duplicate device id A1",
		"A1:a:b:secret;broken": "entry 2",
		";;":                   "no stations",
	} {
		_, err := ParseRegistry(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: error %v, want %q", in, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Fatalf("token in the error text: %v", err)
		}
	}
}
