package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// The copy knows every table of the schema, and its write order does not break foreign keys.
func TestCopyTablesCoverSchema(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		have, err := s.tableNames(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for name := range have {
			if name != "schema_migrations" {
				got = append(got, name)
			}
		}
		if !sameSet(got, copyTables) {
			t.Fatalf("schema tables %v, copy knows %v", got, copyTables)
		}
		if s.dialect != SQLite {
			return
		}
		for i, table := range copyTables {
			rows, err := s.query(ctx, `SELECT "table" FROM pragma_foreign_key_list('`+table+`')`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var parent string
				if err := rows.Scan(&parent); err != nil {
					t.Fatal(err)
				}
				if j := slices.Index(copyTables, parent); j < 0 || j >= i {
					t.Errorf("%s references %s, which is copied later", table, parent)
				}
			}
			_ = rows.Close()
		}
	})
}

// fillStore puts a row (or more) into every table through the storage API: secrets of all three
// kinds, NULL columns, a voice BLOB, times in ms and a turn with a time in ns.
func fillStore(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 11, 3, 8, 30, 0, 123_000_000, time.UTC)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.InstallationID(ctx)
	must(err)
	must(s.SetMeta(ctx, "import.voices", "2026-11-01"))
	must(s.PutSetting(ctx, "HASS_TOKEN", "hass-secret-value", "u1"))
	must(s.PutSetting(ctx, "WEATHER_CITY", "Springfield", "u1"))
	must(s.SavePerson(ctx, Person{ID: "p1", Name: "Alice", Child: true, CreatedAt: at},
		&Voiceprint{Model: "ecapa-v2", Samples: 3, Embedding: []float32{0.5, -1.25, 3, 1e-7}}))
	must(s.SavePerson(ctx, Person{ID: "p2", Name: "Боб", CreatedAt: at}, nil))
	must(s.SetLastSeen(ctx, "p1", at.Add(time.Hour)))
	must(s.CreateUser(ctx, accounts.Account{ID: "u1", Username: "alice", DisplayName: "Алиса", Role: accounts.RoleAdmin,
		PasswordHash: "pw-hash", PersonID: "p1", CreatedAt: at, UpdatedAt: at}))
	must(s.CreateUser(ctx, accounts.Account{ID: "u2", Username: "bob", Role: accounts.RoleMember, CreatedAt: at, UpdatedAt: at}))
	must(s.LinkIdentity(ctx, accounts.Identity{Issuer: "https://idp.example.lan", Subject: "sub-2", UserID: "u2", Email: "b@example.lan"}))
	must(s.CreateSession(ctx, accounts.Session{IDHash: "sess-hash", UserID: "u1", CreatedAt: at, ExpiresAt: at.Add(24 * time.Hour),
		LastSeenAt: at, UserAgent: "test"}))
	must(s.CreateAPIToken(ctx, accounts.APIToken{ID: "t1", UserID: "u1", Name: "ha", TokenHash: "tok-hash", CreatedAt: at,
		ExpiresAt: at.Add(720 * time.Hour)}))
	must(s.ReplaceFacts(ctx, "p1", []Fact{{ID: "f1", Text: "любит чай", CreatedAt: at}, {ID: "f2", Text: "two", CreatedAt: at}}))
	must(s.ReplaceScheduleOwners(ctx, []ScheduleOwner{{DeviceID: "STATION-1", ScheduleID: "a1", PersonID: "p1", Kind: "alarm",
		Deadline: at.Add(2 * time.Hour), SetAt: at}}))
	must(s.ReplaceStations(ctx, []Station{{DeviceID: "STATION-1", Name: "Kitchen", Room: "kitchen", TokenHash: "st-hash"},
		{DeviceID: "STATION-2", Name: "Hall", TokenHash: "st-hash-2"}}))
	must(s.PutCredential(ctx, CredentialSpotifyRefresh, "spotify-refresh-value", at))
	must(s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{ID: "acc1", SpotifyUserID: "u1", DisplayName: "Глаша",
		DeviceName: "Cheshire · Глаша", PersonID: "p1", Default: true, RefreshToken: "spotify-account-refresh-value",
		CreatedAt: at, UpdatedAt: at}}))
	must(s.PutMCPServer(ctx, mcpreg.Server{ID: "notes", Transport: mcpreg.TransportHTTP, URL: "https://mcp.example.lan/mcp",
		Enabled: true, Headers: map[string]string{"Authorization": "Bearer header-secret-value"}}))
	must(s.PutMCPServer(ctx, mcpreg.Server{ID: "calc", Transport: mcpreg.TransportStdio, Command: "calc",
		Env: map[string]string{"KEY": "env-secret-value"}}))
	turns := make([]turnlog.Turn, 0, 700)
	for i := range 700 { // more than one INSERT batch
		tat := at.Add(time.Duration(i)*time.Second + 17*time.Nanosecond)
		turns = append(turns, turnlog.Turn{ID: turnlog.NewID(tat), At: tat, DeviceID: "STATION-1", Route: "llm", Outcome: "ok",
			SpeakerID: "p1", Text: "вопрос", Answer: "ответ"})
	}
	n, err := s.PutTurns(ctx, turns)
	must(err)
	if n != len(turns) {
		t.Fatalf("turns written %d", n)
	}
	// reports belong to internal/store/reportstore; the copy only sees a table.
	_, err = s.exec(ctx, `INSERT INTO reports (id, created_at, updated_at, station, source, status, title, body)
VALUES ('r1', ?, ?, 'Kitchen', 'voice', 'sent', 'Light did not turn on', 'body')`, at.UnixMilli(), at.UnixMilli())
	must(err)
}

