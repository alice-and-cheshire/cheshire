package store

// migrate.go: the database schema: embedded SQL files migrations/<dialect>/NNNN_name.sql with the
// same numbers for both dialects (a test checks this). They are applied at startup in order, each
// in its own transaction, forward only. A database newer than the binary (it has a number the
// binary does not know) stops the hub: a silent schema rollback would lose the newer version's data.

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
)

//go:embed migrations
var migrationsFS embed.FS

// migration is one schema file.
type migration struct {
	version int
	name    string
	sql     string
}

// migrations returns the dialect's files by number.
func migrations(d Dialect) ([]migration, error) {
	dir := path.Join("migrations", string(d))
	entries, err := fs.ReadDir(migrationsFS, dir)
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !ok || err != nil || v <= 0 {
			return nil, fmt.Errorf("store: migration %s/%s: want NNNN_name.sql", d, name)
		}
		data, err := fs.ReadFile(migrationsFS, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: name, sql: string(data)})
	}
	slices.SortFunc(out, func(a, b migration) int { return a.version - b.version })
	for i := 1; i < len(out); i++ {
		if out[i].version == out[i-1].version {
			return nil, fmt.Errorf("store: two %s migrations numbered %d", d, out[i].version)
		}
	}
	return out, nil
}

// SchemaVersion returns the number of the last applied migration.
func (c *Conn) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := c.queryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at BIGINT NOT NULL
)`); err != nil {
		return fmt.Errorf("store: schema_migrations: %w", err)
	}
	all, err := migrations(s.dialect)
	if err != nil {
		return err
	}
	cur, err := s.SchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("store: schema version: %w", err)
	}
	if latest := all[len(all)-1].version; cur > latest {
		return fmt.Errorf("store: database schema %d is newer than this hub (%d): run a newer hub or restore a backup", cur, latest)
	}
	for _, m := range all {
		if m.version <= cur {
			continue
		}
		err := s.InTx(ctx, func(tx *Tx) error {
			for _, stmt := range splitStatements(m.sql) {
				if _, err := tx.exec(ctx, stmt); err != nil {
					return fmt.Errorf("%w\n%s", err, stmt)
				}
			}
			_, err := tx.exec(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, m.version, ms(tx.now()))
			return err
		})
		if err != nil {
			return fmt.Errorf("store: migration %s/%s: %w", s.dialect, m.name, err)
		}
	}
	return nil
}

// splitStatements splits a migration file into statements: ";" at the end of a line. "--"
// comments are dropped. pgx in the extended protocol accepts one statement at a time.
func splitStatements(src string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			stmt := strings.TrimSuffix(strings.TrimSpace(cur.String()), ";")
			out = append(out, stmt)
			cur.Reset()
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}
