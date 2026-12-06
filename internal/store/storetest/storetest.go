// Package storetest provides a storage for other packages' tests: SQLite in a temp directory
// always, and Postgres if CHESHIRE_TEST_POSTGRES_DSN is set (each test gets its own schema, dropped
// after it).
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// Key is the secret key of the tests.
var Key = []byte("0123456789abcdef0123456789abcdef")

// Each runs f on every available database.
func Each(t *testing.T, f func(t *testing.T, s *store.Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { f(t, SQLite(t)) })
	if dsn := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) { f(t, Postgres(t, dsn)) })
	}
}

// SQLite returns a fresh database in t.TempDir().
func SQLite(t *testing.T) *store.Store {
	t.Helper()
	return open(t, "sqlite://"+filepath.Join(t.TempDir(), "cheshire.db"))
}

// Postgres returns a fresh schema in database dsn.
func Postgres(t *testing.T, dsn string) *store.Store {
	t.Helper()
	return open(t, PostgresDSN(t, dsn))
}

// PostgresDSN returns the DSN of a fresh empty schema in database dsn (without migrations): a target for store copy.
func PostgresDSN(t *testing.T, dsn string) string {
	t.Helper()
	var b [6]byte
	_, _ = rand.Read(b[:])
	schema := "cheshire_test_" + hex.EncodeToString(b[:])
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close()
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func open(t *testing.T, dsn string) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), dsn, Key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