func sqliteDSNIn(t *testing.T) string {
	return "sqlite://" + filepath.Join(t.TempDir(), "cheshire.db")
}

// copyInto copies everything from src into database dsn (opened with Open, like store copy) and checks it.
func copyInto(t *testing.T, src *Store, dsn string) *Store {
	t.Helper()
	ctx := context.Background()
	state, err := InspectTarget(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Check(false); err != nil {
		t.Fatal(err)
	}
	dst, err := Open(ctx, dsn, testKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dst.Close() })
	res, err := src.CopyTo(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tables) != len(copyTables) || res.Sequences != 0 {
		t.Fatalf("%+v", res)
	}
	v, err := VerifyCopy(ctx, src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Err(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range v.Tables {
		if tc.Source == 0 {
			t.Errorf("table %s left empty by fillStore", tc.Table)
		}
	}
	if v.Target.Sealed != 4 || v.Target.Broken != 0 {
		t.Fatalf("secrets %+v", v.Target)
	}
	return dst
}

// The copy reads through the storage API just like the source: values, times, voices, secrets.
func checkCopy(t *testing.T, src, dst *Store) {
	t.Helper()
	ctx := context.Background()
	if v, ok, err := dst.Setting(ctx, "HASS_TOKEN"); err != nil || !ok || v != "hass-secret-value" {
		t.Fatal("setting secret", ok, err)
	}
	if v, when, ok, err := dst.Credential(ctx, CredentialSpotifyRefresh); err != nil || !ok || v != "spotify-refresh-value" ||
		!when.Equal(time.Date(2026, 11, 3, 8, 30, 0, 123_000_000, time.UTC)) {
		t.Fatal("credential", when, ok, err)
	}
	servers, err := dst.ListMCPServers(ctx)
	if err != nil || len(servers) != 2 || servers[0].Headers["Authorization"] != "Bearer header-secret-value" ||
		servers[1].Env["KEY"] != "env-secret-value" {
		t.Fatalf("mcp servers %v", err)
	}
	sp, _ := src.ListPeople(ctx)
	dp, err := dst.ListPeople(ctx)
	if err != nil || len(dp) != len(sp) || !slices.Equal(dp[0].Voice.Embedding, sp[0].Voice.Embedding) ||
		!dp[0].LastSeenAt.Equal(sp[0].LastSeenAt) || !dp[0].Child {
		t.Fatalf("people %v", err)
	}
	su, _ := src.ListUsers(ctx)
	du, err := dst.ListUsers(ctx)
	if err != nil || !slices.EqualFunc(su, du, func(a, b accounts.Account) bool { return a == b }) {
		t.Fatalf("users %v", err)
	}
	if tok, err := dst.APITokenByHash(ctx, "tok-hash"); err != nil || tok.ID != "t1" || tok.ExpiresAt.IsZero() {
		t.Fatal("api token", err)
	}
	if s, err := dst.SessionByHash(ctx, "sess-hash"); err != nil || s.UserID != "u1" {
		t.Fatal("session", err)
	}
	sid, _ := src.InstallationID(ctx)
	if did, err := dst.InstallationID(ctx); err != nil || did != sid {
		t.Fatal("installation id", err)
	}
	st, _ := src.ListTurns(ctx, turnlog.Query{Limit: 5})
	dt, err := dst.ListTurns(ctx, turnlog.Query{Limit: 5})
	if err != nil || len(dt) != 5 || dt[0].ID != st[0].ID || !dt[0].At.Equal(st[0].At) {
		t.Fatalf("turns %v", err)
	}
}

func TestCopySQLiteToSQLite(t *testing.T) {
	src := openSQLite(t, testKey)
	fillStore(t, src)
	checkCopy(t, src, copyInto(t, src, sqliteDSNIn(t)))
}

// The full path the copy exists for: SQLite → Postgres (CHESHIRE_TEST_POSTGRES_DSN).
func TestCopySQLiteToPostgres(t *testing.T) {
	dsn := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("CHESHIRE_TEST_POSTGRES_DSN is not set")
	}
	src := openSQLite(t, testKey)
	fillStore(t, src)
	dst := copyInto(t, src, postgresSchemaDSN(t, dsn))
	checkCopy(t, src, dst)
	// Raw secret rows are the same bytes as in the source.
	for _, q := range []string{`SELECT value FROM settings WHERE key = 'HASS_TOKEN'`, `SELECT value FROM credentials`} {
		var a, b string
		if err := src.queryRow(context.Background(), q).Scan(&a); err != nil {
			t.Fatal(err)
		}
		if err := dst.queryRow(context.Background(), q).Scan(&b); err != nil {
			t.Fatal(err)
		}
		if a != b || !IsSealed(b) {
			t.Fatal("sealed value changed in the copy")
		}
	}
}

// targetDSNs returns empty targets: SQLite always, Postgres if available.
func eachTarget(t *testing.T, f func(t *testing.T, dsn string)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { f(t, sqliteDSNIn(t)) })
	if dsn := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) { f(t, postgresSchemaDSN(t, dsn)) })
	}
}

