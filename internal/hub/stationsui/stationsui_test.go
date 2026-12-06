package stationsui

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// memStations — an in-memory registry: a backend for the tests.
type memStations struct {
	mu   sync.Mutex
	list []stations.Record
}

func (m *memStations) LoadStations() ([]stations.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list), nil
}

func (m *memStations) SaveStations(list []stations.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = slices.Clone(list)
	return nil
}

// fakeLink — the station's live session: remembers why it was dropped.
type fakeLink struct{ killed error }

func (l *fakeLink) Kill(cause error) { l.killed = cause }

type fixture struct {
	t     *testing.T
	back  *memStations
	reg   *stations.Registry
	pairs *stations.Pairings
	links map[string]*fakeLink
	mux   *http.ServeMux
}

func newFixture(t *testing.T, env string, role auth.Role) *fixture {
	t.Helper()
	back := &memStations{}
	reg, err := stations.NewRegistry(env, back)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, back: back, reg: reg, pairs: stations.NewPairings(reg), links: map[string]*fakeLink{}}
	sessions := NewSessions(func(id string) Link {
		if l := f.links[id]; l != nil {
			return l
		}
		return nil
	})
	protect := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "u1", Role: role})))
		})
	}
	f.mux = http.NewServeMux()
	New(slog.New(slog.NewTextHandler(io.Discard, nil)), reg, f.pairs, sessions).Mount(f.mux, protect, httpjson.Guard)
	return f
}

func (f *fixture) do(method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// online — the station is connected with its session.
func (f *fixture) online(id string) *fakeLink {
	l := &fakeLink{}
	f.links[id] = l
	return l
}

func TestStationsAPI(t *testing.T) {
	f := newFixture(t, "", auth.RoleAdmin)
	w, out := f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"STATION-1","name":"Kitchen","room":"kitchen"}`)
	tok, _ := out["token"].(string)
	if w.Code != 200 || tok == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"STATION-2","name":"Hall","token":"a-token-of-16-chars"}`)
	if w, _ := f.do("POST", "/ui/api/admin/stations/order", `{"device_ids":["STATION-2","STATION-1"]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	_, out = f.do("GET", "/ui/api/admin/stations", "")
	list := out["stations"].([]any)
	if out["editable"] != true || len(list) != 2 || list[0].(map[string]any)["device_id"] != "STATION-2" {
		t.Fatalf("%v", out)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/order", `{"device_ids":["STATION-2"]}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/delete", `{"device_id":"NOPE"}`); w.Code != 404 {
		t.Fatal(w.Code)
	}
	saved := f.back.list
	if len(saved) != 2 || saved[0].DeviceID != "STATION-2" || strings.Contains(saved[1].TokenHash, tok) {
		t.Fatalf("%+v", saved)
	}
}

// Any token change drops the session that came in with the old one: rotation (the new token goes
// only to the admin, never over the stream: the session may belong to whoever stole the old one), a
// token written by hand, revocation, removal. Renaming without a token does not touch the session.
func TestTokenChangesDropSession(t *testing.T) {
	f := newFixture(t, "", auth.RoleAdmin)
	_, out := f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"S1","name":"Kitchen"}`)
	old := out["token"].(string)

	l := f.online("S1")
	if w, _ := f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"S1","name":"Кухня"}`); w.Code != 200 || l.killed != nil {
		t.Fatal("renaming dropped the session", w.Code)
	}

	w, out := f.do("POST", "/ui/api/admin/stations/rotate", `{"device_id":"S1"}`)
	rotated, _ := out["token"].(string)
	if w.Code != 200 || rotated == "" || rotated == old || out["pushed"] != nil {
		t.Fatal(w.Code, out)
	}
	if !errors.Is(l.killed, ErrTokenChanged) || f.reg.Auth("S1", old) != nil || f.reg.Auth("S1", rotated) == nil {
		t.Fatal("rotation: the session with the old token is alive or the tokens are mixed up", l.killed)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/rotate", `{"device_id":"NOPE"}`); w.Code != 404 {
		t.Fatal(w.Code)
	}

	l = f.online("S1")
	f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"S1","name":"Кухня","token":"another-token-16chars"}`)
	if !errors.Is(l.killed, ErrTokenChanged) {
		t.Fatal("a token was written by hand, yet the session is alive")
	}

	l = f.online("S1")
	if w, _ := f.do("POST", "/ui/api/admin/stations/revoke", `{"device_id":"S1"}`); w.Code != 200 || !errors.Is(l.killed, ErrTokenChanged) {
		t.Fatal("revocation", w.Code, l.killed)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/revoke", `{"device_id":"NOPE"}`); w.Code != 404 {
		t.Fatal(w.Code)
	}
	_, out = f.do("GET", "/ui/api/admin/stations", "")
	if s := out["stations"].([]any)[0].(map[string]any); s["token"] != false || f.back.list[0].TokenHash != stations.RevokedHash {
		t.Fatalf("%v %+v", out, f.back.list)
	}

	l = f.online("S1")
	if w, _ := f.do("POST", "/ui/api/admin/stations/delete", `{"device_id":"S1"}`); w.Code != 200 || !errors.Is(l.killed, ErrTokenChanged) {
		t.Fatal("removal", w.Code, l.killed)
	}
}

func TestStationsFromEnvReadOnly(t *testing.T) {
	f := newFixture(t, "ENV-1:Hall:hall:token", auth.RoleAdmin)
	_, out := f.do("GET", "/ui/api/admin/stations", "")
	if out["managed"] != "env" || out["editable"] != false {
		t.Fatalf("%v", out)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"X"}`); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestStationsMemberForbidden(t *testing.T) {
	f := newFixture(t, "", auth.RoleMember)
	if w, _ := f.do("GET", "/ui/api/admin/stations", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/save", `{"device_id":"X"}`); w.Code != 403 {
		t.Fatal(w.Code)
	}
}

