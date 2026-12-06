package legacy

import (
	"context"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

func byKey(res []EnvResult) map[string]EnvResult {
	out := map[string]EnvResult{}
	for _, r := range res {
		out[r.Key] = r
	}
	return out
}

// import-env moves what it may under the new names; bootstrap, environment-only, login and the
// station registry stay; a repeat changes nothing; rows with the command's mark survive a hub
// start, which deletes the copies of earlier builds (updated_by = import).
func TestImportEnv(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		env := settings.Map{
			"HASS_URL":                 "http://ha.example.lan:8123",
			"HASS_TOKEN":               " ha-secret ", // a secret, as is
			"SPEACHES_URL":             "http://stt.example.lan/v1",
			"WEATHER_CITY":             " Springfield ",
			"CHESHIRE_VOICE_THRESHOLD": "high", // not a float
			"LISTEN_ADDR":              ":9999",
			"CHESHIRE_MCP_SERVERS":     "[]",
			"OIDC_ISSUER":              "https://idp.example.lan",
			"CHESHIRE_PUBLIC_URL":      "https://hub.example.lan",
			"CHESHIRE_STATIONS":        "STATION-1:Kitchen:kitchen:token",
		}
		// A dry run writes nothing.
		res, err := ImportEnv(ctx, st, env, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		got := byKey(res)
		if got["HASS_TOKEN"].Status != EnvWould || got["STT_URL"].Status != EnvWould || got["STT_URL"].Detail != "from SPEACHES_URL" {
			t.Fatalf("dry-run: %+v", res)
		}
		if snap, _, _ := st.Settings(ctx); len(snap) != 0 {
			t.Fatalf("dry-run wrote: %v", snap)
		}

		res, err = ImportEnv(ctx, st, env, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		got = byKey(res)
		for key, want := range map[string]string{
			"HASS_URL": EnvWritten, "HASS_TOKEN": EnvWritten, "STT_URL": EnvWritten, "WEATHER_CITY": EnvWritten,
			"CHESHIRE_VOICE_THRESHOLD": EnvInvalid, "LISTEN_ADDR": EnvSkipped, "CHESHIRE_MCP_SERVERS": EnvSkipped,
			"OIDC_ISSUER": EnvSkipped, "CHESHIRE_PUBLIC_URL": EnvSkipped, "CHESHIRE_STATIONS": EnvSkipped,
		} {
			if got[key].Status != want {
				t.Errorf("%s: %q, want %q", key, got[key].Status, want)
			}
		}
		if _, ok := got["SPEACHES_URL"]; ok {
			t.Fatal("old name as a separate key")
		}
		for _, r := range res {
			for _, v := range env {
				if r.Detail != "" && v != "" && len(v) > 4 && strings.Contains(r.Detail, strings.TrimSpace(v)) {
					t.Fatalf("value in the report: %+v", r)
				}
			}
		}
		snap, _, _ := st.Settings(ctx)
		want := settings.Map{"HASS_URL": "http://ha.example.lan:8123", "HASS_TOKEN": " ha-secret ",
			"STT_URL": "http://stt.example.lan/v1", "WEATHER_CITY": "Springfield"}
		if len(snap) != len(want) {
			t.Fatalf("in the database: %v", snap)
		}
		for k, v := range want {
			if snap[k] != v {
				t.Fatalf("%s: %q", k, snap[k])
			}
		}
		rows, _ := st.SettingRows(ctx)
		for _, r := range rows {
			if r.UpdatedBy != ImportedByCLI {
				t.Fatalf("author of %s: %q", r.Key, r.UpdatedBy)
			}
		}

		// A repeat: nothing new.
		res, err = ImportEnv(ctx, st, env, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res {
			if r.Status == EnvWritten {
				t.Fatalf("repeat rewrote %s", r.Key)
			}
		}
		// The database value differs: the current environment value moves, with a note.
		if err := st.PutSetting(ctx, "WEATHER_CITY", "Shelbyville", "u1"); err != nil {
			t.Fatal(err)
		}
		res, _ = ImportEnv(ctx, st, env, []string{"WEATHER_CITY"}, false)
		if len(res) != 1 || res[0].Status != EnvWritten || res[0].Detail != "replaces a different stored value" {
			t.Fatalf("replacement: %+v", res)
		}
		// -keys: a key without a value in the environment and an unknown key.
		res, _ = ImportEnv(ctx, st, env, []string{"MQTT_BROKER"}, false)
		if len(res) != 1 || res[0].Status != EnvNotSet {
			t.Fatalf("not set: %+v", res)
		}
		if _, err := ImportEnv(ctx, st, env, []string{"SPEACHES_URL"}, false); err == nil {
			t.Fatal("old name in -keys")
		}

		// A hub start deletes the copies of earlier builds, but not the import-env rows.
		if err := st.PutSetting(ctx, "MQTT_BROKER", "tcp://old.example.lan:1883", importedBy); err != nil {
			t.Fatal(err)
		}
		if _, err := Import(ctx, st, Input{Env: settings.Map{}}, discard(), false); err != nil {
			t.Fatal(err)
		}
		snap, _, _ = st.Settings(ctx)
		if _, ok := snap["MQTT_BROKER"]; ok {
			t.Fatal("copy from an earlier build remains")
		}
		if snap["HASS_TOKEN"] != " ha-secret " || snap["STT_URL"] == "" {
			t.Fatalf("start deleted what was moved: %v", snap)
		}
	})
}
