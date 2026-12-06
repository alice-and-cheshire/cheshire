package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	uidist "github.com/alice-and-cheshire/cheshire/internal/hub/ui"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// newUIHub — two stations in the registry, the first (Кухня) offline, the second connected.
func newUIHub(t *testing.T) (*Hub, *uiRecordingDownlink, http.Handler) {
	t.Helper()
	reg, err := stations.ParseRegistry("OFFLINE:Кухня:kitchen:t;" + testDevice + ":Спальня:bedroom:" + testToken)
	if err != nil {
		t.Fatal(err)
	}
	// Distribution without a bundle; tests put one in themselves (the UI holds the same distribution as the hub).
	h := newTestHubWith(discardLog(), Config{Version: "20261129-1", SpeachesModel: "whisper-x", LLMModel: "claude-haiku-5-5"},
		Deps{Stations: reg, Updates: &fakeUpdates{}})
	down := &uiRecordingDownlink{}
	h.c.attach(&stationSession{st: reg.Get(testDevice), stream: down, fw: "20261120-1", since: time.Now()},
		&stationv1.Hello{Platform: "yandexmini", BootId: "b1", Capabilities: &stationv1.Capabilities{WakeWords: []string{"alisa"}}})
	// Login is off: every request is an admin (roles: TestUIRoles).
	return h, down, auth.Open(h.uiHandler())
}

func uiGet(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func uiPost(t *testing.T, handler http.Handler, path, body string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestUIStatic(t *testing.T) {
	_, _, ui := newUIHub(t)
	for _, path := range []string{"/", "/index.html", "/turns/abc"} {
		rec := uiGet(t, ui, path)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<html") || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("GET %s: %d %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	// a real asset of the web/ build, with a long cache
	if assets, _ := fs.ReadDir(uidist.Dist(), "assets"); len(assets) > 0 {
		rec := uiGet(t, ui, "/assets/"+assets[0].Name())
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if rec := uiGet(t, ui, "/assets/missing.js"); rec.Code != http.StatusNotFound {
		t.Fatalf("no asset: %d", rec.Code)
	}
	if rec := uiGet(t, ui, "/favicon.png"); rec.Code != http.StatusNotFound {
		t.Fatalf("a file with an extension is not SPA: %d", rec.Code)
	}
	if rec := uiGet(t, ui, "/ui/api/nope"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("unknown API: %d", rec.Code)
	}
}

func TestUIOverview(t *testing.T) {
	h, _, ui := newUIHub(t)
	h.c.setVolume(testDevice, 40, true)
	h.c.setStationState(testDevice, stationv1.State_STATE_LISTENING)
	h.upd.(*fakeUpdates).version = "20261129-1"
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{
		WifiRssiDbm: -44, SystemUptime: durationpb.New(time.Hour), Volume: 40, Muted: true, UpdateState: "idle",
		Models: []*stationv1.ModelStatus{{Name: "alisa", Family: "activation", State: stationv1.ModelState_MODEL_STATE_ACTIVE}},
		Audio: &stationv1.AudioStats{StartedAt: timestamppb.Now(), Wakes: map[string]uint64{"alisa": 3},
			CaScores: 2, CaLastScore: 9.7, UltrasoundBandDb: []float32{-30, -41, -50}},
	}, time.Now())
	h.sched.timersMirror.store(testDevice, &stationv1.TimersListed{Timers: []*stationv1.TimerInfo{{Id: "t1", Kind: "timer", Label: "чай", At: timestamppb.Now()}}})
	glasha, _ := h.turn.voices.people.Voices.Add("Глаша", "", [][]float32{print32(0, 1, 0.1)})
	h.turn.voices.people.Owners.Set(testDevice, "t1", people.ScheduleOwner{Person: glasha.ID, Kind: "timer", SetAt: time.Now()})
	sess := h.c.snapshotSession(testDevice)
	sess.OfferDue("20261129-1", time.Now(), time.Minute)

	rec := uiGet(t, ui, "/ui/api/overview")
	var ov uiapi.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Hub.Version != "20261129-1" || ov.Hub.BundleVersion != "20261129-1" || ov.Hub.TurnStore != "memory" || ov.Hub.STTModel != "whisper-x" {
		t.Fatalf("hub: %+v", ov.Hub)
	}
	if len(ov.Stations) != 2 || ov.Stations[0].Name != "Кухня" || ov.Stations[1].Name != "Спальня" {
		t.Fatalf("registry order: %+v", ov.Stations)
	}
	off, on := ov.Stations[0], ov.Stations[1]
	if off.Online || off.ConnectedSince != nil || off.Volume != nil {
		t.Fatalf("offline: %+v", off)
	}
	if !on.Online || on.Platform != "yandexmini" || on.State != "listening" || *on.Volume != 40 || !*on.Muted ||
		!on.Outdated || on.UpdateState != "offered" || len(on.Models) != 1 || on.Models[0].State != "active" ||
		len(on.Timers) != 1 || on.Telemetry == nil || on.Telemetry.Audio.Wakes["alisa"] != 3 || on.LastSeen == nil {
		t.Fatalf("online: %+v", on)
	}
	if a := on.Telemetry.Audio; a.CALastScore != 9.7 || len(a.UltrasoundBandDB) != 3 || on.Timers[0].Owner != "Глаша" {
		t.Fatalf("turn models and owner: %+v %+v", a, on.Timers)
	}
	// Disconnected: volume and state are no longer current.
	h.c.detach(sess, func() {})
	ov = h.overview()
	if st := ov.Stations[1]; st.Online || st.Volume != nil || st.State != "" || st.LastSeen == nil || st.Telemetry == nil {
		t.Fatalf("after the disconnect: %+v", st)
	}
}

func TestUIHistory(t *testing.T) {
	h, _, ui := newUIHub(t)
	now := time.Now()
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{WifiRssiDbm: -50}, now.Add(-2*time.Hour))
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{WifiRssiDbm: -40, Audio: &stationv1.AudioStats{MicRms: 28}}, now)
	var out struct {
		Points []uiapi.HistoryPoint `json:"points"`
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/stations/"+testDevice+"/history?minutes=60").Body.Bytes(), &out)
	if len(out.Points) != 1 || out.Points[0].WifiRSSIDbm != -40 || *out.Points[0].MicRMS != 28 {
		t.Fatalf("hour: %+v", out.Points)
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/stations/"+testDevice+"/history?minutes=1440").Body.Bytes(), &out)
	if len(out.Points) != 2 {
		t.Fatalf("day: %d", len(out.Points))
	}
	if rec := uiGet(t, ui, "/ui/api/stations/"+testDevice+"/history?minutes=0"); rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code)
	}
	if rec := uiGet(t, ui, "/ui/api/stations/NOPE/history"); rec.Code != http.StatusNotFound {
		t.Fatal(rec.Code)
	}
	var r historyRing
	base := time.Now()
	for i := range historyKeep + 10 {
		r.add(uiapi.HistoryPoint{At: base.Add(time.Duration(i) * time.Second)})
	}
	if len(r.points) != historyKeep {
		t.Fatalf("history ring: %d", len(r.points))
	}
}

// A plain form from another site does nothing: JSON only and not cross-site.
func TestUICSRF(t *testing.T) {
	_, down, ui := newUIHub(t)
	if rec := uiPost(t, ui, "/ui/api/stop", `{}`, "Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site: %d", rec.Code)
	}
	rec := uiPost(t, ui, "/ui/api/stop", `{}`, "Content-Type", "application/x-www-form-urlencoded")
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form: %d", rec.Code)
	}
	if down.count(isStopAll) != 0 {
		t.Fatal("the command went out")
	}
	if rec := uiPost(t, ui, "/ui/api/stop", `{}`, "Sec-Fetch-Site", "same-origin", "Content-Type", "application/json; charset=utf-8"); rec.Code != http.StatusOK {
		t.Fatalf("own: %d %s", rec.Code, rec.Body)
	}
	if down.count(isStopAll) != 1 {
		t.Fatal("stop did not go out")
	}
}

