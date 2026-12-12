// Package store keeps the hub's state in a database: settings, users and their sessions, people
// with their voices and memory, schedule marks, the station registry, integration tokens and the
// MCP server registry. The contract is docs/architecture.md §4.
//
// One database per hub, chosen by the DSN: a SQLite file by default (modernc.org/sqlite, pure Go,
// so the hub image builds without cgo), Postgres (pgx) if wanted. Both sit behind database/sql,
// without an ORM: SQL is written once with `?` placeholders and rewritten to `$n` for Postgres
// (rebind). The schema is embedded migrations with the same numbers for both dialects
// (migrate.go).
//
// Secrets (secret settings, integration tokens, env and headers of MCP servers) are stored
// encrypted with the hub key (secret.go); passwords, sessions and API tokens only as hashes.
//
// The repository is one file per aggregate. The methods are declared on Conn: both Store (each
// call is its own transaction when one is needed) and Tx use them (a one-off import writes a
// source in one transaction, legacy/).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"

	_ "github.com/jackc/pgx/v5/stdlib" // the "pgx" driver
	_ "modernc.org/sqlite"             // the "sqlite" driver
)

// ErrNotFound: no record. The same as internal/accounts': the login service (auth) recognises it without the storage.
var ErrNotFound = accounts.ErrNotFound

// Dialect is the kind of database behind the DSN.
type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

// querier is what *sql.DB and *sql.Tx have in common.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Conn is a database connection or a transaction: all repository methods are declared on it.
type Conn struct {
	q       querier
	db      *sql.DB // nil for a transaction's Conn
	dialect Dialect
	box     *SecretBox
	now     func() time.Time
}

// Store is an open database.
type Store struct {
	Conn
	dsnInfo string
}

// Tx is a transaction: the same methods as Store, all or nothing.
type Tx struct {
	Conn
}

// Open opens the database by DSN, applies migrations and returns the storage. key is the 32-byte
// secret key (LoadKey); nil means a storage without secrets (writing a secret is an error).
func Open(ctx context.Context, dsn string, key []byte) (*Store, error) {
	d, driver, conn, info, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	if d == SQLite {
		if err := prepareSQLiteFile(conn); err != nil {
			return nil, err
		}
		conn = sqliteDSN(conn)
	}
	db, err := sql.Open(driver, conn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", info, err)
	}
	switch d {
	case SQLite:
		// One writer per file: the hub is one replica, and a single connection removes
		// SQLITE_BUSY between its own queries. Inside a transaction all queries go through it.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.SetConnMaxLifetime(0)
	case Postgres:
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(4)
		db.SetConnMaxIdleTime(5 * time.Minute)
	}
	var box *SecretBox
	if key != nil {
		if box, err = NewSecretBox(key); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: connect %s: %w", info, err)
	}
	s := &Store{Conn: Conn{q: db, db: db, dialect: d, box: box, now: time.Now}, dsnInfo: info}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Data an SQL migration cannot move (re-encryption for a new location).
	if _, err := s.adoptSpotifyCredential(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: spotify account from the old token: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping reports whether the database answers (/healthz).
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Dialect returns the kind of database.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB and Rebind are for the repositories of the store's sub-packages (reportstore): they share the
// database and its `?` placeholders without adding methods to Conn.
func (s *Store) DB() *sql.DB { return s.db }

// Rebind turns `?` placeholders into the dialect's own (see rebind).
func (s *Store) Rebind(query string) string { return s.rebind(query) }

// Where describes the database for the log: the file path or the Postgres host, without the password.
func (s *Store) Where() string { return s.dsnInfo }

// HasSecrets reports whether there is a secret key.
func (c *Conn) HasSecrets() bool { return c.box != nil }

// InTx runs fn in one transaction: an error from fn rolls back.
func (s *Store) InTx(ctx context.Context, fn func(tx *Tx) error) error {
	return s.atomically(ctx, func(c *Conn) error { return fn(&Tx{Conn: *c}) })
}

// RollbackTx runs fn in a transaction that is rolled back in any case: a dry run (an import with
// -dry-run sees exactly what it would write and leaves nothing behind).
func (s *Store) RollbackTx(ctx context.Context, fn func(tx *Tx) error) error {
	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = sqlTx.Rollback() }()
	return fn(&Tx{Conn: Conn{q: sqlTx, dialect: s.dialect, box: s.box, now: s.now}})
}

// atomically runs fn in one transaction: for Store a new one, for Tx the same.
func (c *Conn) atomically(ctx context.Context, fn func(c *Conn) error) error {
	if c.db == nil {
		return fn(c)
	}
	sqlTx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	if err := fn(&Conn{q: sqlTx, dialect: c.dialect, box: c.box, now: c.now}); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

func (c *Conn) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.q.ExecContext(ctx, c.rebind(query), args...)
}

func (c *Conn) query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.q.QueryContext(ctx, c.rebind(query), args...)
}

