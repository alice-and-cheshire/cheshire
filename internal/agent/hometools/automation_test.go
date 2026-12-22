package hometools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/gorilla/websocket"
)

// fakeHA is HA's config API, states and validate_config: what automations.yaml and scripts.yaml hold
// shows up as automation.* (attributes.id) and script.<key> entities.
type fakeHA struct {
	mu       sync.Mutex
	entities []string
	stored   map[string]map[string]any // kind/id
	validate string                    // "ok", "invalid" or "" (no WebSocket)
	hidden   bool                      // saved items do not show up in states
}

func (f *fakeHA) states() []map[string]any {
	var out []map[string]any
	for _, id := range f.entities {
		out = append(out, map[string]any{"entity_id": id, "state": "on", "attributes": map[string]any{}})
	}
	if f.hidden {
		return out
	}
	for key, cfg := range f.stored {
		kind, id, _ := strings.Cut(key, "/")
		e := map[string]any{"entity_id": "script." + id, "state": "off", "attributes": map[string]any{"friendly_name": cfg["alias"]}}
		if kind == "automation" {
			e = map[string]any{"entity_id": "automation.a_" + id, "state": "on", "attributes": map[string]any{"id": id, "friendly_name": cfg["alias"]}}
		}
		out = append(out, e)
	}
	return out
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/websocket":
		f.serveWS(w, r)
	case r.URL.Path == "/api/states":
		_ = json.NewEncoder(w).Encode(f.states())
	case strings.HasPrefix(r.URL.Path, "/api/config/"):
		rest := strings.TrimPrefix(r.URL.Path, "/api/config/")
		kind, id, _ := strings.Cut(rest, "/config/")
		key := kind + "/" + id
		switch r.Method {
		case http.MethodGet:
			if cfg, ok := f.stored[key]; ok {
				_ = json.NewEncoder(w).Encode(cfg)
				return
			}
			http.Error(w, `{"message":"Resource not found"}`, http.StatusNotFound)
		case http.MethodPost:
			var cfg map[string]any
			_ = json.NewDecoder(r.Body).Decode(&cfg)
			f.stored[key] = cfg
			_, _ = w.Write([]byte(`{"result":"ok"}`))
		case http.MethodDelete:
			delete(f.stored, key)
			_, _ = w.Write([]byte(`{"result":"ok"}`))
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeHA) serveWS(w http.ResponseWriter, r *http.Request) {
	if f.validate == "" {
		http.NotFound(w, r)
		return
	}
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
	var msg map[string]any
	_ = conn.ReadJSON(&msg)
	_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
	if conn.ReadJSON(&msg) != nil {
		return
	}
	valid := map[string]any{"valid": f.validate == "ok", "error": "Unknown action 'light.blink'"}
	_ = conn.WriteJSON(map[string]any{"id": msg["id"], "type": "result", "success": true,
		"result": map[string]any{"triggers": map[string]any{"valid": true}, "actions": valid}})
}

// turnOf is who speaks in the test turns.
type turnOf struct {
	station, person string
	child           bool
}

func newAutomations(t *testing.T, f *fakeHA, who *turnOf, profiles bool) *Automations {
	t.Helper()
	if f.stored == nil {
		f.stored = map[string]map[string]any{}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &Automations{
		Home:     &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()},
		Enabled:  func() bool { return true },
		Turn:     func(context.Context) (string, string, bool) { return who.station, who.person, who.child },
		Profiles: func() bool { return profiles },
		Known:    known("light.bedroom", "switch.tv", "lock.front"),
	}
}

const eveningLight = `{"alias":"Вечерний свет","triggers":[{"trigger":"time","at":"19:00:00"}],` +
	`"actions":[{"action":"light.turn_on","target":{"entity_id":"light.bedroom"}}]}`

// Issue #9: draft, «Сохранить?», then save in the next turn; the item carries the prefix and the mark.
func TestAutomationDraftThenSave(t *testing.T) {
	f := &fakeHA{entities: []string{"light.bedroom", "switch.tv"}, validate: "ok"}
	who := &turnOf{station: "STATION-1", person: "p1"}
	a := newAutomations(t, f, who, true)
	ctx := context.Background()

	res := a.run(ctx, "turn-1", automationArgs{Action: "draft", Config: eveningLight})
	if !res.Ok || !strings.HasPrefix(res.ID, automationPrefix) || !strings.Contains(res.Ask, "Сохранить?") {
		t.Fatalf("draft: %+v", res)
	}
	if len(f.stored) != 0 {
		t.Fatal("a draft must not be saved")
	}
	if res := a.run(ctx, "turn-1", automationArgs{Action: "save"}); res.Ok || !strings.Contains(res.Error, "Сохранить?") {
		t.Fatalf("saved in the same turn, before the person said yes: %+v", res)
	}
	saved := a.run(ctx, "turn-2", automationArgs{Action: "save"})
	if !saved.Ok || saved.Note != "" || !strings.Contains(saved.Done, "Вечерний свет") {
		t.Fatalf("save: %+v", saved)
	}
	cfg := f.stored["automation/"+res.ID]
	if cfg == nil || cfg["description"] != automationMark {
		t.Fatalf("stored: %v", f.stored)
	}
	if again := a.run(ctx, "turn-3", automationArgs{Action: "save"}); again.Ok {
		t.Fatal("a draft is saved once")
	}

	list := a.run(ctx, "turn-4", automationArgs{Action: "list"})
	if !list.Ok || len(list.Items) != 1 || list.Items[0].ID != res.ID || list.Items[0].Name != "Вечерний свет" {
		t.Fatalf("list: %+v", list)
	}

	// Editing an own one keeps its id; the description keeps one mark.
	edit := a.run(ctx, "turn-5", automationArgs{Action: "draft", ID: res.ID,
		Config: strings.Replace(eveningLight, `"alias"`, `"description":"`+automationMark+`. вечером","alias"`, 1)})
	if !edit.Ok || edit.ID != res.ID {
		t.Fatalf("edit: %+v", edit)
	}
	if s := a.run(ctx, "turn-6", automationArgs{Action: "save"}); !s.Ok || f.stored["automation/"+res.ID]["description"] != automationMark+". вечером" {
		t.Fatalf("edit save: %+v %v", s, f.stored)
	}

	// Deleting: «Удалить?», then save.
	del := a.run(ctx, "turn-7", automationArgs{Action: "delete", ID: res.ID})
	if !del.Ok || !strings.Contains(del.Ask, "Удалить?") || len(f.stored) != 1 {
		t.Fatalf("delete draft: %+v", del)
	}
	if s := a.run(ctx, "turn-8", automationArgs{Action: "save"}); !s.Ok || len(f.stored) != 0 {
		t.Fatalf("delete: %+v %v", s, f.stored)
	}
	if list := a.run(ctx, "turn-9", automationArgs{Action: "list"}); !list.Ok || len(list.Items) != 0 || list.Note == "" {
		t.Fatalf("empty list: %+v", list)
	}
}

// A script is a sequence under a slug key; HA without validate_config leaves the check to the save.
func TestAutomationScript(t *testing.T) {
	f := &fakeHA{entities: []string{"light.bedroom", "switch.tv"}}
	a := newAutomations(t, f, &turnOf{person: "p1"}, false)
	ctx := context.Background()
	if res := a.run(ctx, "t1", automationArgs{Action: "draft", Kind: "script", Config: eveningLight}); res.Ok {
		t.Fatalf("a script without sequence: %+v", res)
	}
	cfg := `{"alias":"Кино","sequence":[{"action":"light.turn_off","target":{"entity_id":["light.bedroom"]}},` +
		`{"action":"switch.turn_on","data":{"entity_id":"switch.tv"}}]}`
	res := a.run(ctx, "t2", automationArgs{Action: "draft", Kind: "script", Config: cfg})
	if !res.Ok {
		t.Fatalf("draft: %+v", res)
	}
	if s := a.run(ctx, "t3", automationArgs{Action: "save"}); !s.Ok || s.Note != "" || f.stored["script/"+res.ID] == nil {
		t.Fatalf("save: %+v %v", s, f.stored)
	}
	if del := a.run(ctx, "t4", automationArgs{Action: "delete", ID: res.ID}); !del.Ok {
		t.Fatalf("a script is found for deletion too: %+v", del)
	}
}

// Who may: not a child; not an unknown voice where there are voice profiles; locks only for a recognised adult.
func TestAutomationWhoMay(t *testing.T) {
	f := &fakeHA{entities: []string{"light.bedroom", "lock.front"}, validate: "ok"}
	who := &turnOf{person: "p1", child: true}
	a := newAutomations(t, f, who, true)
	ctx := context.Background()
	if res := a.run(ctx, "t", automationArgs{Action: "list"}); res.Ok || !strings.Contains(res.Error, "Детский режим") {
		t.Fatalf("child: %+v", res)
	}
	who.child, who.person = false, ""
	if res := a.run(ctx, "t", automationArgs{Action: "draft", Config: eveningLight}); res.Ok || !strings.Contains(res.Error, "Голос не узнан") {
		t.Fatalf("unknown voice: %+v", res)
	}

	lock := `{"alias":"Закрыть на ночь","triggers":[{"trigger":"time","at":"23:00:00"}],"actions":[{"action":"lock.lock","target":{"entity_id":"lock.front"}}]}`
	b := newAutomations(t, f, who, false) // no profiles: an unknown voice may write, but not about locks
	if res := b.run(ctx, "t", automationArgs{Action: "draft", Config: eveningLight}); !res.Ok {
		t.Fatalf("no profiles, lights: %+v", res)
	}
	if res := b.run(ctx, "t", automationArgs{Action: "draft", Config: lock}); res.Ok || !strings.Contains(res.Error, "узнанный") {
		t.Fatalf("lock from an unknown voice: %+v", res)
	}
	who.person = "p1"
	if res := b.run(ctx, "t", automationArgs{Action: "draft", Config: lock}); !res.Ok {
		t.Fatalf("lock from a recognised adult: %+v", res)
	}
	// Another person cannot confirm someone else's draft.
	who.person = "p2"
	if res := b.run(ctx, "t2", automationArgs{Action: "save"}); res.Ok || !strings.Contains(res.Error, "другой человек") {
		t.Fatalf("someone else's yes: %+v", res)
	}
}

// What a draft must pass before the question.
func TestAutomationChecks(t *testing.T) {
	f := &fakeHA{entities: []string{"light.bedroom", "light.hidden", "binary_sensor.door_hall"}, validate: "invalid"}
	a := newAutomations(t, f, &turnOf{person: "p1"}, false)
	ctx := context.Background()
	for cfg, want := range map[string]string{
		`[]`:              "JSON-объектом",
		`{"triggers":[]}`: "alias",
		`{"alias":"x"}`:   "triggers и actions",
		eveningLight:      "Unknown action",
		strings.ReplaceAll(eveningLight, "light.bedroom", "light.hidden"):                               "нет в списке устройств",
		strings.ReplaceAll(eveningLight, `"target":{"entity_id":"light.bedroom"}`, `"device_id":"abc"`): "device_id",
		`{"alias":"x","triggers":[{"trigger":"state","entity_id":"sensor.nope"}],"actions":[]}`:         "нет в Home Assistant",
	} {
		if res := a.run(ctx, "t", automationArgs{Action: "draft", Config: cfg}); res.Ok || !strings.Contains(res.Error, want) {
			t.Errorf("%s: %+v, want %q", cfg, res, want)
		}
	}
	if res := a.run(ctx, "t", automationArgs{Action: "draft", Kind: "scene", Config: eveningLight}); res.Ok {
		t.Error("only automations and scripts")
	}
	if res := a.run(ctx, "t", automationArgs{Action: "rename"}); res.Ok {
		t.Error("unknown action")
	}

	// Others' items are neither replaced nor deleted.
	f.stored["automation/1700000000000"] = map[string]any{"alias": "Чужая"}
	f.stored["automation/cheshire_foreign"] = map[string]any{"alias": "Похожая", "description": "руками"}
	for _, id := range []string{"1700000000000", "cheshire_foreign", "cheshire_none"} {
		if res := a.run(ctx, "t", automationArgs{Action: "delete", ID: id}); res.Ok {
			t.Errorf("delete %s: %+v", id, res)
		}
		if res := a.run(ctx, "t", automationArgs{Action: "draft", ID: id, Config: eveningLight}); res.Ok {
			t.Errorf("replace %s: %+v", id, res)
		}
	}
	if list := a.run(ctx, "t", automationArgs{Action: "list"}); len(list.Items) != 1 || list.Items[0].ID != "cheshire_foreign" {
		t.Fatalf("list goes by the id prefix: %+v", list)
	}
}

// A draft waits five minutes; nothing to save without one; HA not showing the item is said aloud.
func TestAutomationPendingExpires(t *testing.T) {
	f := &fakeHA{entities: []string{"light.bedroom"}, validate: "ok", hidden: true}
	a := newAutomations(t, f, &turnOf{person: "p1"}, false)
	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	ctx := context.Background()
	if res := a.run(ctx, "t0", automationArgs{Action: "save"}); res.Ok {
		t.Fatal("nothing to save")
	}
	if res := a.run(ctx, "t1", automationArgs{Action: "draft", Config: eveningLight}); !res.Ok {
		t.Fatalf("draft: %+v", res)
	}
	now = now.Add(draftTTL + time.Second)
	if res := a.run(ctx, "t2", automationArgs{Action: "save"}); res.Ok || !strings.Contains(res.Error, "устарел") {
		t.Fatalf("an old draft: %+v", res)
	}
	if res := a.run(ctx, "t3", automationArgs{Action: "draft", Config: eveningLight}); !res.Ok {
		t.Fatalf("draft: %+v", res)
	}
	if testing.Short() {
		return
	}
	if res := a.run(ctx, "t4", automationArgs{Action: "save"}); !res.Ok || res.Note == "" {
		t.Fatalf("an item HA does not show: %+v", res)
	}
}

// Off in the settings: the model does not see the tool, and a call still refuses.
func TestAutomationToolset(t *testing.T) {
	on := false
	a := &Automations{Home: &hass.Client{URL: "http://ha.example.lan", Token: "t"}, Enabled: func() bool { return on }}
	ts, err := a.Toolset()
	if err != nil {
		t.Fatal(err)
	}
	if tools, _ := ts.Tools(nil); len(tools) != 0 || ts.Name() == "" {
		t.Fatalf("off, yet offered: %v", tools)
	}
	on = true
	if tools, _ := ts.Tools(nil); len(tools) != 1 || tools[0].Name() != automationToolName {
		t.Fatalf("on: %v", tools)
	}
	on = false
	if res := a.run(context.Background(), "t", automationArgs{Action: "list"}); res.Ok || res.Error == "" {
		t.Fatalf("a call while off: %+v", res)
	}
	if !SecurityCall(automationToolName, map[string]any{"config": `{"actions":[{"action":"lock.unlock"}]}`}, "") {
		t.Error("the child guard must see locks in a draft")
	}
}
