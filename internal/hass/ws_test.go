// ws_test.go tests HA's WebSocket: aliases and registries against a scripted
// fake server (auth_required → auth_ok → result) that behaves like a real HA.
package hass

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestSetEntityAliases(t *testing.T) {
	var gotAuth, gotUpdate map[string]any
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
			t.Errorf("path %q, want /api/websocket", r.URL.Path)
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		if err := conn.ReadJSON(&gotAuth); err != nil {
			t.Errorf("auth read: %v", err)
			return
		}
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		if err := conn.ReadJSON(&gotUpdate); err != nil {
			t.Errorf("update read: %v", err)
			return
		}
		_ = conn.WriteJSON(map[string]any{"id": 1, "type": "result", "success": true})
	}))
	defer srv.Close()

	h := &Client{
		URL:   "http://" + strings.TrimPrefix(srv.URL, "http://"),
		Token: "tok", HTTP: srv.Client(),
	}
	if err := h.SetEntityAliases(context.Background(), "light.lamp", []string{"ночник"}); err != nil {
		t.Fatalf("SetEntityAliases: %v", err)
	}
	if gotAuth["access_token"] != "tok" {
		t.Errorf("token not sent: %v", gotAuth)
	}
	if gotUpdate["type"] != "config/entity_registry/update" {
		t.Errorf("command type: %v", gotUpdate["type"])
	}
	if gotUpdate["entity_id"] != "light.lamp" {
		t.Errorf("entity_id: %v", gotUpdate["entity_id"])
	}
	// null first: the entity's own name must keep working
	aliases, _ := gotUpdate["aliases"].([]any)
	if len(aliases) != 2 || aliases[0] != nil || aliases[1] != "ночник" {
		t.Errorf("aliases: %v", aliases)
	}
}

// An HA that does not know null in aliases rejects the schema: a second request without it.
func TestSetEntityAliasesOldHA(t *testing.T) {
	up := websocket.Upgrader{}
	var updates [][]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _ := up.Upgrade(w, r, nil)
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]string
		_ = conn.ReadJSON(&auth)
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var upd map[string]any
			if err := conn.ReadJSON(&upd); err != nil {
				return
			}
			list, _ := upd["aliases"].([]any)
			updates = append(updates, list)
			if len(list) > 0 && list[0] == nil {
				_ = conn.WriteJSON(map[string]any{
					"id": upd["id"], "type": "result", "success": false,
					"error": map[string]string{"code": "invalid_format", "message": "expected str"},
				})
				continue
			}
			_ = conn.WriteJSON(map[string]any{"id": upd["id"], "type": "result", "success": true})
		}
	}))
	defer srv.Close()

	h := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}
	if err := h.SetEntityAliases(context.Background(), "light.lamp", []string{"ночник"}); err != nil {
		t.Fatalf("SetEntityAliases: %v", err)
	}
	if len(updates) != 2 || len(updates[1]) != 1 || updates[1][0] != "ночник" {
		t.Fatalf("requests: %v", updates)
	}
}

func TestSetEntityAliasesRejected(t *testing.T) {
	// HA refuses (for example, no such entity): the error reaches the tool call
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _ := up.Upgrade(w, r, nil)
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]string
		_ = conn.ReadJSON(&auth)
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		var upd map[string]any
		_ = conn.ReadJSON(&upd)
		_ = conn.WriteJSON(map[string]any{
			"id": 1, "type": "result", "success": false,
			"error": map[string]string{"code": "invalid_entity_id", "message": "Entity not found"},
		})
	}))
	defer srv.Close()

	h := &Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()}
	err := h.SetEntityAliases(context.Background(), "light.нет", []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want an HA error, got %v", err)
	}
}

// fakeHA is a scripted HA WS server: auth + three registry lists.
type fakeHA struct {
	srv     *httptest.Server
	auth    string
	gotType map[int]string
}

func newFakeHA(t *testing.T, entities, devices, areas string) *fakeHA {
	t.Helper()
	f := &fakeHA{gotType: map[int]string{}}
	up := websocket.Upgrader{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/states", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"entity_id":"light.floor_lamp","state":"on",
			"attributes":{"friendly_name":"Торшер"}}]`))
	})
	mux.HandleFunc("/api/websocket", func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]string
		if err := conn.ReadJSON(&auth); err != nil {
			return
		}
		f.auth = auth["access_token"]
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var rawReq json.RawMessage
			var req struct {
				ID   int    `json:"id"`
				Type string `json:"type"`
			}
			if err := conn.ReadJSON(&rawReq); err != nil {
				return
			}
			_ = json.Unmarshal(rawReq, &req)
			f.gotType[req.ID] = req.Type
			var result string
			switch req.Type {
			case "config/entity_registry/list":
				result = entities
			case "config/device_registry/list":
				result = devices
			case "config/area_registry/list":
				result = areas
			case "config/entity_registry/get":
				// aliases as in HA 2026.x: only in get, not in list
				var q struct {
					EntityID string `json:"entity_id"`
				}
				_ = json.Unmarshal(rawReq, &q)
				result = `{"entity_id":"` + q.EntityID + `","aliases":[null,"ночник","лампа"]}`
			case "homeassistant/expose_entity/list":
				result = `{"exposed_entities":{"light.floor_lamp":{"conversation":true},"light.hidden":{}}}`
			default:
				_ = conn.WriteJSON(map[string]any{"id": req.ID, "type": "result", "success": false})
				continue
			}
			_ = conn.WriteJSON(map[string]any{
				"id": req.ID, "type": "result", "success": true,
				"result": json.RawMessage(result),
			})
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// Registries over WS: the entity's area is empty → taken from the device
// (HA 2026.x), the entity's aliases are read.
func TestDevicesRegistryViaWS(t *testing.T) {
	f := newFakeHA(t,
		`[{"entity_id":"light.floor_lamp","device_id":"dev1","area_id":null}]`,
		`[{"id":"dev1","area_id":"bedroom"}]`,
		`[{"area_id":"bedroom","name":"bedroom","aliases":["Спальня"]}]`)
	h := &Client{URL: f.srv.URL, Token: "tok", HTTP: f.srv.Client()}

	devs, err := h.Devices(context.Background())
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devs) != 1 {
		t.Fatalf("%d devices", len(devs))
	}
	d := devs[0]
	if d.AreaID != "bedroom" {
		t.Fatalf("area not taken from the device: %+v", d)
	}
	if d.Hidden || !d.Exposed {
		t.Fatalf("an entity exposed to Assist is hidden: %+v", d)
	}
	if reg, err := h.registryCached(context.Background()); err != nil || !reg.Exposed["light.floor_lamp"] || reg.Exposed["light.hidden"] {
		t.Fatalf("Exposed: %+v, %v", reg, err)
	}
	// HA 2026.x returns aliases only in get, Devices does not carry them,
	// the inventory fetches them in a batch
	al := h.EntityAliasesBatch(context.Background(), []string{"light.floor_lamp"})
	if strings.Join(al["light.floor_lamp"], ",") != "ночник,лампа" {
		t.Fatalf("aliases: %v", al)
	}
	// Areas: area names with aliases after a slash
	if got := h.Areas(context.Background())["bedroom"]; got != "bedroom / Спальня" {
		t.Fatalf("Areas: %q", got)
	}
	// EntityAliases is case-insensitive
	if got := h.EntityAliases(context.Background(), "LIGHT.FLOOR_LAMP"); strings.Join(got, ",") != "ночник,лампа" {
		t.Fatalf("EntityAliases: %v", got)
	}
}
