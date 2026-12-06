package uiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// fakeHub — UI ports without a hub: what came in and what to answer.
type fakeHub struct {
	history  []HistoryPoint
	store    turnlog.Store
	journal  *turnlog.Memory
	logs     []LogLine
	logsArgs []any
	sent     []*stationv1.Downlink
	err      error // the actions' answer
	calls    []string
}

func (f *fakeHub) Overview() Overview {
	return Overview{Stations: []Station{{DeviceID: "D1", Name: "Кухня", Timers: []Timer{}, Ringing: []Ringing{}}}}
}

func (f *fakeHub) History(id string) ([]HistoryPoint, bool) { return f.history, id == "D1" }

func (f *fakeHub) Turns() (turnlog.Store, TurnMemory) { return f.store, f.journal }

func (f *fakeHub) Logs(limit int, deviceID string, minError bool) []LogLine {
	f.logsArgs = []any{limit, deviceID, minError}
	return f.logs
}

func (f *fakeHub) Voices() VoiceSettings {
	return VoiceSettings{Enrollments: []Enrollment{}, Threshold: 0.6, Margin: 0.05, SamplesNeeded: 3, ChildByVoice: true}
}

func (f *fakeHub) Announce(_ context.Context, ids []string, a Announcement) ([]string, error) {
	f.calls = append(f.calls, "announce:"+a.Text+":"+strings.Join(ids, ","))
	return []string{"Кухня"}, f.err
}

func (f *fakeHub) Send(id string, dn *stationv1.Downlink) error {
	f.sent = append(f.sent, dn)
	return f.err
}

func (f *fakeHub) Listen(id string) error { f.calls = append(f.calls, "listen:"+id); return f.err }
func (f *fakeHub) Stop(id string) error   { f.calls = append(f.calls, "stop:"+id); return f.err }

func (f *fakeHub) OfferUpdate(_ context.Context, id string) error {
	f.calls = append(f.calls, "update:"+id)
	return f.err
}

func (f *fakeHub) AlarmControl(_ context.Context, id, timer string, a stationv1.AlarmAction, snooze time.Duration, source string) error {
	f.calls = append(f.calls, "alarm:"+id+":"+a.String()+":"+snooze.String()+":"+source)
	return f.err
}

func (f *fakeHub) SetDND(_ context.Context, id string, on bool, source string) error {
	f.calls = append(f.calls, "dnd:"+id)
	return f.err
}

func (f *fakeHub) SleepTimer(_ context.Context, id string, after time.Duration) error {
	f.calls = append(f.calls, "sleep:"+id+":"+after.String())
	return f.err
}

func (f *fakeHub) Noise(_ context.Context, id, color string) error {
	f.calls = append(f.calls, "noise:"+id+":"+color)
	return f.err
}

func (f *fakeHub) StartEnrollment(_ context.Context, id, name string, rewrite bool) error {
	f.calls = append(f.calls, "enroll:"+id+":"+name)
	return f.err
}

func (f *fakeHub) CancelEnrollment(id string) bool { return id == "D1" }

func (f *fakeHub) ForgetPerson(_ context.Context, id, source string) error {
	f.calls = append(f.calls, "forget:"+id)
	return f.err
}

func newAPI(t *testing.T) (*fakeHub, *people.People, http.Handler) {
	t.Helper()
	f := &fakeHub{journal: turnlog.NewMemory()}
	f.store = f.journal
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ppl := people.New(people.Backends{}, log)
	h := Handler(log, nil, Ports{Read: f, Stations: f, Controls: f, Enroller: f, Voices: ppl.Voices, Memory: ppl.Memory})
	return f, ppl, h
}

