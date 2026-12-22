package admin

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// The integrations page: only Home Assistant and Spotify keys, secrets are not returned, the address
// change rules are those of the settings page, and the hook runs after an HASS_* edit.
func TestIntegrationsSettings(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		env := minimal()
		delete(env, "HASS_TOKEN")
		f := newFixture(t, st, env, auth.RoleAdmin)
		f.h.SetStarted(store.Source(env, settings.Map{}))
		var hooked [][]string
		f.h.OnIntegrationsSaved(func(_ context.Context, changed []string) ([]string, error) {
			hooked = append(hooked, changed)
			if slices.Contains(changed, "HASS_URL") || slices.Contains(changed, "HASS_TOKEN") {
				return []string{"home-assistant"}, nil
			}
			return nil, nil
		})

		w, out := f.do("GET", "/ui/api/integrations/settings", "")
		if w.Code != 200 || out["restart_required"] != false {
			t.Fatalf("get: %d %s", w.Code, w.Body)
		}
		var names []string
		for _, k := range out["keys"].([]any) {
			names = append(names, k.(map[string]any)["name"].(string))
		}
		want := []string{"CHESHIRE_GITHUB_TOKEN", "CHESHIRE_HA_AUTOMATIONS", "CHESHIRE_ISSUES_LABELS", "CHESHIRE_ISSUES_REPO", "CHESHIRE_ISSUES_REVIEW",
			"HASS_TOKEN", "HASS_URL", "MQTT_BROKER", "MQTT_PASSWORD", "MQTT_USERNAME",
			"SOLOIST_API_KEY", "SPOTIFY_CLIENT_ID", "SPOTIFY_CLIENT_SECRET"}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Fatalf("page keys: %v", names)
		}
		if k := keyOf(out, "HASS_URL"); k["readonly"] != false || k["managed_by"] != nil {
			t.Fatalf("HASS_URL: %v", k)
		}

		// GitHub keys are read at every report, the automations switch on every turn: saving them asks for no restart.
		w, out = f.do("POST", "/ui/api/integrations/settings/save",
			`{"values":{"CHESHIRE_GITHUB_TOKEN":"gh-secret","CHESHIRE_ISSUES_REVIEW":"true","CHESHIRE_HA_AUTOMATIONS":"true"}}`)
		if w.Code != 200 || out["restart_required"] != false {
			t.Fatalf("github save: %d %s", w.Code, w.Body)
		}
		hooked = nil
		w, out = f.do("POST", "/ui/api/integrations/settings/save",
			`{"values":{"HASS_URL":"http://ha.example.lan:8123","HASS_TOKEN":"ha-secret","SPOTIFY_CLIENT_SECRET":"sp-secret"}}`)
		if w.Code != 200 || out["restart_required"] != true || fmt.Sprint(out["applied"]) != "[home-assistant]" {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		if len(hooked) != 1 || !slices.Equal(hooked[0], []string{"HASS_TOKEN", "HASS_URL", "SPOTIFY_CLIENT_SECRET"}) {
			t.Fatalf("hook: %v", hooked)
		}
		w, out = f.do("GET", "/ui/api/integrations/settings", "")
		if strings.Contains(w.Body.String(), "ha-secret") || strings.Contains(w.Body.String(), "sp-secret") {
			t.Fatalf("secret in the response: %s", w.Body)
		}
		if k := keyOf(out, "HASS_TOKEN"); k["set"] != true || k["source"] != "store" || k["value"] != nil {
			t.Fatalf("HASS_TOKEN: %v", k)
		}
		// The author of the edit is the user, and the value decrypts back.
		rows, _ := st.SettingRows(ctx)
		for _, r := range rows {
			if r.Key == "HASS_TOKEN" && (r.Value != "ha-secret" || r.UpdatedBy != "u1") {
				t.Fatalf("row: %+v", r)
			}
		}

		// The address changed without a new token: the saved token is wiped.
		w, out = f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"HASS_URL":"http://evil.example:8123"}}`)
		if w.Code != 200 || fmt.Sprint(out["cleared"]) != "[HASS_TOKEN]" {
			t.Fatalf("moved: %d %s", w.Code, w.Body)
		}
		if _, ok, _ := st.Setting(ctx, "HASS_TOKEN"); ok {
			t.Fatal("token kept for the new address")
		}
		if !slices.Equal(hooked[len(hooked)-1], []string{"HASS_TOKEN", "HASS_URL"}) {
			t.Fatalf("hook after wiping: %v", hooked[len(hooked)-1])
		}
		f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"MQTT_BROKER":"tcp://mqtt.example.lan:1883","MQTT_PASSWORD":"p1"}}`)
		w, out = f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"MQTT_BROKER":"tcp://evil.example:1883"}}`)
		if w.Code != 200 || fmt.Sprint(out["cleared"]) != "[MQTT_PASSWORD]" || fmt.Sprint(out["applied"]) != "[]" {
			t.Fatalf("mqtt moved: %d %s", w.Code, w.Body)
		}

		for body, want := range map[string]int{
			`{"values":{"WEATHER_CITY":"Springfield"}}`: 409, // settings page
			`{"values":{"LLM_API_KEY":"x"}}`:            409, // providers page
			`{"values":{"OIDC_CLIENT_SECRET":"x"}}`:     409,
			`{"values":{"HASS_URL":"nope"}}`:            400,
			`{"values":{"SPOTIFY_AUTH_HOST":"x"}}`:      400, // retired: the callback is CHESHIRE_PUBLIC_URL
			`{"values":{"NOPE":"x"}}`:                   400,
		} {
			if w, _ := f.do("POST", "/ui/api/integrations/settings/save", body); w.Code != want {
				t.Errorf("%s: %d, want %d (%s)", body, w.Code, want, w.Body)
			}
		}
	})
}

// A secret from the environment forbids an address change here; the saved value shows under the variable.
func TestIntegrationsEnvSecret(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	if err := st.PutSetting(ctx, "HASS_TOKEN", "stored-token", "cli:import-env"); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, st, minimal(), auth.RoleAdmin) // HASS_TOKEN in the environment
	if w, _ := f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"HASS_URL":"http://evil.example:8123"}}`); w.Code != 409 {
		t.Fatalf("address with a token from the environment: %d %s", w.Code, w.Body)
	}
	if w, _ := f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"HASS_TOKEN":"x"}}`); w.Code != 409 {
		t.Fatalf("key from the environment: %d", w.Code)
	}
	_, out := f.do("GET", "/ui/api/integrations/settings", "")
	if k := keyOf(out, "HASS_TOKEN"); k["source"] != "env" || k["stored_too"] != true || k["readonly"] != true {
		t.Fatalf("HASS_TOKEN: %v", k)
	}
}

func TestIntegrationsRolesAndCSRF(t *testing.T) {
	f := newFixture(t, storetest.SQLite(t), minimal(), auth.RoleMember)
	if w, _ := f.do("GET", "/ui/api/integrations/settings", ""); w.Code != 403 {
		t.Fatalf("member get: %d", w.Code)
	}
	if w, _ := f.do("POST", "/ui/api/integrations/settings/save", `{"values":{"MQTT_USERNAME":"x"}}`); w.Code != 403 {
		t.Fatalf("member save: %d", w.Code)
	}
	a := newFixture(t, storetest.SQLite(t), minimal(), auth.RoleAdmin)
	r := httptestPost("/ui/api/integrations/settings/save", `{"values":{"MQTT_USERNAME":"x"}}`, "text/plain")
	w := a.serve(r)
	if w.Code != 415 {
		t.Fatalf("POST without JSON: %d", w.Code)
	}
}
