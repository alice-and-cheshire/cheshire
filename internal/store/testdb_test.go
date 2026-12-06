package store

// testdb_test.go: every storage test runs on SQLite always and on Postgres if
// CHESHIRE_TEST_POSTGRES_DSN is set (`docker run -e POSTGRES_PASSWORD=… -p 5432:5432 postgres:17` is
// enough). A Postgres test gets its own schema (search_path) and drops it afterwards.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

// eachDB runs f on every available database.
func eachDB(t *testing.T, f func(t *testing.T, s *Store)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { f(t, openSQLite(t, testKey)) })
	if dsn := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) { f(t, openPostgres(t, dsn, testKey)) })
	}
}

func openSQLite(t *testing.T, key []byte) *Store {
	t.Helper()
	s, err := Open(context.Background(), "sqlite://"+filepath.Join(t.TempDir(), "cheshire.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// postgresSchemaDSN returns the DSN of the test database with its own schema; the schema is dropped in Cleanup.
func postgresSchemaDSN(t *testing.T, dsn string) string {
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

func openPostgres(t *testing.T, dsn string, key []byte) *Store {
	t.Helper()
	s, err := Open(context.Background(), postgresSchemaDSN(t, dsn), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
