package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// fillHub — a bit of everything, including secrets whose values must not reach the output.
func fillHub(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, err := range []error{
		st.PutSetting(ctx, "HASS_TOKEN", "hass-secret-value", "u1"),
		st.PutCredential(ctx, store.CredentialSpotifyRefresh, "spotify-secret-value", now),
		st.PutMCPServer(ctx, mcpreg.Server{ID: "notes", Transport: mcpreg.TransportHTTP, URL: "https://mcp.example.lan/mcp",
			Headers: map[string]string{"Authorization": "Bearer header-secret-value"}}),
		st.CreateUser(ctx, auth.Account{ID: "u1", Username: "admin", Role: auth.RoleAdmin, PasswordHash: "pw-hash",
			CreatedAt: now, UpdatedAt: now}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStoreCopyUsage(t *testing.T) {
	ctx := context.Background()
	st := storetest.SQLite(t)
	boot := settings.Bootstrap{DataDir: t.TempDir(), SecretKey: "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="} // gitleaks:allow (dummy test key)
	for _, args := range [][]string{nil, {"move"}, {"copy"}, {"copy", "-to", ""}, {"copy", "-to", "postgres://u@db.example.lan/c", "extra"}} {
		var usage usageError
		if err := storeCommand(ctx, st, nil, boot, args); !errors.As(err, &usage) {
			t.Errorf("%q: %v", args, err)
		}
	}
	o := copyOptions{SourceDSN: "postgres://u@db.example.lan/cheshire"}
	for _, to := range []string{"sqlite:///tmp/other.db", "mysql://u:pw@db.example.lan/c", o.SourceDSN} {
		o.To = to
		var usage usageError
		err := storeCopy(ctx, st, storetest.Key, o, &bytes.Buffer{})
		if !errors.As(err, &usage) || strings.Contains(err.Error(), "pw") {
			t.Errorf("-to %s: %v", to, err)
		}
	}
	// An empty source is the wrong database: refused before the command goes to the target.
	o.To = "postgres://u@192.0.2.1:1/cheshire?connect_timeout=1"
	if err := storeCopy(ctx, st, storetest.Key, o, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "no rows") {
		t.Fatalf("empty source: %v", err)
	}
}

func TestStoreSourceCheck(t *testing.T) {
	dir := t.TempDir()
	boot := settings.Bootstrap{DataDir: dir, DatabaseURL: "sqlite://" + filepath.Join(dir, "cheshire.db")}
	if err := storeSourceCheck(boot); err == nil || !strings.Contains(err.Error(), "no hub database") {
		t.Fatalf("missing database: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cheshire.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storeSourceCheck(boot); err == nil || !strings.Contains(err.Error(), store.KeyFile) {
		t.Fatalf("missing key: %v", err)
	}
	boot.SecretKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // gitleaks:allow (dummy test key)
	if err := storeSourceCheck(boot); err != nil {
		t.Fatal(err)
	}
	if err := storeSourceCheck(settings.Bootstrap{DatabaseURL: "postgres://u@db.example.lan/c"}); err != nil {
		t.Fatal(err)
	}
	// Neither a database nor a key appeared in place after the check.
	if _, err := os.Stat(filepath.Join(dir, store.KeyFile)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// The whole command on Postgres: a dry run writes nothing, the copy is verified, a second run is
// refused, a migrated empty target only with -force. Secret values do not reach the output.
func TestStoreCopyCommandPostgres(t *testing.T) {
	pg := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN")
	if pg == "" {
		t.Skip("CHESHIRE_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	src := storetest.SQLite(t)
	fillHub(t, src)
	o := copyOptions{To: storetest.PostgresDSN(t, pg), SourceDSN: "sqlite:///data/cheshire/cheshire.db", KeyFile: "/data/cheshire/secret.key"}

	noSecrets := func(out string) {
		t.Helper()
		for _, v := range []string{"hass-secret-value", "spotify-secret-value", "header-secret-value", "pw-hash", "enc:v1:", "testpw"} {
			if strings.Contains(out, v) {
				t.Fatalf("output leaks %q:\n%s", v, out)
			}
		}
	}

	var out bytes.Buffer
	o.DryRun = true
	if err := storeCopy(ctx, src, storetest.Key, o, &out); err != nil {
		t.Fatal(err)
	}
	noSecrets(out.String())
	if !strings.Contains(out.String(), "would copy") || !strings.Contains(out.String(), "3 sealed, 3 decrypt") {
		t.Fatal(out.String())
	}
	if state, err := store.InspectTarget(ctx, o.To); err != nil || state.SchemaVersion != 0 {
		t.Fatalf("dry run touched the target: %+v %v", state, err)
	}

	out.Reset()
	o.DryRun = false
	if err := storeCopy(ctx, src, storetest.Key, o, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	noSecrets(out.String())
	for _, want := range []string{"users     1  1  same", "copied", "CHESHIRE_SECRET_KEY", "3 sealed, 3 decrypt"} {
		if !strings.Contains(strings.Join(strings.Fields(out.String()), " "), strings.Join(strings.Fields(want), " ")) {
			t.Fatalf("no %q in:\n%s", want, out.String())
		}
	}
	dst, err := store.Open(ctx, o.To, storetest.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	if v, ok, err := dst.Setting(ctx, "HASS_TOKEN"); err != nil || !ok || v != "hass-secret-value" {
		t.Fatal("secret in the copy", ok, err)
	}

	for _, force := range []bool{false, true} {
		o.Force = force
		if err := storeCopy(ctx, src, storetest.Key, o, &bytes.Buffer{}); !errors.Is(err, store.ErrTargetNotEmpty) {
			t.Fatalf("second copy, force=%v: %v", force, err)
		}
	}

	// The hub already started on the new database (schema present, no data): only with -force.
	empty := storetest.PostgresDSN(t, pg)
	migrated, err := store.Open(ctx, empty, storetest.Key)
	if err != nil {
		t.Fatal(err)
	}
	_ = migrated.Close()
	o.To, o.Force = empty, false
	if err := storeCopy(ctx, src, storetest.Key, o, &bytes.Buffer{}); !errors.Is(err, store.ErrTargetHasSchema) {
		t.Fatalf("migrated target without -force: %v", err)
	}
	o.Force = true
	if err := storeCopy(ctx, src, storetest.Key, o, &bytes.Buffer{}); err != nil {
		t.Fatalf("migrated target with -force: %v", err)
	}
}
