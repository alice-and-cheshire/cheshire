package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// bootIn — the hub's bootstrap with data in dir.
func bootIn(t *testing.T, dir string) settings.Bootstrap {
	t.Helper()
	t.Setenv("CHESHIRE_DATA_DIR", dir)
	t.Setenv("CHESHIRE_VOICE_DIR", filepath.Join(dir, "voices"))
	t.Setenv("SPOTIFY_DATA_DIR", filepath.Join(dir, "spotify"))
	return settings.BootstrapFrom(settings.Env)
}

// A hub with an empty data directory: the database and key are created, the first admin comes from
// the environment, /ui/api is closed without a login, /healthz is open.
func TestOpenStateFresh(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHESHIRE_ADMIN_USER", "admin")
	t.Setenv("CHESHIRE_ADMIN_PASSWORD", "correct horse")
	t.Setenv("WEATHER_CITY", "Springfield")
	boot := bootIn(t, dir)
	ctx := context.Background()
	st, err := openState(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close(ctx) }()
	for _, f := range []string{"cheshire.db", "secret.key"} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi, err)
		}
	}
	if st.stations == nil || !st.stations.Editable() || st.held == nil || st.held.People().Voices == nil {
		t.Fatal("hub without a store")
	}
	if settings.String(st.Settings, "WEATHER_CITY", "") != "Springfield" {
		t.Fatal("the environment is not read")
	}
	mux := http.NewServeMux()
	mux.Handle("/", st.Protect(http.NotFoundHandler()))
	st.Routes(mux, st.Protect)
	get := func(path string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code
	}
	if get("/ui/api/overview") != 401 || get("/ui/api/settings") != 401 || get("/healthz") != 200 {
		t.Fatal("route protection")
	}
	r := httptest.NewRequest("POST", "/ui/api/auth/login", strings.NewReader(`{"username":"admin","password":"correct horse"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("first admin login: %d %s", w.Code, w.Body)
	}
}

func TestOpenStateRejectsBadAuthMode(t *testing.T) {
	t.Setenv("CHESHIRE_AUTH", "maybe")
	if _, err := openState(context.Background(), quiet(), bootIn(t, t.TempDir())); err == nil || !strings.Contains(err.Error(), "CHESHIRE_AUTH") {
		t.Fatal(err)
	}
}

// cheshire-hub user add|passwd|list — the recovery path against the same database.
func TestUserCommands(t *testing.T) {
	boot := bootIn(t, t.TempDir())
	ctx := context.Background()
	st, err := openStore(ctx, quiet(), boot)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := readPassword(strings.NewReader("short\n")); err == nil {
		t.Fatal("short password")
	}
	pw, err := readPassword(strings.NewReader("correct horse\nignored\n"))
	if err != nil || pw != "correct horse" {
		t.Fatal(pw, err)
	}
	if err := userAdd(ctx, st, "Root", "Root User", auth.RoleAdmin, pw); err != nil {
		t.Fatal(err)
	}
	if err := userAdd(ctx, st, "root", "", auth.RoleAdmin, pw); err == nil {
		t.Fatal("same name")
	}
	u, _ := st.UserByName(ctx, "root")
	u.Disabled = true
	_ = st.UpdateUser(ctx, u)
	if err := userPasswd(ctx, st, "root", "brand new pass"); err != nil {
		t.Fatal(err)
	}
	u, _ = st.UserByName(ctx, "root")
	if u.Disabled || !auth.CheckPassword(u.PasswordHash, "brand new pass") {
		t.Fatalf("%+v", u)
	}
	var out bytes.Buffer
	if err := userList(ctx, st, &out); err != nil || !strings.Contains(out.String(), "root") || strings.Contains(out.String(), "argon2") {
		t.Fatal(out.String(), err)
	}
	if handled, _ := subcommand([]string{"serve"}); handled {
		t.Fatal("not a subcommand")
	}
}
