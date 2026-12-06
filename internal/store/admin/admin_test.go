package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

type fixture struct {
	t        *testing.T
	st       *store.Store
	h        *Handler
	mux      *http.ServeMux
	restarts *atomic.Int32
}

func newFixture(t *testing.T, st *store.Store, env settings.Map, role auth.Role) *fixture {
	t.Helper()
	var n atomic.Int32
	// The settings check is the same main passes (cmd/cheshire-hub, state.go).
	check := func(src settings.Source) error { _, err := hub.ConfigFrom(src); return err }
	h := New(st, env, check, slog.New(slog.NewTextHandler(io.Discard, nil)), func() { n.Add(1) })
	protect := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: "u1", Role: role})))
		})
	}
	mux := http.NewServeMux()
	h.Mount(mux, protect, httpjson.Guard)
	return &fixture{t: t, st: st, h: h, mux: mux, restarts: &n}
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

func httptestPost(path, body, contentType string) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	return r
}

func (f *fixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

// minimal is an environment the hub starts with.
func minimal() settings.Map {
	return settings.Map{"SPEACHES_URL": "http://stt.example.lan/v1", "TTS_URL": "ws://tts.example.lan/v1/audio/speech/stream",
		"HASS_TOKEN": "env-secret", "LISTEN_ADDR": ":9090"}
}

func keyOf(out map[string]any, name string) map[string]any {
	for _, k := range out["keys"].([]any) {
		if m := k.(map[string]any); m["name"] == name {
			return m
		}
	}
	return nil
}

func TestSettingsAPI(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		f := newFixture(t, st, minimal(), auth.RoleAdmin)
		w, out := f.do("POST", "/ui/api/settings/save", `{"values":{"WEATHER_CITY":"Springfield","CLICKHOUSE_PASSWORD":"ch-secret","CHESHIRE_DND_VOLUME":"30"}}`)
		if w.Code != 200 || out["restart_pending"] != true {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		w, out = f.do("GET", "/ui/api/settings", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "ch-secret") || strings.Contains(w.Body.String(), "env-secret") {
			t.Fatalf("secret in the response: %s", w.Body)
		}
		if k := keyOf(out, "WEATHER_CITY"); k["value"] != "Springfield" || k["source"] != "store" || k["readonly"] != false {
			t.Fatalf("WEATHER_CITY: %v", k)
		}
		if k := keyOf(out, "CLICKHOUSE_PASSWORD"); k["set"] != true || k["value"] != nil || k["source"] != "store" {
			t.Fatalf("CLICKHOUSE_PASSWORD: %v", k)
		}
		if k := keyOf(out, "HASS_TOKEN"); k["source"] != "env" || k["readonly"] != true || k["value"] != nil || k["managed_by"] != "integrations" {
			t.Fatalf("HASS_TOKEN: %v", k)
		}
		if k := keyOf(out, "TAVILY_API_KEY"); k["managed_by"] != "providers" || k["readonly"] != true {
			t.Fatalf("TAVILY_API_KEY: %v", k)
		}
		if k := keyOf(out, "LISTEN_ADDR"); k["value"] != ":9090" || k["bootstrap"] != true || k["readonly"] != true {
			t.Fatalf("LISTEN_ADDR: %v", k)
		}
		if k := keyOf(out, "CHESHIRE_MCP_SERVERS"); k["env_only"] != true || k["readonly"] != true {
			t.Fatalf("CHESHIRE_MCP_SERVERS: %v", k)
		}
		if k := keyOf(out, "CHESHIRE_STATIONS"); k["managed_by"] != "stations" || k["readonly"] != true {
			t.Fatalf("CHESHIRE_STATIONS: %v", k)
		}
		for body, want := range map[string]int{
			`{"values":{"HASS_TOKEN":"x"}}`:        409, // set by the environment and edited on the integrations page
			`{"values":{"SPOTIFY_CLIENT_ID":"x"}}`: 409, // integrations page
			`{"values":{"TAVILY_API_KEY":"x"}}`:    409, // providers page
			`{"values":{"LISTEN_ADDR":":1"}}`:      409, // bootstrap
			// Environment only: a stdio server is a command on the hub's machine, not a right of a UI administrator.
			`{"values":{"CHESHIRE_MCP_UI_STDIO":"true"}}`:                                                            409,
			`{"values":{"CHESHIRE_MCP_SERVERS":"[{\"id\":\"x\",\"transport\":\"stdio\",\"command\":\"/bin/sh\"}]"}}`: 409,
			`{"values":{"CHESHIRE_STATIONS":"a:b:c:d"}}`:                                                             409, // its own page
			`{"values":{"NOPE":"x"}}`:                                                                                400,
			`{"values":{"CHESHIRE_DND_VOLUME":"loud"}}`:                                                              400, // not an int
			`{"values":{"CHESHIRE_DND_VOLUME":"300"}}`:                                                               400, // the hub does not start with this
			`{"values":{"HASS_URL":"not a url"}}`:                                                                    400,
			`{"values":{"CHESHIRE_SELFTEST_INTERVAL":"x"}}`:                                                          400,
		} {
			if w, _ := f.do("POST", "/ui/api/settings/save", body); w.Code != want {
				t.Errorf("%s: %d, want %d (%s)", body, w.Code, want, w.Body)
			}
		}
		// An empty value unsets.
		f.do("POST", "/ui/api/settings/save", `{"values":{"WEATHER_CITY":""}}`)
		if _, ok, _ := st.Setting(context.Background(), "WEATHER_CITY"); ok {
			t.Fatal("not unset")
		}
		if w, _ := f.do("POST", "/ui/api/admin/restart", `{}`); w.Code != 200 {
			t.Fatal(w.Code)
		}
		deadline := time.Now().Add(2 * time.Second)
		for f.restarts.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if f.restarts.Load() != 1 {
			t.Fatal("restart not called")
		}
	})
}

