package hometools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/gorilla/websocket"
)

// aliasHA is HA's WS side for aliases: the entity registry and Assist exposure,
// aliases one entity at a time (as in HA 2026.x) and the update write.
type aliasHA struct {
	mu      sync.Mutex
	aliases map[string][]string
	updates []string // entity_id of each update
}

func newAliasHA(t *testing.T, exposed map[string]bool) (*aliasHA, *hass.Client) {
	t.Helper()
	f := &aliasHA{aliases: map[string][]string{"light.lamp": {"лампа"}}}
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteJSON(map[string]string{"type": "auth_required"})
		var auth map[string]any
		if conn.ReadJSON(&auth) != nil {
			return
		}
		_ = conn.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var cmd map[string]any
			if conn.ReadJSON(&cmd) != nil {
				return
			}
			reply := map[string]any{"id": cmd["id"], "type": "result", "success": true}
			eid, _ := cmd["entity_id"].(string)
			f.mu.Lock()
			switch cmd["type"] {
			case "config/entity_registry/list":
				var list []map[string]any
				for id := range exposed {
					list = append(list, map[string]any{"entity_id": id})
				}
				reply["result"] = list
			case "homeassistant/expose_entity/list":
				flags := map[string]any{}
				for id, on := range exposed {
					flags[id] = map[string]bool{"conversation": on}
				}
				reply["result"] = map[string]any{"exposed_entities": flags}
			case "config/entity_registry/get":
				reply["result"] = map[string]any{"aliases": append([]any{nil}, toAny(f.aliases[eid])...)}
			case "config/entity_registry/update":
				f.updates = append(f.updates, eid)
				var names []string
				raw, _ := json.Marshal(cmd["aliases"])
				var list []*string
				_ = json.Unmarshal(raw, &list)
				for _, a := range list {
					if a != nil {
						names = append(names, *a)
					}
				}
				f.aliases[eid] = names
			default:
				reply["result"] = []any{}
			}
			f.mu.Unlock()
			_ = conn.WriteJSON(reply)
		}
	}))
	t.Cleanup(srv.Close)
	return f, &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}
}

func toAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func TestAliasAddAndRemove(t *testing.T) {
	f, home := newAliasHA(t, map[string]bool{"light.lamp": true})
	a := &AliasCommander{Home: home}
	res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "ночник"})
	if !res.Ok || !slices.Equal(res.Aliases, []string{"лампа", "ночник"}) {
		t.Fatalf("add: %+v", res)
	}
	// Repeating the same name in a different case does not duplicate it.
	if res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "Ночник"}); !slices.Equal(res.Aliases, []string{"лампа", "ночник"}) {
		t.Fatalf("duplicate: %+v", res)
	}
	res = a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "ЛАМПА", Remove: true})
	if !res.Ok || !slices.Equal(res.Aliases, []string{"ночник"}) {
		t.Fatalf("remove: %+v", res)
	}
	if len(f.updates) != 3 {
		t.Fatalf("updates %v", f.updates)
	}
}

// Voice cannot rename what the model was not shown: hidden from Assist or invented.
func TestAliasRefusesUnknownAndHidden(t *testing.T) {
	f, home := newAliasHA(t, map[string]bool{"light.lamp": true, "lock.door": false})
	a := &AliasCommander{Home: home}
	for _, id := range []string{"lock.door", "light.invented"} {
		if res := a.run(context.Background(), aliasArgs{EntityID: id, Alias: "дверь"}); res.Ok || res.Error == "" {
			t.Fatalf("%s: %+v", id, res)
		}
	}
	// The hub's Known beats the registry.
	a.Known = func(id string) bool { return id == "light.invented" }
	if res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "x"}); res.Ok {
		t.Fatalf("Known says no: %+v", res)
	}
	if len(f.updates) != 0 {
		t.Fatalf("nothing may be written: %v", f.updates)
	}
}

// 64 means letters, not bytes: thirty-three Cyrillic letters are a normal name.
func TestAliasLengthCountsRunes(t *testing.T) {
	_, home := newAliasHA(t, map[string]bool{"light.lamp": true})
	a := &AliasCommander{Home: home}
	ok := strings.Repeat("ж", 40)
	if res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: ok}); !res.Ok {
		t.Fatalf("40 Cyrillic letters must fit: %+v", res)
	}
	if res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: strings.Repeat("ж", 65)}); res.Ok {
		t.Fatalf("65 letters is too long: %+v", res)
	}
	if res := a.run(context.Background(), aliasArgs{EntityID: " ", Alias: "x"}); res.Ok {
		t.Fatal("empty entity")
	}
	if res := (&AliasCommander{}).run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "x"}); res.Ok {
		t.Fatal("no HA")
	}
}

// The hub's inventory refresh takes up to ~10 s: the turn waits for it no longer than a second, and
// a second refresh is not started on top of a running one.
func TestAliasRefreshIsBounded(t *testing.T) {
	_, home := newAliasHA(t, map[string]bool{"light.lamp": true})
	release := make(chan struct{})
	var mu sync.Mutex
	runs := 0
	a := &AliasCommander{Home: home, Refresh: func() {
		mu.Lock()
		runs++
		mu.Unlock()
		<-release
	}}
	started := time.Now()
	if res := a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "ночник"}); !res.Ok {
		t.Fatalf("%+v", res)
	}
	if took := time.Since(started); took > aliasRefreshWait+500*time.Millisecond {
		t.Fatalf("the turn waited %v for the refresh", took)
	}
	a.run(context.Background(), aliasArgs{EntityID: "light.lamp", Alias: "торшер"})
	close(release)
	mu.Lock()
	defer mu.Unlock()
	if runs != 1 {
		t.Fatalf("refresh runs %d: one in flight is enough", runs)
	}
}
