package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/legacy"
)

// rawSetting — the value of a settings row as stored in the SQLite file, bypassing the store's decryption.
func rawSetting(t *testing.T, dir, key string) string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "cheshire.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var raw string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&raw); err != nil {
		t.Fatal(key, err)
	}
	return raw
}

// settings import-env and settings list: values are not printed, a secret is encrypted in the
// database, and what was moved survives a hub start and applies once the variable is removed.
func TestSettingsImportEnvCommand(t *testing.T) {
	dir := t.TempDir()
	boot := bootIn(t, dir)
	ctx := context.Background()
	env := settings.Map{
		"HASS_URL": "http://ha.example.lan:8123", "HASS_TOKEN": "ha-very-secret-token", "TAVILY_API_KEY": "tvly-secret-key",
		"WEATHER_CITY": "Springfield", "OIDC_CLIENT_SECRET": "oidc-secret", "CHESHIRE_LOG_LEVEL": "debug",
	}
	st, err := openStore(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := settingsImportEnv(ctx, st, env, nil, true, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "would write") || !strings.Contains(out.String(), "Dry run") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := settingsImportEnv(ctx, st, env, nil, false, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, v := range env {
		if strings.Contains(text, v) {
			t.Fatalf("value %q in the output:\n%s", v, text)
		}
	}
	for _, want := range []string{"HASS_TOKEN", "written", "OIDC_CLIENT_SECRET", "auth: stays in the environment",
		"CHESHIRE_LOG_LEVEL", "bootstrap", "Remove these variables"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	out.Reset()
	if err := settingsImportEnv(ctx, st, env, nil, false, &out); err != nil || strings.Contains(out.String(), "written") {
		t.Fatalf("repeat: %v\n%s", err, out.String())
	}
	// list with the environment set: source env, the value in the database waits under the variable.
	out.Reset()
	if err := settingsList(ctx, st, env, true, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "db value waits under the env var") || strings.Contains(out.String(), "ha-very-secret-token") {
		t.Fatal(out.String())
	}
	_ = st.Close()

	for _, key := range []string{"HASS_TOKEN", "TAVILY_API_KEY"} {
		if raw := rawSetting(t, dir, key); !store.IsSealed(raw) || strings.Contains(raw, "secret") {
			t.Fatalf("%s is not encrypted", key)
		}
	}
	if raw := rawSetting(t, dir, "WEATHER_CITY"); raw != "Springfield" {
		t.Fatal(raw)
	}

	// The variables are gone: the hub starts, copies from earlier builds are deleted, what was moved is not.
	s, err := openState(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Raw(s.Settings, "HASS_TOKEN") != "ha-very-secret-token" || settings.String(s.Settings, "WEATHER_CITY", "") != "Springfield" {
		t.Fatal("what was moved does not apply after a start")
	}
	_ = s.Close(ctx)

	st, err = openStore(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	out.Reset()
	if err := settingsList(ctx, st, settings.Map{}, false, &out); err != nil {
		t.Fatal(err)
	}
	var line string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(l, "HASS_TOKEN ") {
			line = l
		}
	}
	if f := strings.Fields(line); len(f) < 4 || f[1] != "integrations" || f[2] != "db" || f[3] != "yes" ||
		!strings.Contains(line, "imported by import-env") {
		t.Fatalf("list: %q\n%s", line, out.String())
	}
	if !strings.Contains(out.String(), "LISTEN_ADDR") {
		t.Fatal("list without bootstrap keys")
	}
	rows, _ := st.SettingRows(ctx)
	for _, r := range rows {
		if r.UpdatedBy != legacy.ImportedByCLI {
			t.Fatalf("%s: %q", r.Key, r.UpdatedBy)
		}
	}
}

func TestSettingsCommandUsage(t *testing.T) {
	boot := bootIn(t, t.TempDir())
	st, err := openStore(context.Background(), quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, args := range [][]string{nil, {"nope"}, {"list", "extra"}, {"import-env", "-bogus"}} {
		err := settingsCommand(context.Background(), st, quiet(), boot, args)
		if _, ok := err.(usageError); !ok {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := settingsCommand(context.Background(), st, quiet(), boot, []string{"import-env", "-keys", "NOPE"}); err == nil ||
		!strings.Contains(err.Error(), "NOPE") {
		t.Fatal(err)
	}
}
