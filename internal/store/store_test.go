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
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// The migration numbers of both dialects match: there is one schema. That the storage implements
// all login ports (auth.Backend) is checked by the build where they are wired: cmd/cheshire-hub
// (authBackend) and the auth tests; store itself does not know the login service.
func TestMigrationsMatch(t *testing.T) {
	lite, err := migrations(SQLite)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := migrations(Postgres)
	if err != nil {
		t.Fatal(err)
	}
	num := func(ms []migration) []int {
		var out []int
		for _, m := range ms {
			out = append(out, m.version)
		}
		return out
	}
	if len(lite) == 0 || !slices.Equal(num(lite), num(pg)) {
		t.Fatalf("sqlite %v, postgres %v", num(lite), num(pg))
	}
	// And the tables are the same: an identical list of CREATE TABLE.
	tables := func(ms []migration) []string {
		var out []string
		for _, m := range ms {
			for _, st := range splitStatements(m.sql) {
				if f := strings.Fields(st); len(f) > 2 && f[0] == "CREATE" && f[1] == "TABLE" {
					out = append(out, f[2])
				}
			}
		}
		return out
	}
	if !slices.Equal(tables(lite), tables(pg)) {
		t.Fatalf("tables differ: %v vs %v", tables(lite), tables(pg))
	}
}

func TestRebind(t *testing.T) {
	c := &Conn{dialect: Postgres}
	if got := c.rebind(`SELECT a FROM t WHERE x = ? AND y = ?`); got != `SELECT a FROM t WHERE x = $1 AND y = $2` {
		t.Fatal(got)
	}
	c.dialect = SQLite
	if got := c.rebind(`x = ?`); got != `x = ?` {
		t.Fatal(got)
	}
}

func TestParseDSN(t *testing.T) {
	for _, c := range []struct {
		dsn  string
		d    Dialect
		info string
	}{
		{"sqlite:///data/cheshire/cheshire.db", SQLite, "sqlite /data/cheshire/cheshire.db"},
		{"postgres://u:secret@db.example.lan:5432/cheshire?sslmode=disable", Postgres, "postgres db.example.lan:5432/cheshire"},
		{"postgresql://db.example.lan/cheshire", Postgres, "postgres db.example.lan/cheshire"},
	} {
		d, _, _, info, err := parseDSN(c.dsn)
		if err != nil || d != c.d || info != c.info {
			t.Errorf("%s: %v %q %v", c.dsn, d, info, err)
		}
	}
	for _, bad := range []string{"", "mysql://u:secret@x/db", "sqlite://"} {
		_, _, _, _, err := parseDSN(bad)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// Opening again does not touch the schema; a database newer than the binary does not open.
func TestMigrateIdempotentAndNewer(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		v, err := s.SchemaVersion(ctx)
		if err != nil || v < 1 {
			t.Fatal(v, err)
		}
		if err := s.migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.exec(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, 9999, 1); err != nil {
			t.Fatal(err)
		}
		if err := s.migrate(ctx); err == nil || !strings.Contains(err.Error(), "newer") {
			t.Fatalf("newer schema: %v", err)
		}
	})
}