func TestUIActions(t *testing.T) {
	h, down, ui := newUIHub(t)
	ok := func(path, body string) {
		t.Helper()
		if rec := uiPost(t, ui, path, body); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("%s %s: %d %s", path, body, rec.Code, rec.Body)
		}
	}
	fail := func(path, body string, code int) {
		t.Helper()
		if rec := uiPost(t, ui, path, body); rec.Code != code || !strings.Contains(rec.Body.String(), "error") {
			t.Fatalf("%s %s: %d, want %d", path, body, rec.Code, code)
		}
	}
	ok("/ui/api/volume", `{"device_id":"`+testDevice+`","level":0}`)
	fail("/ui/api/volume", `{"device_id":"`+testDevice+`","level":101}`, http.StatusBadRequest)
	fail("/ui/api/volume", `{"device_id":"OFFLINE","level":10}`, http.StatusConflict)
	ok("/ui/api/display", `{"device_id":"`+testDevice+`","text":"12°","scroll":true,"duration_ms":3000}`)
	fail("/ui/api/display", `{"device_id":"`+testDevice+`","text":""}`, http.StatusBadRequest)
	ok("/ui/api/listen", `{"device_id":"`+testDevice+`"}`)
	ok("/ui/api/stop", `{"device_id":"`+testDevice+`"}`)
	fail("/ui/api/stop", `{"device_id":"OFFLINE"}`, http.StatusConflict)
	fail("/ui/api/update", `{"device_id":"`+testDevice+`"}`, http.StatusConflict) // no bundle
	h.upd.(*fakeUpdates).version = "20261129-1"
	ok("/ui/api/update", `{"device_id":"`+testDevice+`"}`)
	ok("/ui/api/update", `{"device_id":"`+testDevice+`"}`) // a repeat on request goes at once
	fail("/ui/api/announce", `{"text":""}`, http.StatusBadRequest)
	fail("/ui/api/announce", `{"text":"привет","device_ids":["OFFLINE"]}`, http.StatusConflict)
	fail("/ui/api/volume", `{"bogus":1}`, http.StatusBadRequest)

	vol := down.count(func(c *stationv1.Command) bool { return c.GetVolume() != nil && c.GetVolume().GetLevel() == 0 })
	updates := down.count(func(c *stationv1.Command) bool { return c.GetUpdate() != nil })
	// the second display frame is the drawing end from "stop"
	if vol != 1 || down.count(isListen) != 1 || updates != 2 || down.displays[0].Text != "12°" || !down.displays[0].Scroll {
		t.Fatalf("commands: vol %d listen %d update %d display %d", vol, down.count(isListen), updates, len(down.displays))
	}
}

