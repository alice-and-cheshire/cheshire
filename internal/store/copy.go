package store

// copy.go: moving the whole hub database into another one (cheshire-hub store copy; usually SQLite
// → Postgres). Rows move as they are: primary keys, times, hashes and encrypted values byte for
// byte. There is nothing to re-encrypt: the secret format ("enc:v1:" + base64, secret.go) is the
// same in both dialects, and the AAD is the value's location ("settings/HASS_TOKEN"), not the
// database, so the same key opens them in the target too.
//
// The target is accepted only when empty: the copy merges and overwrites nothing. The whole write
// is one target transaction, and the source is read in one snapshot.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// copyTables are the schema tables in an order safe for foreign keys: people before users and
// everything that refers to people; users before sessions, tokens and OIDC links.
// schema_migrations is not copied: the target migrates itself (Open) and keeps its own rows.
var copyTables = []string{
	"meta", "settings", "people", "users", "user_identities", "sessions", "api_tokens",
	"voiceprints", "memory_facts", "schedule_owners", "stations", "credentials", "mcp_servers", "turns",
	"spotify_accounts", "reports", // spotify_accounts after people: person_id refers to a person
}

// copyBatchParams is the number of values per INSERT: Postgres allows 65535 parameters per statement.
const copyBatchParams = 4000

// TableCount is a table and its row count.
type TableCount struct {
	Table string
	Rows  int64
}

var (
	// ErrTargetNotEmpty: the target already has data; the copy neither merges nor overwrites it.
	ErrTargetNotEmpty = errors.New("target database already has data")
	// ErrTargetHasSchema: the target is already migrated (the hub ran on it, or a previous copy
	// failed after the migrations); the tables are empty, and copying into it needs an explicit -force.
	ErrTargetHasSchema = errors.New("target database already has a schema")
)

// TargetState is what the target already holds, read without writing.
type TargetState struct {
	// Where describes the database for output: host and database name, without login and password.
	Where string
	// SchemaVersion is the number of the target's last migration; 0 means no schema.
	SchemaVersion int
	// Tables are the rows of the copy's tables the target already has.
	Tables []TableCount
}

// NonEmpty returns the target tables that have rows.
func (t TargetState) NonEmpty() []TableCount {
	var out []TableCount
	for _, c := range t.Tables {
		if c.Rows > 0 {
			out = append(out, c)
		}
	}
	return out
}

// Check reports whether copying is allowed: never into a target with data; into a migrated empty one only with force.
func (t TargetState) Check(force bool) error {
	if ne := t.NonEmpty(); len(ne) > 0 {
		return fmt.Errorf("%w (%s): store copy never merges or overwrites", ErrTargetNotEmpty, formatCounts(ne))
	}
	if t.SchemaVersion > 0 && !force {
		return fmt.Errorf("%w (version %d, every table empty): use -force to copy into it", ErrTargetHasSchema, t.SchemaVersion)
	}
	return nil
}

func formatCounts(cs []TableCount) string {
	parts := make([]string, len(cs))
	for i, c := range cs {
		parts[i] = fmt.Sprintf("%s %d", c.Table, c.Rows)
	}
	return strings.Join(parts, ", ")
}

