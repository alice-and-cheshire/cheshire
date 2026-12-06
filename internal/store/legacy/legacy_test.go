package legacy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixture is the hub's data from before the storage: two profiles, a broken file, memory (and an
// orphan), marks and a Spotify token.
func fixture(t *testing.T) (Input, string) {
	t.Helper()
	root := t.TempDir()
	voices := filepath.Join(root, "voices")
	emb := `[` + "0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,1.1,1.2,1.3,1.4,1.5,1.6" + `]`
	write(t, filepath.Join(voices, "aaaa000000000001.json"),
		`{"id":"aaaa000000000001","name":"Alice","count":3,"embedding":`+emb+`,"model":"ecapa-v2","child":false,"created_at":"2026-10-01T10:00:00Z","updated_at":"2026-11-01T10:00:00Z"}`)
	write(t, filepath.Join(voices, "bbbb000000000002.json"),
		`{"id":"bbbb000000000002","name":"Bob","count":1,"embedding":`+emb+`,"child":true,"created_at":"2026-10-02T10:00:00Z","updated_at":"2026-10-02T10:00:00Z"}`)
	write(t, filepath.Join(voices, "broken.json"), `{"id":`)
	write(t, filepath.Join(voices, "memory", "aaaa000000000001.json"),
		`{"facts":[{"id":"f1","text":"likes jazz","created_at":"2026-10-05T10:00:00Z"},{"id":"f2","text":"no meat","created_at":"2026-10-06T10:00:00Z"}],"last_seen":"2026-11-30T08:00:00Z"}`)
	write(t, filepath.Join(voices, "memory", "dead000000000000.json"), `{"facts":[{"id":"f1","text":"orphan","created_at":"2026-10-05T10:00:00Z"}]}`)
	write(t, filepath.Join(voices, "owners", "schedules.json"),
		`{"STATION-1":{"t1":{"person":"aaaa000000000001","kind":"timer","deadline":"2026-12-01T10:00:00Z","set_at":"2026-12-01T09:00:00Z"},`+
			`"t2":{"person":"dead000000000000","kind":"alarm","deadline":"2026-12-01T10:00:00Z","set_at":"2026-12-01T09:00:00Z"}}}`)
	spotify := filepath.Join(root, "spotify")
	write(t, filepath.Join(spotify, "tokens.json"), `{"refresh_token":"refresh-abc","updated_at":"2026-11-15T00:00:00Z"}`)
	env := settings.Map{
		"HASS_URL":          "http://ha.example.lan:8123",
		"HASS_TOKEN":        "ha-secret",
		"SPEACHES_URL":      "http://stt.example.lan/v1",
		"LISTEN_ADDR":       ":9999", // bootstrap: not moved
		"CHESHIRE_STATIONS": "STATION-1:Kitchen:kitchen:station-token-1;STATION-2:Hall:hall:station-token-2",
	}
	return Input{Env: env, VoiceDir: voices, SpotifyDir: spotify}, root
}

// checksum covers all files of the tree: the import does not touch them.
func checksum(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(p)
			out[p] = sha256.Sum256(data)
		}
		return nil
	})
	return out
}

func statuses(res []Result) map[string]Status {
	out := map[string]Status{}
	for _, r := range res {
		out[r.Source] = r.Status
	}
	return out
}

func TestImportEverythingOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		in, root := fixture(t)
		before := checksum(t, root)

		res, err := Import(ctx, st, in, discard(), false)
		if err != nil {
			t.Fatal(err)
		}
		for _, src := range Sources {
			if statuses(res)[src] != StatusImported {
				t.Fatalf("%s: %+v", src, res)
			}
		}

		// The environment is not copied: while a variable is set it wins, and one removed from the
		// deployment brings back the default, not a stuck copy.
		if snap, _, _ := st.Settings(ctx); len(snap) != 0 {
			t.Fatalf("environment in the database: %v", snap)
		}
		got, _ := st.Stations(ctx)
		if len(got) != 2 || got[0].DeviceID != "STATION-1" || got[0].TokenHash != stations.HashToken("station-token-1") {
			t.Fatalf("stations: %+v", got)
		}
		people, _ := st.ListPeople(ctx)
		if len(people) != 2 || people[0].ID != "aaaa000000000001" || people[0].Voice == nil || people[0].Voice.Samples != 3 ||
			people[0].Voice.Model != "ecapa-v2" || !people[1].Child || !people[0].LastSeenAt.Equal(time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)) {
			t.Fatalf("people: %+v", people)
		}
		facts, _ := st.AllFacts(ctx)
		if len(facts) != 1 || len(facts["aaaa000000000001"]) != 2 || facts["aaaa000000000001"][1].Text != "no meat" {
			t.Fatalf("memory: %+v", facts)
		}
		owners, _ := st.ScheduleOwners(ctx)
		if len(owners) != 1 || owners[0].ScheduleID != "t1" {
			t.Fatalf("marks: %+v", owners)
		}
		accounts, _ := st.SpotifyAccounts(ctx)
		if len(accounts) != 1 || accounts[0].ID != store.LegacySpotifyAccountID || !accounts[0].Default ||
			accounts[0].RefreshToken != "refresh-abc" || !accounts[0].UpdatedAt.Equal(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("spotify: %+v", accounts)
		}

		// A second start: everything is already moved, nothing changes (an edit in the UI is not overwritten).
		if err := st.PutSetting(ctx, "HASS_URL", "http://changed.example.lan", "u1"); err != nil {
			t.Fatal(err)
		}
		res, err = Import(ctx, st, in, discard(), false)
		if err != nil {
			t.Fatal(err)
		}
		for _, src := range Sources {
			if statuses(res)[src] != StatusDone {
				t.Fatalf("repeat %s: %+v", src, res)
			}
		}
		if v, _, _ := st.Setting(ctx, "HASS_URL"); v != "http://changed.example.lan" {
			t.Fatal("repeated import overwrote an edit")
		}
		// The files are untouched.
		if after := checksum(t, root); len(after) != len(before) {
			t.Fatal("files changed")
		} else {
			for p, sum := range before {
				if after[p] != sum {
					t.Fatalf("%s changed", p)
				}
			}
		}
		// To move a source again, remove its mark.
		if err := Redo(ctx, st, SourceStations); err != nil {
			t.Fatal(err)
		}
		res, _ = Import(ctx, st, in, discard(), false)
		if statuses(res)[SourceStations] != StatusImported || statuses(res)[SourceVoices] != StatusDone {
			t.Fatalf("redo: %+v", res)
		}
		for _, bad := range []string{"nope", "env"} {
			if err := Redo(ctx, st, bad); err == nil {
				t.Fatalf("unknown source %q", bad)
			}
		}
	})
}

func TestImportDryRun(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	in, _ := fixture(t)
	res, err := Import(ctx, st, in, discard(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Status != StatusWould {
			t.Fatalf("%+v", r)
		}
		// The dry run sees the people moved by the same run: the memory is not "orphaned".
		if r.Source == SourceMemory && r.Count != 3 {
			t.Fatalf("memory in the dry run: %+v", r)
		}
	}
	people, _ := st.ListPeople(ctx)
	snap, _, _ := st.Settings(ctx)
	if len(people) != 0 || len(snap) != 0 {
		t.Fatal("dry run wrote data")
	}
	if _, ok, _ := st.Meta(ctx, MarkerPrefix+SourceVoices); ok {
		t.Fatal("dry run left a mark")
	}
}

// No directories and no variables: the sources are marked, nothing is moved.
func TestImportNothing(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "nope")
	res, err := Import(ctx, st, Input{Env: settings.Map{}, VoiceDir: missing, SpotifyDir: missing}, discard(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Status != StatusImported || r.Count != 0 {
			t.Fatalf("%+v", r)
		}
	}
}

// An unreadable voice directory stops the move: no mark, the next start tries again.
func TestImportUnreadableStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	st := storetest.SQLite(t)
	ctx := context.Background()
	in, _ := fixture(t)
	if err := os.Chmod(in.VoiceDir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(in.VoiceDir, 0o755) })
	res, err := Import(ctx, st, in, discard(), false)
	if err == nil {
		t.Fatal("error lost")
	}
	if !slices.ContainsFunc(res, func(r Result) bool { return r.Source == SourceStations }) {
		t.Fatalf("sources before voices should have moved: %+v", res)
	}
	if _, ok, _ := st.Meta(ctx, MarkerPrefix+SourceVoices); ok {
		t.Fatal("mark despite the error")
	}
}