// A saved secret does not go to a new address: changing the address without a new secret wipes the
// saved one, and a secret from the environment forbids the change here. Provider keys are edited
// only on their own page, which already has the same rule.
func TestSettingsAddressChangeDropsSecret(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		f := newFixture(t, st, minimal(), auth.RoleAdmin)
		if w, _ := f.do("POST", "/ui/api/settings/save", `{"values":{"CLICKHOUSE_URL":"http://ch.example.lan:8123","CLICKHOUSE_PASSWORD":"p1"}}`); w.Code != 200 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		// The same address: the secret stays.
		if w, _ := f.do("POST", "/ui/api/settings/save", `{"values":{"CLICKHOUSE_URL":"http://ch.example.lan:8123"}}`); w.Code != 200 {
			t.Fatalf("same: %d %s", w.Code, w.Body)
		}
		if v, ok, _ := st.Setting(ctx, "CLICKHOUSE_PASSWORD"); !ok || v != "p1" {
			t.Fatal("the same address wiped the password")
		}
		w, out := f.do("POST", "/ui/api/settings/save", `{"values":{"CLICKHOUSE_URL":"http://evil.example:8123"}}`)
		if w.Code != 200 || fmt.Sprint(out["cleared"]) != "[CLICKHOUSE_PASSWORD]" {
			t.Fatalf("moved: %d %s", w.Code, w.Body)
		}
		if _, ok, _ := st.Setting(ctx, "CLICKHOUSE_PASSWORD"); ok {
			t.Fatal("password kept for the new address")
		}
		// A new address together with a new secret is saved as entered.
		if w, _ := f.do("POST", "/ui/api/settings/save", `{"values":{"CLICKHOUSE_URL":"http://ch2.example.lan:8123","CLICKHOUSE_PASSWORD":"p2"}}`); w.Code != 200 {
			t.Fatalf("both: %d %s", w.Code, w.Body)
		}
		if v, _, _ := st.Setting(ctx, "CLICKHOUSE_PASSWORD"); v != "p2" {
			t.Fatal("entered password not saved")
		}
		for body, want := range map[string]int{
			`{"values":{"HASS_URL":"http://evil.example:8123"}}`:  409, // integrations page
			`{"values":{"LLM_BASE_URL":"https://evil.example/"}}`: 409, // providers page
			`{"values":{"STT_URL":"https://evil.example/v1"}}`:    409,
		} {
			if w, _ := f.do("POST", "/ui/api/settings/save", body); w.Code != want {
				t.Errorf("%s: %d, want %d (%s)", body, w.Code, want, w.Body)
			}
		}
		_, out = f.do("GET", "/ui/api/settings", "")
		if k := keyOf(out, "LLM_BASE_URL"); k["managed_by"] != "providers" || k["readonly"] != true {
			t.Fatalf("LLM_BASE_URL: %v", k)
		}
	})
}

func TestSettingsMemberForbidden(t *testing.T) {
	f := newFixture(t, storetest.SQLite(t), minimal(), auth.RoleMember)
	if w, _ := f.do("GET", "/ui/api/settings", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w, _ := f.do("POST", "/ui/api/admin/restart", `{}`); w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestHealth(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		f := newFixture(t, st, minimal(), auth.RoleAdmin)
		if w, _ := f.do("GET", "/healthz", ""); w.Code != 200 {
			t.Fatal(w.Code)
		}
	})
}
