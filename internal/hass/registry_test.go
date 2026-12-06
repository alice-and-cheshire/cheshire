package hass

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// scriptedHA is an HA WS server that first reads all the batch's commands and then
// answers them in the order reply sets: that checks pairing by id.
type scriptedHA struct {
	srv *httptest.Server

	mu   sync.Mutex
	ids  []int
	auth string
}

// reply gets the accepted commands and writes the answers itself; batch is how many commands to wait for.
func newScriptedHA(t *testing.T, authReply string, batch int, reply func(conn *websocket.Conn, cmds []map[string]any)) *scriptedHA {
	t.Helper()
	f := &scriptedHA{}
	up := websocket.Upgrader{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]string
		if err := conn.ReadJSON(&auth); err != nil {
			return
		}
		f.mu.Lock()
		f.auth = auth["access_token"]
		f.mu.Unlock()
		_ = conn.WriteJSON(map[string]string{"type": authReply, "message": "bad token"})
		if authReply != "auth_ok" {
			return
		}
		for {
			var cmds []map[string]any
			for len(cmds) < batch {
				var cmd map[string]any
				if err := conn.ReadJSON(&cmd); err != nil {
					return
				}
				f.mu.Lock()
				f.ids = append(f.ids, int(cmd["id"].(float64)))
				f.mu.Unlock()
				cmds = append(cmds, cmd)
			}
			reply(conn, cmds)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func result(conn *websocket.Conn, cmd map[string]any, ok bool, body string) {
	m := map[string]any{"id": cmd["id"], "type": "result", "success": ok}
	if body != "" {
		m["result"] = json.RawMessage(body)
	}
	_ = conn.WriteJSON(m)
}

// HA answers the batch out of order and mixed with events; one list (expose)
// is unknown to an old HA, the rest are parsed anyway.
func TestLoadRegistryOutOfOrder(t *testing.T) {
	f := newScriptedHA(t, "auth_ok", 4, func(conn *websocket.Conn, cmds []map[string]any) {
		_ = conn.WriteJSON(map[string]any{"id": 99, "type": "event"})
		for i := len(cmds) - 1; i >= 0; i-- {
			cmd := cmds[i]
			switch cmd["type"] {
			case "config/entity_registry/list":
				result(conn, cmd, true, `[{"entity_id":"light.a","device_id":"d1","area_id":null},{"entity_id":"light.b","area_id":"hall"}]`)
			case "config/device_registry/list":
				result(conn, cmd, true, `[{"id":"d1","area_id":"bedroom"}]`)
			case "config/area_registry/list":
				result(conn, cmd, true, `[{"area_id":"bedroom","name":"bedroom","aliases":["Спальня","Опочивальня"]},{"area_id":"hall","name":"hall"}]`)
			default:
				result(conn, cmd, false, "")
			}
		}
	})
	h := &Client{URL: f.srv.URL, Token: "tok"}
	reg, err := h.Registry(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if reg.Area("light.a") != "bedroom" || reg.Area("light.b") != "hall" || reg.Area("light.none") != "" {
		t.Fatalf("areas: %+v", reg)
	}
	if reg.AreaName["bedroom"] != "bedroom / Спальня / Опочивальня" || reg.AreaName["hall"] != "hall" {
		t.Fatalf("area names: %v", reg.AreaName)
	}
	if reg.Exposed != nil {
		t.Fatalf("HA without expose list: no filter, got %v", reg.Exposed)
	}
	if f.auth != "tok" {
		t.Fatalf("token %q", f.auth)
	}
	// cache: the second call does not open a connection
	before := len(f.ids)
	if _, err := h.Registry(context.Background()); err != nil || len(f.ids) != before {
		t.Fatalf("cached registry: %v, commands %d → %d", err, before, len(f.ids))
	}
}

// Not a single exposed entity more likely means a foreign format than such a home: no filter.
func TestApplyExposedNoneExposed(t *testing.T) {
	reg := emptyRegistry()
	if err := applyExposed(reg, json.RawMessage(`{"exposed_entities":{"light.a":{"cloud.alexa":true}}}`)); err != nil {
		t.Fatal(err)
	}
	if reg.Exposed != nil {
		t.Fatalf("exposed %v", reg.Exposed)
	}
	if err := applyExposed(reg, json.RawMessage(`{"exposed_entities":{"light.a":{"conversation":true},"light.b":{}}}`)); err != nil {
		t.Fatal(err)
	}
	if !reg.Exposed["light.a"] || reg.Exposed["light.b"] {
		t.Fatalf("exposed %v", reg.Exposed)
	}
}

func TestLoadRegistryBadList(t *testing.T) {
	f := newScriptedHA(t, "auth_ok", 4, func(conn *websocket.Conn, cmds []map[string]any) {
		for _, cmd := range cmds {
			result(conn, cmd, true, `{"not":"a list"}`)
		}
	})
	h := &Client{URL: f.srv.URL, Token: "tok"}
	if _, err := h.Registry(context.Background()); err == nil || !strings.Contains(err.Error(), "entity_registry") {
		t.Fatalf("a list HA cannot parse must fail loudly, got %v", err)
	}
}

func TestWSAuthRejected(t *testing.T) {
	f := newScriptedHA(t, "auth_invalid", 1, nil)
	h := &Client{URL: f.srv.URL, Token: "bad"}
	if _, err := h.Registry(context.Background()); err == nil || !strings.Contains(err.Error(), "token rejected") {
		t.Fatalf("auth_invalid: %v", err)
	}
	if got := h.EntityAliasesBatch(context.Background(), []string{"light.a"}); len(got) != 0 {
		t.Fatalf("aliases without auth: %v", got)
	}
	if err := h.SetEntityAliases(context.Background(), "light.a", []string{"x"}); err == nil {
		t.Fatal("SetEntityAliases must report a rejected token")
	}
}

// The retry of update without null goes over the same connection: the id must grow, otherwise HA
// answers id_reuse.
func TestSetEntityAliasesRetryUsesNextID(t *testing.T) {
	f := newScriptedHA(t, "auth_ok", 1, func(conn *websocket.Conn, cmds []map[string]any) {
		list, _ := cmds[0]["aliases"].([]any)
		if len(list) > 0 && list[0] == nil {
			_ = conn.WriteJSON(map[string]any{"id": cmds[0]["id"], "type": "result", "success": false,
				"error": map[string]string{"code": "invalid_format", "message": "expected str"}})
			return
		}
		result(conn, cmds[0], true, "")
	})
	h := &Client{URL: f.srv.URL, Token: "tok"}
	if err := h.SetEntityAliases(context.Background(), "light.a", []string{"ночник"}); err != nil {
		t.Fatal(err)
	}
	if len(f.ids) != 2 || f.ids[0] != 1 || f.ids[1] != 2 {
		t.Fatalf("ids %v", f.ids)
	}
}

// A broken answer in the middle of a batch: the aliases of those that made it still arrive.
func TestEntityAliasesBatchPartial(t *testing.T) {
	f := newScriptedHA(t, "auth_ok", 3, func(conn *websocket.Conn, cmds []map[string]any) {
		result(conn, cmds[0], true, `{"aliases":[null,"ночник"]}`)
		result(conn, cmds[1], false, "")
		_ = conn.Close() // the third never answered
	})
	h := &Client{URL: f.srv.URL, Token: "tok"}
	got := h.EntityAliasesBatch(context.Background(), []string{"light.a", "light.b", "light.c"})
	if len(got) != 1 || strings.Join(got["light.a"], ",") != "ночник" {
		t.Fatalf("aliases %v", got)
	}
	if got := (&Client{}).EntityAliasesBatch(context.Background(), []string{"light.a"}); len(got) != 0 {
		t.Fatalf("unconfigured client: %v", got)
	}
}

func TestWSURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://ha:8123":     "ws://ha:8123/api/websocket",
		"https://ha.example": "wss://ha.example/api/websocket",
		"ha:8123":            "ws://ha:8123/api/websocket",
	} {
		if got := wsURL(in); got != want {
			t.Errorf("wsURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A hung HA does not hold the caller longer than its deadline.
func TestWSDialHonoursContextDeadline(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		time.Sleep(2 * time.Second) // auth_required never comes
	}))
	defer srv.Close()
	h := &Client{URL: srv.URL, Token: "tok"}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := h.Registry(ctx); err == nil {
		t.Fatal("silent HA must fail")
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("took %v", took)
	}
}