// Pairing from the UI: the request in the list, a wrong and a right code; approval drops the
// session with the old token of the same device_id; a request for the id of a station with a valid
// token is flagged.
func TestStationPairingAPI(t *testing.T) {
	f := newFixture(t, "", auth.RoleAdmin)
	tk, err := f.pairs.Request(stations.Applicant{DeviceID: "NEW-1", Model: "Board X", Platform: "cucumber",
		Firmware: "20261206-1", Peer: "192.0.2.7"})
	if err != nil {
		t.Fatal(err)
	}
	_, out := f.do("GET", "/ui/api/admin/stations", "")
	pending := out["pending"].([]any)
	if len(pending) != 1 {
		t.Fatalf("%v", out)
	}
	p := pending[0].(map[string]any)
	if p["device_id"] != "NEW-1" || p["model"] != "Board X" || p["peer"] != "192.0.2.7" || p["known"] != false ||
		p["has_token"] != false || p["online"] != false || p["expires_at"] == nil || p["code"] != nil {
		t.Fatalf("request: %v", p)
	}
	wrong := "000000"
	if tk.Code == wrong {
		wrong = "111111"
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/pair", `{"device_id":"NEW-1","code":"`+wrong+`"}`); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/pair", `{"device_id":"NOPE","code":"`+tk.Code+`"}`); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	body := `{"device_id":"NEW-1","code":"` + tk.Code + `","name":"Кухня","room":"kitchen"}`
	if w, _ := f.do("POST", "/ui/api/admin/stations/pair", body); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if g := <-tk.Granted(); f.reg.Auth("NEW-1", g.Token) == nil || g.Name != "Кухня" {
		t.Fatalf("grant %+v", g)
	}
	_, out = f.do("GET", "/ui/api/admin/stations", "")
	if s := out["stations"].([]any)[0].(map[string]any); s["device_id"] != "NEW-1" || s["token"] != true || len(out["pending"].([]any)) != 0 {
		t.Fatalf("%v", out)
	}

	// A request for the id of a connected station with a valid token: the list shows it, and approval
	// drops the session with the old token.
	l := f.online("NEW-1")
	tk2, err := f.pairs.Request(stations.Applicant{DeviceID: "NEW-1", Peer: "192.0.2.66"})
	if err != nil {
		t.Fatal(err)
	}
	_, out = f.do("GET", "/ui/api/admin/stations", "")
	if p := out["pending"].([]any)[0].(map[string]any); p["known"] != true || p["has_token"] != true || p["online"] != true {
		t.Fatalf("request for a station with a token: %v", p)
	}
	if w, _ := f.do("POST", "/ui/api/admin/stations/pair", `{"device_id":"NEW-1","code":"`+tk2.Code+`"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !errors.Is(l.killed, ErrTokenChanged) {
		t.Fatal("approval left the session with the old token")
	}

	// Brute-forcing codes: after ten wrong ones a minute, 429.
	for i, id := range []string{"NEW-2", "NEW-3"} {
		if _, err := f.pairs.Request(stations.Applicant{DeviceID: id, Peer: "192.0.2." + string(rune('8'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"NEW-2", "NEW-3"} {
		for range 5 {
			f.do("POST", "/ui/api/admin/stations/pair", `{"device_id":"`+id+`","code":"x"}`)
		}
	}
	tk4, _ := f.pairs.Request(stations.Applicant{DeviceID: "NEW-4", Peer: "192.0.2.10"})
	if w, _ := f.do("POST", "/ui/api/admin/stations/pair", `{"device_id":"NEW-4","code":"`+tk4.Code+`"}`); w.Code != 429 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestSessionsWithoutHub(t *testing.T) {
	s := NewSessions(nil)
	if s.Online("X") {
		t.Fatal("a station is connected without a hub")
	}
	s.Drop("X")
}