func (c *Conn) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return c.q.QueryRowContext(ctx, c.rebind(query), args...)
}

// rowScanner is a query row: *sql.Row or *sql.Rows.
type rowScanner = interface{ Scan(...any) error }

// queryAll returns the query rows, each through scan, in query order; nil if there are none. A
// scan error cuts the list (nil and the error); a read error after rows comes with what was read.
func queryAll[T any](ctx context.Context, c *Conn, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := c.query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// rebind turns `?` into `$1, $2, …` for Postgres. In the storage SQL `?` appears only as a
// placeholder: there are no string literals with it.
func (c *Conn) rebind(query string) string {
	if c.dialect != Postgres || !strings.Contains(query, "?") {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// DialectOf returns the kind of database behind the DSN (before opening: it decides where the secret key comes from).
func DialectOf(dsn string) (Dialect, error) {
	d, _, _, _, err := parseDSN(dsn)
	return d, err
}

// parseDSN returns the dialect, the driver name, the driver's connection string and a description for the log.
func parseDSN(dsn string) (d Dialect, driver, conn, info string, err error) {
	dsn = strings.TrimSpace(dsn)
	switch {
	case strings.HasPrefix(dsn, "sqlite://"):
		path := strings.TrimPrefix(dsn, "sqlite://")
		if path == "" {
			return "", "", "", "", errors.New("CHESHIRE_DATABASE_URL: sqlite:// needs a file path")
		}
		return SQLite, "sqlite", path, "sqlite " + path, nil
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		return Postgres, "pgx", dsn, "postgres " + redactDSN(dsn), nil
	case dsn == "":
		return "", "", "", "", errors.New("CHESHIRE_DATABASE_URL is empty")
	}
	// The value may carry a password: only the scheme goes into the error.
	scheme, _, _ := strings.Cut(dsn, ":")
	return "", "", "", "", fmt.Errorf("CHESHIRE_DATABASE_URL: unknown scheme %q, want sqlite:// or postgres://", scheme)
}

// redactDSN returns the Postgres host and database without login and password.
func redactDSN(dsn string) string {
	rest := dsn[strings.Index(dsn, "://")+3:]
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		rest = rest[:q]
	}
	return rest
}

// prepareSQLiteFile creates the database directory and file readable only by the hub: the database holds people's voices.
func prepareSQLiteFile(path string) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("store: data directory: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("store: database file: %w", err)
	}
	return f.Close()
}

// sqliteDSN is the file with the hub's pragmas: WAL (reads do not wait for writes), waiting for a
// lock instead of SQLITE_BUSY, foreign keys (cascades from people), synchronous=NORMAL (with WAL,
// no loss when the process crashes) and BEGIN IMMEDIATE (a transaction takes the write lock at
// once, with no deadlock on upgrade).
func sqliteDSN(path string) string {
	return "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
}

// ms is the time in Unix milliseconds; zero gives 0.
func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// nullMS is the time for a NULL column: zero gives NULL.
func nullMS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

// fromMS converts back; 0 gives the zero time.
func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

func fromNullMS(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return fromMS(v.Int64)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