// Environment copies of earlier builds (updated_by = import) are deleted at startup: otherwise a
// variable removed from the deployment would silently stay in force. Edits from the UI remain.
func TestImportDropsEnvCopies(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		if err := st.PutSetting(ctx, "ANTHROPIC_API_KEY", "sk-ant-old", "import"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutSetting(ctx, "WEATHER_CITY", "Springfield", "u1"); err != nil {
			t.Fatal(err)
		}
		missing := filepath.Join(t.TempDir(), "nope")
		in := Input{Env: settings.Map{}, VoiceDir: missing, SpotifyDir: missing}
		res, err := Import(ctx, st, in, discard(), true)
		if err != nil || statuses(res)[envCopies] != StatusWould {
			t.Fatalf("dry run: %+v %v", res, err)
		}
		if _, ok, _ := st.Setting(ctx, "ANTHROPIC_API_KEY"); !ok {
			t.Fatal("dry run deleted")
		}
		res, err = Import(ctx, st, in, discard(), false)
		if err != nil || statuses(res)[envCopies] != StatusImported {
			t.Fatalf("%+v %v", res, err)
		}
		if _, ok, _ := st.Setting(ctx, "ANTHROPIC_API_KEY"); ok {
			t.Fatal("environment copy remains")
		}
		if v, ok, _ := st.Setting(ctx, "WEATHER_CITY"); !ok || v != "Springfield" {
			t.Fatal("edit from the UI deleted")
		}
		// A second start: nothing to delete, no line in the outcome.
		res, _ = Import(ctx, st, in, discard(), false)
		if _, ok := statuses(res)[envCopies]; ok {
			t.Fatalf("repeat: %+v", res)
		}
	})
}

// A retired key in the database: the value moves into the key that replaced it (if that is not
// set), the key itself is deleted; a new key set by the environment is not overwritten, and the
// retired one goes anyway.
func TestImportMovesRetiredKeys(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		missing := filepath.Join(t.TempDir(), "nope")
		in := Input{Env: settings.Map{}, VoiceDir: missing, SpotifyDir: missing}
		if err := st.PutSetting(ctx, "SPOTIFY_AUTH_HOST", "https://spotify.example.lan", "u1"); err != nil {
			t.Fatal(err)
		}
		res, err := Import(ctx, st, in, discard(), false)
		if err != nil || statuses(res)[retiredKeys] != StatusImported {
			t.Fatalf("%+v %v", res, err)
		}
		if _, ok, _ := st.Setting(ctx, "SPOTIFY_AUTH_HOST"); ok {
			t.Fatal("retired key stayed in the database")
		}
		if v, ok, _ := st.Setting(ctx, "CHESHIRE_PUBLIC_URL"); !ok || v != "https://spotify.example.lan" {
			t.Fatalf("value not moved: %q", v)
		}
		// A second start: nothing to move; the moved value does not count as an environment copy.
		res, _ = Import(ctx, st, in, discard(), false)
		if _, ok := statuses(res)[retiredKeys]; ok {
			t.Fatalf("repeat: %+v", res)
		}
		if _, ok, _ := st.Setting(ctx, "CHESHIRE_PUBLIC_URL"); !ok {
			t.Fatal("moved value deleted as an environment copy")
		}

		// The new key is set by the environment: it is left alone, and the retired one is deleted anyway.
		if err := st.DeleteSetting(ctx, "CHESHIRE_PUBLIC_URL"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutSetting(ctx, "SPOTIFY_AUTH_HOST", "https://old.example.lan", "u1"); err != nil {
			t.Fatal(err)
		}
		in.Env = settings.Map{"CHESHIRE_PUBLIC_URL": "https://hub.example.lan"}
		if res, err = Import(ctx, st, in, discard(), false); err != nil || !strings.Contains(fmt.Sprint(res), "SPOTIFY_AUTH_HOST") {
			t.Fatalf("%+v %v", res, err)
		}
		if _, ok, _ := st.Setting(ctx, "CHESHIRE_PUBLIC_URL"); ok {
			t.Fatal("value written over the environment")
		}
		if _, ok, _ := st.Setting(ctx, "SPOTIFY_AUTH_HOST"); ok {
			t.Fatal("retired key remains")
		}
	})
}