func TestCopyRefusals(t *testing.T) {
	eachTarget(t, func(t *testing.T, dsn string) {
		ctx := context.Background()
		// An empty database: copying is allowed without -force.
		state, err := InspectTarget(ctx, dsn)
		if err != nil || state.SchemaVersion != 0 || len(state.Tables) != 0 || state.Check(false) != nil {
			t.Fatalf("fresh target: %+v %v", state, err)
		}
		// Migrated but empty: only with -force.
		dst, err := Open(ctx, dsn, testKey)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = dst.Close() }()
		state, err = InspectTarget(ctx, dsn)
		if err != nil || state.SchemaVersion == 0 {
			t.Fatal(state, err)
		}
		if err := state.Check(false); !errors.Is(err, ErrTargetHasSchema) {
			t.Fatalf("migrated target without -force: %v", err)
		}
		if err := state.Check(true); err != nil {
			t.Fatalf("migrated empty target with -force: %v", err)
		}
		// With data: never, and CopyTo itself writes nothing over it.
		if err := dst.SetMeta(ctx, "installation_id", "other"); err != nil {
			t.Fatal(err)
		}
		state, err = InspectTarget(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		for _, force := range []bool{false, true} {
			err := state.Check(force)
			if !errors.Is(err, ErrTargetNotEmpty) || !strings.Contains(err.Error(), "meta 1") || strings.Contains(err.Error(), "other") {
				t.Fatalf("force=%v: %v", force, err)
			}
		}
		src := openSQLite(t, testKey)
		fillStore(t, src)
		if _, err := src.CopyTo(ctx, dst); !errors.Is(err, ErrTargetNotEmpty) {
			t.Fatalf("CopyTo into a non-empty target: %v", err)
		}
		counts, err := dst.Counts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range counts {
			if want := int64(0); c.Table == "meta" {
				want = 1
				if c.Rows != want {
					t.Fatalf("%s: %d", c.Table, c.Rows)
				}
			} else if c.Rows != want {
				t.Fatalf("refused copy wrote %d rows into %s", c.Rows, c.Table)
			}
		}
	})
}