func TestSecretBox(t *testing.T) {
	b, err := NewSecretBox(testKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.Seal("settings/HASS_TOKEN", "s3cr3t")
	if err != nil || !IsSealed(sealed) || strings.Contains(sealed, "s3cr3t") {
		t.Fatal(sealed, err)
	}
	if v, err := b.Open("settings/HASS_TOKEN", sealed); err != nil || v != "s3cr3t" {
		t.Fatal(v, err)
	}
	// A value moved to another row does not decrypt.
	if _, err := b.Open("settings/MQTT_PASSWORD", sealed); !errors.Is(err, ErrUndecryptable) {
		t.Fatal(err)
	}
	other, _ := NewSecretBox([]byte("fedcba9876543210fedcba9876543210"))
	if _, err := other.Open("settings/HASS_TOKEN", sealed); !errors.Is(err, ErrUndecryptable) {
		t.Fatal(err)
	}
	if _, err := NewSecretBox([]byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestLoadKey(t *testing.T) {
	dir := t.TempDir()
	key, created, err := LoadKey("", dir, SQLite)
	if err != nil || !created || len(key) != 32 {
		t.Fatal(key, created, err)
	}
	fi, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	again, created, err := LoadKey("", dir, SQLite)
	if err != nil || created || string(again) != string(key) {
		t.Fatal("key from the file is not the same", err)
	}
	if _, _, err := LoadKey("", t.TempDir(), Postgres); err == nil {
		t.Fatal("postgres without CHESHIRE_SECRET_KEY")
	}
	env, _, err := LoadKey("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "", Postgres)
	if err != nil || string(env) != string(testKey) {
		t.Fatal(env, err)
	}
	if _, _, err := LoadKey("bm90MzJieXRlcw==", "", SQLite); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestSettingsStore(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		if err := s.PutSetting(ctx, "HASS_TOKEN", "tok-1", "u1"); err != nil {
			t.Fatal(err)
		}
		if err := s.PutSetting(ctx, "WEATHER_CITY", "Springfield", "u1"); err != nil {
			t.Fatal(err)
		}
		var raw string
		if err := s.queryRow(ctx, `SELECT value FROM settings WHERE key = ?`, "HASS_TOKEN").Scan(&raw); err != nil || !IsSealed(raw) {
			t.Fatalf("secret stored in plain text: %q %v", raw, err)
		}
		snap, broken, err := s.Settings(ctx)
		if err != nil || len(broken) != 0 || snap["HASS_TOKEN"] != "tok-1" || snap["WEATHER_CITY"] != "Springfield" {
			t.Fatal(snap, broken, err)
		}
		// Another key: the secret is "not set", the rest reads.
		s.box, _ = NewSecretBox([]byte("fedcba9876543210fedcba9876543210"))
		snap, broken, err = s.Settings(ctx)
		if err != nil || !slices.Equal(broken, []string{"HASS_TOKEN"}) || snap["WEATHER_CITY"] != "Springfield" {
			t.Fatal(snap, broken, err)
		}
		if _, ok := snap["HASS_TOKEN"]; ok {
			t.Fatal("undecrypted secret in the snapshot")
		}
		if err := s.DeleteSetting(ctx, "WEATHER_CITY"); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := s.Setting(ctx, "WEATHER_CITY"); ok {
			t.Fatal("not deleted")
		}
	})
}

func TestSourcePrecedence(t *testing.T) {
	env := settings.Map{"WEATHER_CITY": "Env City", "LISTEN_ADDR": ":1"}
	stored := settings.Map{"WEATHER_CITY": "Stored", "HASS_URL": "http://ha.example.lan", "LISTEN_ADDR": ":2", "MQTT_BROKER": "  "}
	src := Source(env, stored)
	if got := settings.String(src, "WEATHER_CITY", ""); got != "Env City" {
		t.Fatalf("the environment wins: %q", got)
	}
	if got := settings.String(src, "HASS_URL", ""); got != "http://ha.example.lan" {
		t.Fatalf("from the database: %q", got)
	}
	if got := settings.String(src, "LISTEN_ADDR", ""); got != ":1" {
		t.Fatal(got)
	}
	if got := settings.String(Source(nil, stored), "LISTEN_ADDR", "def"); got != "def" {
		t.Fatalf("bootstrap from the database: %q", got)
	}
	if settings.Has(src, "MQTT_BROKER") {
		t.Fatal("spaces in the database are not a value")
	}
	// An MCP registry with a stdio command is not read from the database: that is a shell on the hub's machine.
	stdio := settings.Map{"CHESHIRE_MCP_SERVERS": `[{"id":"x","transport":"stdio","command":"/bin/sh"}]`, "CHESHIRE_MCP_UI_STDIO": "true"}
	for key := range stdio {
		if settings.Has(Source(nil, stdio), key) {
			t.Fatalf("%s from the database", key)
		}
	}
	if !settings.Has(Source(settings.Map{"CHESHIRE_MCP_UI_STDIO": "true"}, nil), "CHESHIRE_MCP_UI_STDIO") {
		t.Fatal("not read from the environment")
	}
}

func TestUsersSessionsTokens(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		if err := s.SavePerson(ctx, Person{ID: "p1", Name: "Alice"}, nil); err != nil {
			t.Fatal(err)
		}
		u := accounts.Account{ID: "u1", Username: " Alice ", Role: accounts.RoleAdmin, PasswordHash: "h", PersonID: "p1"}
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateUser(ctx, accounts.Account{ID: "u2", Username: "ALICE", Role: accounts.RoleMember}); !errors.Is(err, ErrConflict) {
			t.Fatalf("the same name in another case: %v", err)
		}
		got, err := s.UserByName(ctx, "alice")
		if err != nil || got.ID != "u1" || got.Username != "alice" || got.PersonID != "p1" || got.Role != accounts.RoleAdmin {
			t.Fatal(got, err)
		}
		if _, err := s.UserByID(ctx, "nope"); !errors.Is(err, accounts.ErrNotFound) {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		if err := s.CreateSession(ctx, accounts.Session{IDHash: "sh", UserID: "u1", CreatedAt: now, ExpiresAt: now.Add(time.Hour), LastSeenAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateAPIToken(ctx, accounts.APIToken{ID: "t1", UserID: "u1", Name: "ha", TokenHash: "th", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if tok, err := s.APITokenByHash(ctx, "th"); err != nil || tok.ID != "t1" || !tok.ExpiresAt.IsZero() {
			t.Fatal(tok, err)
		}
		if err := s.LinkIdentity(ctx, accounts.Identity{Issuer: "https://idp.example.lan", Subject: "sub", UserID: "u1", Email: "a@example.lan"}); err != nil {
			t.Fatal(err)
		}
		if id, err := s.IdentityByKey(ctx, "https://idp.example.lan", "sub"); err != nil || id.UserID != "u1" {
			t.Fatal(id, err)
		}
		// The person was forgotten: the user's link is gone, the user remains.
		if err := s.DeletePerson(ctx, "p1"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, "u1"); got.PersonID != "" {
			t.Fatalf("link to a deleted person: %+v", got)
		}
		if n, err := s.DeleteExpiredSessions(ctx, now.Add(2*time.Hour)); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		// The user was deleted: so were their tokens and links.
		if err := s.DeleteUser(ctx, "u1"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.APITokenByHash(ctx, "th"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := s.IdentityByKey(ctx, "https://idp.example.lan", "sub"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestPeopleMemoryOwners(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		created := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
		emb := []float32{0.5, -1.25, 3, 1e-7}
		if err := s.SavePerson(ctx, Person{ID: "p1", Name: "Alice", Child: true, CreatedAt: created},
			&Voiceprint{Model: "ecapa-v2", Samples: 3, Embedding: emb}); err != nil {
			t.Fatal(err)
		}
		if err := s.SavePerson(ctx, Person{ID: "p2", Name: "Bob"}, nil); err != nil {
			t.Fatal(err)
		}
		seen := created.Add(time.Hour)
		if err := s.SetLastSeen(ctx, "p1", seen); err != nil {
			t.Fatal(err)
		}
		people, err := s.ListPeople(ctx)
		if err != nil || len(people) != 2 {
			t.Fatal(people, err)
		}
		a := people[0]
		if a.ID != "p1" || !a.Child || !a.CreatedAt.Equal(created) || !a.LastSeenAt.Equal(seen) || a.Voice == nil ||
			!slices.Equal(a.Voice.Embedding, emb) || a.Voice.Model != "ecapa-v2" || a.Voice.Samples != 3 {
			t.Fatalf("%+v %+v", a, a.Voice)
		}
		if people[1].Voice != nil {
			t.Fatal("voice for a person without a voice")
		}
		// Saving again does not reset last_seen; the voice can be removed.
		if err := s.SavePerson(ctx, Person{ID: "p1", Name: "Alice B", CreatedAt: created}, nil); err != nil {
			t.Fatal(err)
		}
		people, _ = s.ListPeople(ctx)
		if people[0].Name != "Alice B" || people[0].Voice != nil || !people[0].LastSeenAt.Equal(seen) {
			t.Fatalf("%+v", people[0])
		}

		facts := []Fact{{ID: "f10", Text: "ten", CreatedAt: created}, {ID: "f2", Text: "two", CreatedAt: created},
			{ID: "f1", Text: "one", CreatedAt: created.Add(-time.Minute)}}
		if err := s.ReplaceFacts(ctx, "p1", facts); err != nil {
			t.Fatal(err)
		}
		all, err := s.AllFacts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, f := range all["p1"] {
			ids = append(ids, f.ID)
		}
		if !slices.Equal(ids, []string{"f1", "f2", "f10"}) {
			t.Fatalf("fact order: %v", ids)
		}
		if err := s.ReplaceFacts(ctx, "nobody", facts[:1]); err == nil {
			t.Fatal("fact without a person written")
		}

		owners := []ScheduleOwner{
			{DeviceID: "STATION-1", ScheduleID: "t1", PersonID: "p1", Kind: "timer", Deadline: seen, SetAt: created},
			{DeviceID: "STATION-1", ScheduleID: "t2", PersonID: "ghost", Kind: "alarm", Deadline: seen, SetAt: created},
			{DeviceID: "STATION-2", ScheduleID: "r1", PersonID: "p2", Kind: "reminder", Deadline: seen, SetAt: created},
		}
		if err := s.ReplaceScheduleOwners(ctx, owners); err != nil {
			t.Fatal(err)
		}
		got, err := s.ScheduleOwners(ctx)
		if err != nil || len(got) != 2 || got[0] != owners[0] || got[1] != owners[2] {
			t.Fatalf("%+v %v", got, err)
		}
		// The person was forgotten: voice, facts and marks went by cascade.
		if err := s.DeletePerson(ctx, "p1"); err != nil {
			t.Fatal(err)
		}
		all, _ = s.AllFacts(ctx)
		got, _ = s.ScheduleOwners(ctx)
		if len(all) != 0 || len(got) != 1 {
			t.Fatalf("cascade: %v %v", all, got)
		}
	})
}

func TestStationsCredentialsMCP(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		list := []Station{{DeviceID: "B", Name: "Kitchen", TokenHash: "h2"}, {DeviceID: "A", Name: "Hall", Room: "hall", TokenHash: "h1"}}
		if err := s.ReplaceStations(ctx, list); err != nil {
			t.Fatal(err)
		}
		got, err := s.Stations(ctx)
		if err != nil || len(got) != 2 || got[0].DeviceID != "B" || got[1].Room != "hall" || got[1].Position != 1 {
			t.Fatal(got, err)
		}
		if err := s.DeleteStation(ctx, "B"); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteStation(ctx, "B"); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}

		at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
		if err := s.PutCredential(ctx, CredentialSpotifyRefresh, "refresh-1", at); err != nil {
			t.Fatal(err)
		}
		v, when, ok, err := s.Credential(ctx, CredentialSpotifyRefresh)
		if err != nil || !ok || v != "refresh-1" || !when.Equal(at) {
			t.Fatal(v, when, ok, err)
		}
		var raw string
		_ = s.queryRow(ctx, `SELECT value FROM credentials`).Scan(&raw)
		if strings.Contains(raw, "refresh-1") {
			t.Fatal("token stored in plain text")
		}

		srv := mcpreg.Server{ID: "notes", Transport: mcpreg.TransportHTTP, URL: "https://mcp.example.lan/mcp", Enabled: true,
			Headers: map[string]string{"Authorization": "Bearer xyz"}}
		if err := s.PutMCPServer(ctx, srv); err != nil {
			t.Fatal(err)
		}
		if err := s.PutMCPServer(ctx, mcpreg.Server{ID: "calc2", Transport: mcpreg.TransportStdio, Command: "calc",
			Env: map[string]string{"KEY": "k"}}); err != nil {
			t.Fatal(err)
		}
		_ = s.queryRow(ctx, `SELECT body FROM mcp_servers WHERE id = ?`, "notes").Scan(&raw)
		if strings.Contains(raw, "xyz") {
			t.Fatal("header stored in plain text")
		}
		servers, err := s.ListMCPServers(ctx)
		if err != nil || len(servers) != 2 || servers[0].ID != "notes" || servers[0].Headers["Authorization"] != "Bearer xyz" ||
			servers[0].Origin != mcpreg.OriginStore || servers[1].Env["KEY"] != "k" {
			t.Fatalf("%+v %v", servers, err)
		}
		if err := s.PutMCPServer(ctx, mcpreg.Server{ID: "Bad ID"}); err == nil {
			t.Fatal("invalid record accepted")
		}
		if err := s.DeleteMCPServer(ctx, "nope"); !errors.Is(err, mcpreg.ErrNotFound) {
			t.Fatal(err)
		}
	})
}

func TestTxRollback(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		err := s.InTx(ctx, func(tx *Tx) error {
			if err := tx.SetMeta(ctx, "k", "v"); err != nil {
				return err
			}
			return errors.New("boom")
		})
		if err == nil {
			t.Fatal("error lost")
		}
		if _, ok, _ := s.Meta(ctx, "k"); ok {
			t.Fatal("rollback did not work")
		}
		_ = s.RollbackTx(ctx, func(tx *Tx) error { return tx.SetMeta(ctx, "k", "v") })
		if _, ok, _ := s.Meta(ctx, "k"); ok {
			t.Fatal("dry run left a record")
		}
		id1, err := s.InstallationID(ctx)
		id2, _ := s.InstallationID(ctx)
		if err != nil || id1 == "" || id1 != id2 {
			t.Fatal(id1, id2, err)
		}
	})
}

// Tools switched off in the UI: a map by server id in meta; an empty list removes the server.
func TestMCPToolsOff(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		var _ mcpreg.ToolSwitches = s
		off, err := s.MCPToolsOff(ctx)
		if err != nil || len(off) != 0 {
			t.Fatal(off, err)
		}
		if err := s.SetMCPToolsOff(ctx, "home-assistant", []string{"HassTurnOff", "GetLiveContext"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMCPToolsOff(ctx, "weather", []string{"get_weather"}); err != nil {
			t.Fatal(err)
		}
		off, err = s.MCPToolsOff(ctx)
		if err != nil || len(off) != 2 || off["home-assistant"][1] != "GetLiveContext" || off["weather"][0] != "get_weather" {
			t.Fatal(off, err)
		}
		if err := s.SetMCPToolsOff(ctx, "weather", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMCPToolsOff(ctx, "home-assistant", nil); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.Meta(ctx, metaMCPToolsOff); err != nil || ok {
			t.Fatal("empty map stayed in meta", ok, err)
		}
	})
}