func call(t *testing.T, h http.Handler, method, path, body string, u *auth.User) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if u == nil {
		u = &auth.User{ID: "admin", Role: auth.RoleAdmin}
	}
	req = req.WithContext(auth.WithUser(req.Context(), *u))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestReadEndpoints(t *testing.T) {
	f, _, h := newAPI(t)
	now := time.Now()
	f.history = []HistoryPoint{{At: now.Add(-2 * time.Hour)}, {At: now.Add(-time.Minute)}}
	f.logs = []LogLine{{Text: "b", Level: "ERROR"}}

	if rec := call(t, h, "GET", "/ui/api/overview", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"Кухня"`) {
		t.Fatalf("overview: %d %s", rec.Code, rec.Body)
	}
	var hist struct {
		Points []HistoryPoint `json:"points"`
	}
	_ = json.Unmarshal(call(t, h, "GET", "/ui/api/stations/D1/history", "", nil).Body.Bytes(), &hist)
	if len(hist.Points) != 1 {
		t.Fatalf("an hour of history: %+v", hist.Points)
	}
	_ = json.Unmarshal(call(t, h, "GET", "/ui/api/stations/D1/history?minutes=1440", "", nil).Body.Bytes(), &hist)
	if len(hist.Points) != 2 {
		t.Fatalf("a day of history: %+v", hist.Points)
	}
	if rec := call(t, h, "GET", "/ui/api/stations/NOPE/history?minutes=0", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("no station before a bad parameter: %d", rec.Code)
	}
	if rec := call(t, h, "GET", "/ui/api/logs?level=error&limit=5000&device_id=D1", "", nil); rec.Code != 200 ||
		f.logsArgs[0] != LogsKeep || f.logsArgs[1] != "D1" || f.logsArgs[2] != true {
		t.Fatalf("logs: %d %v", rec.Code, f.logsArgs)
	}
	member := &auth.User{ID: "u", Role: auth.RoleMember}
	for _, path := range []string{"/ui/api/turns", "/ui/api/logs"} {
		if rec := call(t, h, "GET", path, "", member); rec.Code != http.StatusForbidden {
			t.Fatalf("%s by a member: %d", path, rec.Code)
		}
	}
}

// The database did not answer: turns from memory, and the response names it.
func TestTurnsFallBack(t *testing.T) {
	f, _, h := newAPI(t)
	f.store = brokenStore{}
	at := time.Now()
	f.journal.Add(turnlog.Turn{ID: turnlog.NewID(at), At: at, DeviceID: "D1", Route: "llm"}, []byte("OggS"))
	var list struct {
		Turns []turnlog.Summary `json:"turns"`
		Store string            `json:"store"`
	}
	_ = json.Unmarshal(call(t, h, "GET", "/ui/api/turns", "", nil).Body.Bytes(), &list)
	if len(list.Turns) != 1 || list.Store != "memory" || !list.Turns[0].HasAudio {
		t.Fatalf("fallback: %+v", list)
	}
	if rec := call(t, h, "GET", "/ui/api/turns/"+list.Turns[0].ID, "", nil); rec.Code != 200 {
		t.Fatalf("turn from memory: %d", rec.Code)
	}
}

type brokenStore struct{}

func (brokenStore) List(context.Context, turnlog.Query) ([]turnlog.Turn, error) {
	return nil, context.DeadlineExceeded
}
func (brokenStore) Get(context.Context, string) (*turnlog.Turn, error) {
	return nil, context.DeadlineExceeded
}
func (brokenStore) Name() string { return "database" }

// A port error gives its text; the code is the handler's unless the port set its own.
func TestActionErrors(t *testing.T) {
	f, _, h := newAPI(t)
	ok := func(path, body string) {
		t.Helper()
		if rec := call(t, h, "POST", path, body, nil); rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	ok("/ui/api/announce", `{"text":" привет ","device_ids":["D1"]}`)
	ok("/ui/api/listen", `{"device_id":"D1"}`)
	ok("/ui/api/alarm", `{"device_id":"D1","action":"snooze","minutes":5}`)
	ok("/ui/api/sleep", `{"device_id":"D1","minutes":0}`)
	ok("/ui/api/noise", `{"device_id":"D1","color":""}`)
	want := []string{"announce:привет:D1", "listen:D1", "alarm:D1:ALARM_ACTION_SNOOZE:5m0s:ui", "sleep:D1:0s", "noise:D1:"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls: %v", f.calls)
	}

	cases := []struct {
		path, body string
		err        error
		code       int
	}{
		{"/ui/api/announce", `{"text":"x"}`, errors.New("no sound"), http.StatusBadGateway},
		{"/ui/api/announce", `{"text":"x"}`, WithStatus(http.StatusConflict, errors.New("dnd")), http.StatusConflict},
		{"/ui/api/volume", `{"device_id":"D1","level":5}`, errors.New("not connected"), http.StatusConflict},
		{"/ui/api/dnd", `{"device_id":"D1","on":true}`, errors.New("no station"), http.StatusNotFound},
		{"/ui/api/noise", `{"device_id":"D1","color":"green"}`, WithStatus(http.StatusBadRequest, errors.New("colour")), http.StatusBadRequest},
		{"/ui/api/voices/enroll", `{"device_id":"D1","name":"Федя"}`, WithStatus(http.StatusBadRequest, errors.New("name")), http.StatusBadRequest},
		{"/ui/api/voices/delete", `{"id":"x"}`, people.ErrNoProfile, http.StatusNotFound},
		{"/ui/api/voices/delete", `{"id":"x"}`, errors.New("disk"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		f.err = c.err
		rec := call(t, h, "POST", c.path, c.body, nil)
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != c.code || body.Error != c.err.Error() {
			t.Errorf("%s %s: %d %q, want %d %q", c.path, c.body, rec.Code, body.Error, c.code, c.err)
		}
	}
	f.err = nil
	if rec := call(t, h, "POST", "/ui/api/voices/cancel", `{"device_id":"NOPE"}`, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cancel without a recording: %d", rec.Code)
	}
}

// A member sees and edits only their own person; they can record only their own voice.
func TestVoicesForMember(t *testing.T) {
	f, ppl, h := newAPI(t)
	glasha, err := ppl.Voices.Add("Глаша", "", [][]float32{basis(0)})
	if err != nil {
		t.Fatal(err)
	}
	fedya, _ := ppl.Voices.Add("Федя", "", [][]float32{basis(1)})
	if _, err := ppl.Memory.Add(glasha.ID, "любит чай"); err != nil {
		t.Fatal(err)
	}
	member := &auth.User{ID: "u", Role: auth.RoleMember, PersonID: glasha.ID}
	var page struct {
		Profiles []struct {
			ID    string        `json:"id"`
			Facts []people.Fact `json:"facts"`
		} `json:"profiles"`
		SamplesNeeded int  `json:"samples_needed"`
		ChildByVoice  bool `json:"child_by_voice"`
	}
	_ = json.Unmarshal(call(t, h, "GET", "/ui/api/voices", "", member).Body.Bytes(), &page)
	if len(page.Profiles) != 1 || page.Profiles[0].ID != glasha.ID || len(page.Profiles[0].Facts) != 1 ||
		page.SamplesNeeded != 3 || !page.ChildByVoice {
		t.Fatalf("member's page: %+v", page)
	}
	if rec := call(t, h, "POST", "/ui/api/voices/delete", `{"id":"`+fedya.ID+`"}`, member); rec.Code != http.StatusForbidden {
		t.Fatalf("someone else's profile: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/ui/api/voices/enroll", `{"device_id":"D1","name":"Федя"}`, member); rec.Code != http.StatusForbidden {
		t.Fatalf("someone else's name: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/ui/api/voices/enroll", `{"device_id":"D1"}`, member); rec.Code != 200 ||
		f.calls[len(f.calls)-1] != "enroll:D1:Глаша" {
		t.Fatalf("own voice: %d %v", rec.Code, f.calls)
	}
	if rec := call(t, h, "POST", "/ui/api/voices/child", `{"id":"`+glasha.ID+`","child":false}`, member); rec.Code != http.StatusForbidden {
		t.Fatalf("the admin takes child mode off: %d", rec.Code)
	}
	if rec := call(t, h, "POST", "/ui/api/voices/memory/delete", `{"id":"`+glasha.ID+`","all":true}`, member); rec.Code != 200 ||
		ppl.Memory.Count(glasha.ID) != 0 {
		t.Fatalf("forget everything: %d", rec.Code)
	}
}

// basis — a voice fingerprint: a unit vector along axis i.
func basis(i int) []float32 {
	v := make([]float32, 32)
	v[i] = 1
	return v
}

func TestStatic(t *testing.T) {
	_, _, h := newAPI(t)
	for path, want := range map[string]int{"/": 200, "/turns/abc": 200, "/assets/missing.js": 404, "/favicon.png": 404, "/ui/api/nope": 404} {
		if rec := call(t, h, "GET", path, "", nil); rec.Code != want {
			t.Errorf("GET %s: %d, want %d", path, rec.Code, want)
		}
	}
	if rec := call(t, h, "POST", "/", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST of a static file: %d", rec.Code)
	}
}

func TestTelemetryOf(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	v := TelemetryOf(at, &stationv1.Telemetry{WifiRssiDbm: -50,
		Processes: []*stationv1.ProcessStats{{Name: "cheshired", Threads: 3}},
		Audio:     &stationv1.AudioStats{MicRms: 12, Wakes: map[string]uint64{"alisa": 1}}})
	if !v.At.Equal(at) || v.At.Location() != time.UTC || v.WifiRSSIDbm != -50 || len(v.Processes) != 1 ||
		v.SystemUptimeSeconds != nil || v.Audio == nil || v.Audio.MicRMS != 12 || v.Audio.Faults == nil || v.Audio.StartedAt != nil {
		t.Fatalf("snapshot: %+v %+v", v, v.Audio)
	}
	if v := TelemetryOf(at, &stationv1.Telemetry{}); v.Audio != nil {
		t.Fatalf("without sound: %+v", v.Audio)
	}
	var row Station
	row.SetReport(at, &stationv1.Telemetry{UpdateState: "idle",
		Models: []*stationv1.ModelStatus{{Name: "alisa", Family: "activation", State: stationv1.ModelState_MODEL_STATE_ACTIVE}}})
	if row.Telemetry == nil || row.UpdateState != "idle" || len(row.Models) != 1 || row.Models[0].State == "" {
		t.Fatalf("overview row: %+v", row)
	}
	p := NewHistoryPoint(at, &stationv1.Telemetry{IlluminanceLux: 3, Audio: &stationv1.AudioStats{Xruns: 2}})
	if p.IlluminanceLux == nil || *p.Xruns != 2 || p.MicRMS == nil || p.At.Location() != time.UTC {
		t.Fatalf("history point: %+v", p)
	}
	if p := NewHistoryPoint(at, &stationv1.Telemetry{}); p.IlluminanceLux != nil || p.MicRMS != nil {
		t.Fatalf("without sound and light: %+v", p)
	}
	if StateName(stationv1.State_STATE_SPEAKING) != "speaking" || StateName(stationv1.State(99)) != "" {
		t.Fatal("state")
	}
}

// fakeMusic — music in the overview.
type fakeMusic struct{}

func (fakeMusic) Spotify() Spotify {
	return Spotify{Configured: true, Accounts: 2, Streams: []SpotifyStream{{DeviceID: "D1", Running: true}}}
}

// The overview takes music from music itself; without music, «не настроена» with an empty list of bundles.
func TestOverviewMusic(t *testing.T) {
	_, _, h := newAPI(t)
	if rec := call(t, h, "GET", "/ui/api/overview", "", nil); !strings.Contains(rec.Body.String(),
		`"spotify":{"configured":false,"linked":false,"accounts":0,"streams":[]}`) {
		t.Fatalf("without music: %s", rec.Body)
	}
	f := &fakeHub{journal: turnlog.NewMemory()}
	f.store = f.journal
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ppl := people.New(people.Backends{}, log)
	h = Handler(log, nil, Ports{Read: f, Stations: f, Controls: f, Enroller: f, Voices: ppl.Voices, Memory: ppl.Memory, Music: fakeMusic{}})
	if rec := call(t, h, "GET", "/ui/api/overview", "", nil); !strings.Contains(rec.Body.String(),
		`"spotify":{"configured":true,"linked":false,"accounts":2,"streams":[{"device_id":"D1","running":true`) {
		t.Fatalf("with music: %s", rec.Body)
	}
}
