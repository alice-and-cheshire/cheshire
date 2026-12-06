package uiapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// fakeVoices and fakeMemory — people without internal/people: the People page on ports alone.
type fakeVoices struct {
	list     []people.VoiceSummary
	childErr error
}

func (f *fakeVoices) List() []people.VoiceSummary { return f.list }

func (f *fakeVoices) Get(id string) (people.VoiceSummary, bool) {
	for _, p := range f.list {
		if p.ID == id {
			return p, true
		}
	}
	return people.VoiceSummary{}, false
}

func (f *fakeVoices) SetChild(id string, child bool) (people.VoiceSummary, error) {
	p, ok := f.Get(id)
	if !ok {
		return p, people.ErrNoProfile
	}
	p.Child = child
	return p, f.childErr
}

type fakeMemory struct {
	facts     map[string][]people.Fact
	seen      map[string]time.Time
	err       error
	forgotten []string
}

func (f *fakeMemory) Facts(person string) []people.Fact { return f.facts[person] }
func (f *fakeMemory) Count(person string) int           { return len(f.facts[person]) }
func (f *fakeMemory) LastSeen(person string) time.Time  { return f.seen[person] }

func (f *fakeMemory) Forget(person, id string) (people.Fact, error) {
	f.forgotten = append(f.forgotten, person+":"+id)
	return people.Fact{}, f.err
}

func (f *fakeMemory) ForgetAll(person string) (int, error) {
	f.forgotten = append(f.forgotten, person+":*")
	return len(f.facts[person]), f.err
}

func newFakeAPI(t *testing.T) (*fakeHub, *fakeVoices, *fakeMemory, http.Handler) {
	t.Helper()
	f := &fakeHub{journal: turnlog.NewMemory()}
	f.store = f.journal
	v := &fakeVoices{list: []people.VoiceSummary{{ID: "p1", Name: "Глаша"}, {ID: "p2", Name: "Федя"}}}
	m := &fakeMemory{
		facts: map[string][]people.Fact{"p1": {{ID: "f1", Text: "любит чай"}}},
		seen:  map[string]time.Time{"p2": time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("MSK", 3*3600))},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return f, v, m, Handler(log, nil, Ports{Read: f, Stations: f, Controls: f, Enroller: f, Voices: v, Memory: m})
}

// The People page: facts are an empty list, not null; when recognised, in UTC; if never, no field.
func TestVoicesPageOnPorts(t *testing.T) {
	_, _, _, h := newFakeAPI(t)
	rec := call(t, h, "GET", "/ui/api/voices", "", nil)
	var page struct {
		Profiles []map[string]json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != 200 || len(page.Profiles) != 2 {
		t.Fatalf("voices: %d %s", rec.Code, rec.Body)
	}
	p1, p2 := page.Profiles[0], page.Profiles[1]
	if !strings.Contains(string(p1["facts"]), `"любит чай"`) {
		t.Fatalf("Glasha's facts: %s", p1["facts"])
	}
	if _, ok := p1["last_seen"]; ok {
		t.Fatalf("Glasha was never recognised: %s", p1["last_seen"])
	}
	if string(p2["facts"]) != "[]" || string(p2["last_seen"]) != `"2026-12-01T07:00:00Z"` {
		t.Fatalf("Fedya: %s %s", p2["facts"], p2["last_seen"])
	}
}

// The "child" flag and forgetting facts: response codes by port errors.
func TestVoiceEditsOnPorts(t *testing.T) {
	_, v, m, h := newFakeAPI(t)
	for _, c := range []struct {
		name, path, body string
		childErr, memErr error
		code             int
	}{
		{"child", "/ui/api/voices/child", `{"id":"p1","child":true}`, nil, nil, 200},
		{"child off by admin", "/ui/api/voices/child", `{"id":"p1","child":false}`, nil, nil, 200},
		{"child of nobody", "/ui/api/voices/child", `{"id":"nope","child":true}`, nil, nil, http.StatusNotFound},
		{"child disk", "/ui/api/voices/child", `{"id":"p1","child":true}`, errors.New("disk"), nil, http.StatusInternalServerError},
		{"memory of nobody", "/ui/api/voices/memory/delete", `{"id":"nope","all":true}`, nil, nil, http.StatusNotFound},
		{"memory without target", "/ui/api/voices/memory/delete", `{"id":"p1"}`, nil, nil, http.StatusBadRequest},
		{"fact", "/ui/api/voices/memory/delete", `{"id":"p1","fact_id":"f1"}`, nil, nil, 200},
		{"no such fact", "/ui/api/voices/memory/delete", `{"id":"p1","fact_id":"f9"}`, nil, people.ErrNoFact, http.StatusNotFound},
		{"all, disk", "/ui/api/voices/memory/delete", `{"id":"p1","all":true}`, nil, errors.New("disk"), http.StatusInternalServerError},
	} {
		v.childErr, m.err = c.childErr, c.memErr
		if rec := call(t, h, "POST", c.path, c.body, nil); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.code)
		}
	}
	if got := strings.Join(m.forgotten, "|"); got != "p1:f1|p1:f9|p1:*" {
		t.Fatalf("forgotten: %s", got)
	}
}

// Turns: parameter checks, an unknown turn, sound only from memory.
func TestTurnsOnPorts(t *testing.T) {
	f, _, _, h := newFakeAPI(t)
	at := time.Now()
	id := turnlog.NewID(at)
	f.journal.Add(turnlog.Turn{ID: id, At: at, DeviceID: "D1", Route: "llm"}, []byte("OggS"))
	for path, code := range map[string]int{
		"/ui/api/turns?limit=0":          http.StatusBadRequest,
		"/ui/api/turns?before=yesterday": http.StatusBadRequest,
		"/ui/api/turns?limit=500":        200,
		"/ui/api/turns/nope":             http.StatusNotFound,
		"/ui/api/turns/nope/audio":       http.StatusNotFound,
		"/ui/api/turns/" + id:            200,
	} {
		if rec := call(t, h, "GET", path, "", nil); rec.Code != code {
			t.Errorf("GET %s: %d, want %d", path, rec.Code, code)
		}
	}
	rec := call(t, h, "GET", "/ui/api/turns/"+id+"/audio", "", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "audio/ogg" || rec.Body.String() != "OggS" {
		t.Fatalf("turn sound: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}