func TestUITurnsAndLogs(t *testing.T) {
	h, _, ui := newUIHub(t)
	base := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	for i, text := range []string{"какая погода", "включи свет", "который час"} {
		at := base.Add(time.Duration(i) * time.Second)
		h.turn.turns.memory.Add(turnlog.Turn{ID: turnlog.NewID(at), At: at, DeviceID: testDevice, Text: text, Route: "llm", Outcome: "ok",
			Tools: []turnlog.ToolCall{{Name: "home_control"}}}, []byte("OggS"))
	}
	var list struct {
		Turns []turnlog.Summary `json:"turns"`
		Store string            `json:"store"`
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/turns?limit=2").Body.Bytes(), &list)
	if len(list.Turns) != 2 || list.Turns[0].Text != "который час" || list.Store != "memory" || !list.Turns[0].HasAudio ||
		len(list.Turns[0].Tools) != 1 {
		t.Fatalf("list: %+v", list)
	}
	cursor := list.Turns[1].At.Format(time.RFC3339Nano)
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/turns?before="+cursor).Body.Bytes(), &list)
	if len(list.Turns) != 1 || list.Turns[0].Text != "какая погода" {
		t.Fatalf("next page: %+v", list.Turns)
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/turns?q=СВЕТ").Body.Bytes(), &list)
	if len(list.Turns) != 1 {
		t.Fatalf("search: %+v", list.Turns)
	}
	id := list.Turns[0].ID
	var full turnlog.Turn
	if rec := uiGet(t, ui, "/ui/api/turns/"+id); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &full) != nil || full.ID != id {
		t.Fatalf("turn: %d", rec.Code)
	}
	if rec := uiGet(t, ui, "/ui/api/turns/"+id+"/audio"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/ogg" {
		t.Fatalf("audio: %d", rec.Code)
	}
	for _, path := range []string{"/ui/api/turns/nope", "/ui/api/turns/nope/audio"} {
		if rec := uiGet(t, ui, path); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	if rec := uiGet(t, ui, "/ui/api/turns?before=yesterday"); rec.Code != http.StatusBadRequest {
		t.Fatal(rec.Code)
	}

	h.logs.add(uiapi.LogLine{DeviceID: testDevice, Level: "WARN", Text: "a"})
	h.logs.add(uiapi.LogLine{DeviceID: testDevice, Level: "ERROR", Text: "b"})
	var logs struct {
		Lines []uiapi.LogLine `json:"lines"`
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/logs?level=ERROR").Body.Bytes(), &logs)
	if len(logs.Lines) != 1 || logs.Lines[0].Text != "b" {
		t.Fatalf("ERROR logs: %+v", logs)
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/logs?level=WARN&device_id="+testDevice).Body.Bytes(), &logs)
	if len(logs.Lines) != 2 {
		t.Fatalf("WARN+ logs: %+v", logs)
	}
}

// The database did not answer: the list comes from memory, and the response says so.
func TestUITurnsFallBackToMemory(t *testing.T) {
	h, _, ui := newUIHub(t)
	h.setTurnJournal(nil, failingStore{})
	at := time.Now()
	h.turn.turns.memory.Add(turnlog.Turn{ID: turnlog.NewID(at), At: at, DeviceID: testDevice, Route: "llm", Outcome: "ok"}, nil)
	var list struct {
		Turns []turnlog.Summary `json:"turns"`
		Store string            `json:"store"`
	}
	_ = json.Unmarshal(uiGet(t, ui, "/ui/api/turns").Body.Bytes(), &list)
	if len(list.Turns) != 1 || list.Store != "memory" {
		t.Fatalf("fallback: %+v", list)
	}
}

type failingStore struct{}

func (failingStore) List(context.Context, turnlog.Query) ([]turnlog.Turn, error) {
	return nil, context.DeadlineExceeded
}
func (failingStore) Get(context.Context, string) (*turnlog.Turn, error) {
	return nil, context.DeadlineExceeded
}
func (failingStore) Name() string { return "database" }