// An error in the middle of a copy rolls everything back: the target stays empty.
func TestCopyRollsBackOnError(t *testing.T) {
	ctx := context.Background()
	src := openSQLite(t, testKey)
	fillStore(t, src)
	dst, err := Open(ctx, sqliteDSNIn(t), testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	// A column the source does not have: the turns table (the last one) will not copy.
	if _, err := dst.exec(ctx, `ALTER TABLE turns ADD COLUMN extra TEXT`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CopyTo(ctx, dst); err == nil || !strings.Contains(err.Error(), "columns differ") {
		t.Fatalf("copy with mismatched columns: %v", err)
	}
	state, err := inspect(ctx, &dst.Conn)
	if err != nil || len(state.NonEmpty()) != 0 {
		t.Fatalf("rolled back copy left rows: %+v %v", state.NonEmpty(), err)
	}
}

// A table the copy does not know stops it instead of being lost silently.
func TestCopyUnknownSourceTable(t *testing.T) {
	ctx := context.Background()
	src := openSQLite(t, testKey)
	fillStore(t, src)
	if _, err := src.exec(ctx, `CREATE TABLE future_things (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	dst, err := Open(ctx, sqliteDSNIn(t), testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	if _, err := src.CopyTo(ctx, dst); err == nil || !strings.Contains(err.Error(), "future_things") {
		t.Fatalf("unknown table: %v", err)
	}
}

// A secret sealed with another key is copied as is and counted the same on both sides.
func TestCheckSecretsOtherKey(t *testing.T) {
	ctx := context.Background()
	src := openSQLite(t, testKey)
	fillStore(t, src)
	sc, err := src.CheckSecrets(ctx)
	if err != nil || sc.Sealed != 4 || sc.Broken != 0 {
		t.Fatal(sc, err)
	}
	src.box, _ = NewSecretBox([]byte("fedcba9876543210fedcba9876543210"))
	sc, err = src.CheckSecrets(ctx)
	if err != nil || sc.Sealed != 4 || sc.Broken != 4 {
		t.Fatal(sc, err)
	}
	v := Verification{Source: sc, Target: SecretCheck{Sealed: 4}}
	if v.Err() == nil {
		t.Fatal("broken set differs, verification passed")
	}
}

// A column with its own sequence (a migration may add one): after a copy with explicit values the
// next number comes after the largest copied one.
func TestCopyFixesSequences(t *testing.T) {
	dsn := os.Getenv("CHESHIRE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("CHESHIRE_TEST_POSTGRES_DSN is not set")
	}
	ctx := context.Background()
	src := openSQLite(t, testKey)
	fillStore(t, src)
	if _, err := src.exec(ctx, `ALTER TABLE stations ADD COLUMN seq INTEGER NOT NULL DEFAULT 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.exec(ctx, `UPDATE stations SET seq = 40 + position`); err != nil {
		t.Fatal(err)
	}
	dst := openPostgres(t, dsn, testKey)
	if _, err := dst.exec(ctx, `ALTER TABLE stations ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY`); err != nil {
		t.Fatal(err)
	}
	res, err := src.CopyTo(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sequences != 1 {
		t.Fatalf("sequences %d", res.Sequences)
	}
	var next int64
	if err := dst.queryRow(ctx, `SELECT nextval(pg_get_serial_sequence('stations', 'seq'))`).Scan(&next); err != nil || next != 42 {
		t.Fatal(next, err)
	}
}