// InspectTarget returns the state of database dsn without migrations and without writing: checking
// the target before Open migrates it (migrations are writes too, and a dry run does not do them).
func InspectTarget(ctx context.Context, dsn string) (TargetState, error) {
	d, driver, conn, info, err := parseDSN(dsn)
	if err != nil {
		return TargetState{}, err
	}
	if d == SQLite {
		conn = sqliteDSN(conn)
	}
	db, err := sql.Open(driver, conn)
	if err != nil {
		return TargetState{}, fmt.Errorf("store: open %s: %w", info, err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		return TargetState{}, fmt.Errorf("store: connect %s: %w", info, err)
	}
	st, err := inspect(ctx, &Conn{q: db, db: db, dialect: d})
	st.Where = info
	return st, err
}

func inspect(ctx context.Context, c *Conn) (TargetState, error) {
	have, err := c.tableNames(ctx)
	if err != nil {
		return TargetState{}, err
	}
	var st TargetState
	if have["schema_migrations"] {
		if st.SchemaVersion, err = c.SchemaVersion(ctx); err != nil {
			return st, fmt.Errorf("store: schema version: %w", err)
		}
	}
	for _, t := range copyTables {
		if !have[t] {
			continue
		}
		n, err := c.countRows(ctx, t)
		if err != nil {
			return st, err
		}
		st.Tables = append(st.Tables, TableCount{Table: t, Rows: n})
	}
	return st, nil
}

// tableNames returns the database tables (for Postgres, those of the current search_path schema).
func (c *Conn) tableNames(ctx context.Context) (map[string]bool, error) {
	q := `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`
	if c.dialect == Postgres {
		q = `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`
	}
	rows, err := c.query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: list tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// countRows returns the number of rows in a table (the name only ever comes from copyTables).
func (c *Conn) countRows(ctx context.Context, table string) (int64, error) {
	var n int64
	if err := c.queryRow(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count %s: %w", table, err)
	}
	return n, nil
}

// Counts returns the rows of each copy table, in copyTables order.
func (c *Conn) Counts(ctx context.Context) ([]TableCount, error) {
	out := make([]TableCount, 0, len(copyTables))
	for _, t := range copyTables {
		n, err := c.countRows(ctx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, TableCount{Table: t, Rows: n})
	}
	return out, nil
}

// checkKnownTables checks that the database has no tables the copy does not know: otherwise a
// migration that added a table without a line in copyTables would silently leave its data in the
// source.
func (c *Conn) checkKnownTables(ctx context.Context) error {
	have, err := c.tableNames(ctx)
	if err != nil {
		return err
	}
	var unknown []string
	for t := range have {
		if t != "schema_migrations" && !slices.Contains(copyTables, t) {
			unknown = append(unknown, t)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return fmt.Errorf("store copy: source has tables it does not know how to copy: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// CopyResult is the outcome of a copy.
type CopyResult struct {
	// Tables are the rows written, per table in write order.
	Tables []TableCount
	// Sequences is the number of the target's sequences and identity columns set after the write.
	Sequences int
}

// CopyTo copies all rows of s into dst in one dst transaction; the source is read in one snapshot.
// dst must be opened by Open (migrated) with the same schema version and be empty; this is checked
// again inside the transaction.
func (s *Store) CopyTo(ctx context.Context, dst *Store) (CopyResult, error) {
	var res CopyResult
	sv, err := s.SchemaVersion(ctx)
	if err != nil {
		return res, fmt.Errorf("store: source schema version: %w", err)
	}
	dv, err := dst.SchemaVersion(ctx)
	if err != nil {
		return res, fmt.Errorf("store: target schema version: %w", err)
	}
	if sv != dv {
		return res, fmt.Errorf("store copy: source schema %d, target schema %d: open both with the same hub", sv, dv)
	}
	err = s.RollbackTx(ctx, func(stx *Tx) error {
		if err := stx.checkKnownTables(ctx); err != nil {
			return err
		}
		return dst.InTx(ctx, func(dtx *Tx) (err error) {
			res, err = copyAll(ctx, &stx.Conn, dtx)
			return err
		})
	})
	return res, err
}

// copyAll copies all copy tables from src into the empty dtx and checks the rows. On error the
// result holds the tables written before it.
func copyAll(ctx context.Context, src *Conn, dtx *Tx) (res CopyResult, err error) {
	state, err := inspect(ctx, &dtx.Conn)
	if err != nil {
		return res, err
	}
	if err := state.Check(true); err != nil {
		return res, err
	}
	identity, err := dtx.identityColumns(ctx)
	if err != nil {
		return res, err
	}
	for _, t := range copyTables {
		n, err := copyCounted(ctx, src, &dtx.Conn, t, len(identity[t]) > 0)
		if err != nil {
			return res, err
		}
		res.Tables = append(res.Tables, TableCount{Table: t, Rows: n})
	}
	res.Sequences, err = dtx.fixSequences(ctx, identity)
	return res, err
}

// copyCounted runs copyTable and checks that rows in the source, written, and now in the target are equal.
func copyCounted(ctx context.Context, src, dst *Conn, table string, identity bool) (int64, error) {
	n, err := copyTable(ctx, src, dst, table, identity)
	if err != nil {
		return 0, fmt.Errorf("store copy: %s: %w", table, err)
	}
	want, err := src.countRows(ctx, table)
	if err != nil {
		return 0, err
	}
	got, err := dst.countRows(ctx, table)
	if err != nil {
		return 0, err
	}
	if n != want || got != want {
		return 0, fmt.Errorf("store copy: %s: source %d rows, copied %d, target has %d", table, want, n, got)
	}
	return n, nil
}

// columns returns the table's columns in schema order.
func (c *Conn) columns(ctx context.Context, table string) ([]string, error) {
	rows, err := c.query(ctx, `SELECT * FROM `+table+` LIMIT 0`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for i := range cols {
		cols[i] = strings.ToLower(cols[i])
	}
	return cols, nil
}

// copyTable copies the table's rows in batches of multi-row INSERTs; columns go by name, and the
// target must have exactly as many.
func copyTable(ctx context.Context, src, dst *Conn, table string, identity bool) (int64, error) {
	cols, err := src.columns(ctx, table)
	if err != nil {
		return 0, err
	}
	dcols, err := dst.columns(ctx, table)
	if err != nil {
		return 0, err
	}
	if !sameSet(cols, dcols) {
		return 0, fmt.Errorf("columns differ: source %v, target %v", cols, dcols)
	}
	list := strings.Join(cols, ", ")
	rows, err := src.query(ctx, `SELECT `+list+` FROM `+table)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()

	perInsert := max(1, copyBatchParams/len(cols))
	tuple := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ") + ")"
	override := ""
	if identity && dst.dialect == Postgres {
		override = " OVERRIDING SYSTEM VALUE"
	}
	args := make([]any, 0, perInsert*len(cols))
	var n int64
	flush := func() error {
		if len(args) == 0 {
			return nil
		}
		k := len(args) / len(cols)
		q := `INSERT INTO ` + table + ` (` + list + `)` + override + ` VALUES ` +
			strings.TrimSuffix(strings.Repeat(tuple+", ", k), ", ")
		if _, err := dst.exec(ctx, q, args...); err != nil {
			return err
		}
		n += int64(k)
		args = args[:0]
		return nil
	}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return n, err
		}
		args = append(args, vals...)
		if len(args) >= perInsert*len(cols) {
			if err := flush(); err != nil {
				return n, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return n, err
	}
	return n, flush()
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// identityColumns returns the target columns with their own sequence (serial or identity), per copy
// table. The current schema has none (all keys are text or composite), but a column added by a
// migration would hand out a taken number after a copy with explicit keys.
func (c *Conn) identityColumns(ctx context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	if c.dialect != Postgres {
		return out, nil
	}
	rows, err := c.query(ctx, `SELECT table_name, column_name FROM information_schema.columns
WHERE table_schema = current_schema() AND (is_identity = 'YES' OR column_default LIKE 'nextval(%')
ORDER BY table_name, column_name`)
	if err != nil {
		return nil, fmt.Errorf("store: identity columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t, col string
		if err := rows.Scan(&t, &col); err != nil {
			return nil, err
		}
		if slices.Contains(copyTables, t) {
			out[t] = append(out[t], col)
		}
	}
	return out, rows.Err()
}

// fixSequences moves the sequence of each such column past the largest copied value; returns how
// many were set.
func (c *Conn) fixSequences(ctx context.Context, identity map[string][]string) (int, error) {
	n := 0
	for _, t := range copyTables {
		for _, col := range identity[t] {
			if _, err := c.exec(ctx, `SELECT setval(pg_get_serial_sequence(?, ?), COALESCE((SELECT MAX(`+col+`) FROM `+t+`), 0) + 1, false)`,
				t, col); err != nil {
				return n, fmt.Errorf("store copy: sequence of %s.%s: %w", t, col, err)
			}
			n++
		}
	}
	return n, nil
}
