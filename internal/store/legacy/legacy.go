// Package legacy moves, once, what the hub kept before the storage into the database
// (docs/architecture.md §4.5): the CHESHIRE_STATIONS registry, voice profiles, memory, schedule
// owners and the Spotify token.
//
// Environment settings are not copied: while a variable is set it wins over the database anyway,
// and a copy would survive its removal: removing the variable from the deployment would leave the
// old value instead of the default (the rollback "remove the key to go back to the previous
// provider" would silently fail). Copies made by earlier builds (updated_by = import) are deleted
// at every start (dropEnvCopies).
//
// Each source moves in one transaction together with its mark import.<source> in meta, so a
// second start leaves it alone, and one that failed midway leaves no half. The files are read by
// the same code as before (people.Files, musicaccounts.FileTokens), with the same checks: a broken
// profile is skipped with a WARN, as before. The files are never changed or deleted: they can be
// removed by hand after checking the UI. To move a source again, delete its mark (cheshire-hub
// import -redo <source>).
package legacy

import (
	"context"

	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// Sources in order: voices before memory and marks (those refer to people).
const (
	SourceStations = "stations"
	SourceVoices   = "voices"
	SourceMemory   = "memory"
	SourceOwners   = "owners"
	SourceSpotify  = "spotify"
)

// Sources returns all sources in order.
var Sources = []string{SourceStations, SourceVoices, SourceMemory, SourceOwners, SourceSpotify}

// envCopies is the result line about environment copies from earlier builds; importedBy is their updated_by.
const (
	envCopies  = "env-copies"
	importedBy = "import"
	// retiredKeys is the result line about retired keys in the database; retiredBy is the
	// updated_by of a value moved from a retired key into the new one.
	retiredKeys = "retired-keys"
	retiredBy   = "retired"
)

// MarkerPrefix is the mark key in meta: import.<source>.
const MarkerPrefix = "import."

// Input is where to move from.
type Input struct {
	// Env is the process environment: catalog settings and CHESHIRE_STATIONS.
	Env settings.Source
	// VoiceDir is CHESHIRE_VOICE_DIR: profiles, memory/, owners/.
	VoiceDir string
	// SpotifyDir — SPOTIFY_DATA_DIR: tokens.json.
	SpotifyDir string
}

// Status is what happened to a source.
type Status string

const (
	StatusImported Status = "imported" // moved now
	StatusWould    Status = "would"    // dry run: would be moved
	StatusDone     Status = "done"     // moved earlier (the mark exists)
)

// Result is the outcome for a source.
type Result struct {
	Source string
	Status Status
	// Count is how many records; Detail is what exactly, for the log and the CLI (without values).
	Count  int
	Detail string
	// From is where it was read from (for the hint "the files can be deleted").
	From string
}

// Import moves the sources without a mark. dryRun runs everything in one transaction that is
// rolled back: it shows what would move (taking into account that the sources refer to each
// other), and nothing changes in the database. A source error stops the move (and the hub): there
// is no mark, and the next start tries again.
func Import(ctx context.Context, st *store.Store, in Input, log *slog.Logger, dryRun bool) ([]Result, error) {
	im := &importer{in: in, log: log, dryRun: dryRun}
	if dryRun {
		err := st.RollbackTx(ctx, func(tx *store.Tx) error { return im.all(ctx, tx) })
		return im.out, err
	}
	if err := st.InTx(ctx, func(tx *store.Tx) error { return im.dropCopies(ctx, tx) }); err != nil {
		return im.out, err
	}
	for _, src := range Sources {
		if err := st.InTx(ctx, func(tx *store.Tx) error { return im.step(ctx, tx, src) }); err != nil {
			return im.out, err
		}
	}
	logRegistryCopy(ctx, st, in.Env, log)
	logImportedFiles(im.out, log)
	return im.out, nil
}

// importer is one run of Import: the sources' outcomes as they move.
type importer struct {
	in     Input
	log    *slog.Logger
	dryRun bool
	out    []Result
}

// status is the status of a moved source: "would" in a dry run.
func (im *importer) status() Status {
	if im.dryRun {
		return StatusWould
	}
	return StatusImported
}

// all runs the whole move in one transaction tx (dry run).
func (im *importer) all(ctx context.Context, tx *store.Tx) error {
	if err := im.dropCopies(ctx, tx); err != nil {
		return err
	}
	for _, src := range Sources {
		if err := im.step(ctx, tx, src); err != nil {
			return err
		}
	}
	return nil
}

// step moves the source src if it has no mark yet, and sets the mark.
func (im *importer) step(ctx context.Context, tx *store.Tx, src string) error {
	key := MarkerPrefix + src
	if v, done, err := tx.Meta(ctx, key); err != nil {
		return err
	} else if done {
		im.out = append(im.out, Result{Source: src, Status: StatusDone, Detail: v})
		return nil
	}
	res, err := importSource(ctx, tx, src, im.in, im.log)
	if err != nil {
		return fmt.Errorf("import %s: %w", src, err)
	}
	if err := tx.SetMeta(ctx, key, time.Now().UTC().Format(time.RFC3339)+" "+res.Detail); err != nil {
		return err
	}
	res.Source, res.Status = src, im.status()
	im.out = append(im.out, res)
	im.log.Info("import", "source", src, "status", string(res.Status), "count", res.Count, "detail", res.Detail)
	return nil
}

// dropCopies deletes the environment copies of earlier builds (dropEnvCopies) and, if there were
// any, records the outcome.
func (im *importer) dropCopies(ctx context.Context, tx *store.Tx) error {
	res, err := dropEnvCopies(ctx, tx)
	if err != nil {
		return err
	}
	if res.Count > 0 {
		res.Status = im.status()
		im.out = append(im.out, res)
		im.log.Info("import: settings copied from the environment by an earlier start are removed; "+
			"the environment is read directly", "keys", res.Detail)
	}
	res, err = moveRetired(ctx, tx, im.in.Env)
	if err != nil || res.Count == 0 {
		return err
	}
	res.Status = im.status()
	im.out = append(im.out, res)
	im.log.Info("import: retired settings removed from the database (a value moves to the key that "+
		"replaced it when that key is not set)", "keys", res.Detail)
	return nil
}

// moveRetired handles retired keys (settings.RetiredKeys) in the database: the value moves into
// the key that replaced it, if that one is set neither by the environment nor in the database; the
// key itself is deleted. Without this a retired key could not be removed from the database except
// with SQL: the UI and the CLI do not know it.
func moveRetired(ctx context.Context, tx *store.Tx, env settings.Source) (Result, error) {
	var keys []string
	for key, movedTo := range settings.RetiredKeys() {
		v, ok, err := tx.Setting(ctx, key)
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", key, err)
		}
		if !ok {
			continue
		}
		what := key
		moved, err := moveValue(ctx, tx, env, movedTo, v)
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", movedTo, err)
		}
		if moved {
			what += "->" + movedTo
		}
		if err := tx.DeleteSetting(ctx, key); err != nil {
			return Result{}, fmt.Errorf("%s: %w", key, err)
		}
		keys = append(keys, what)
	}
	slices.Sort(keys)
	return Result{Source: retiredKeys, Count: len(keys), Detail: strings.Join(keys, ",")}, nil
}

// moveValue moves the value v into the key to, if that is set neither by the environment nor in the database.
func moveValue(ctx context.Context, tx *store.Tx, env settings.Source, to, v string) (bool, error) {
	if to == "" || settings.Has(env, to) {
		return false, nil
	}
	if _, set, err := tx.Setting(ctx, to); err != nil || set {
		return false, err
	}
	return true, tx.PutSetting(ctx, to, v, retiredBy)
}

// logRegistryCopy reminds that the station registry is a copy of CHESHIRE_STATIONS, which is no
// longer in the environment.
func logRegistryCopy(ctx context.Context, st *store.Store, env settings.Source, log *slog.Logger) {
	if strings.TrimSpace(settings.Raw(env, "CHESHIRE_STATIONS")) != "" {
		return
	}
	if v, ok, err := st.Meta(ctx, MarkerPrefix+SourceStations); err == nil && ok && strings.Contains(v, "stations: ") {
		log.Info("station registry: CHESHIRE_STATIONS is not set, the copy imported from it is in use; "+
			"edit or remove stations on the Settings page", "imported", v)
	}
}

// logImportedFiles names the files moved now: they can be deleted.
func logImportedFiles(out []Result, log *slog.Logger) {
	var files []string
	for _, r := range out {
		if r.Status == StatusImported && r.Count > 0 && r.From != "" {
			files = append(files, r.From)
		}
	}
	if len(files) > 0 {
		log.Info("import: legacy data is in the database now; the hub no longer reads these files, "+
			"remove them after checking the UI", "files", strings.Join(files, ", "))
	}
}

// Redo removes a source's mark: the next Import moves it again.
func Redo(ctx context.Context, st *store.Store, src string) error {
	if !slices.Contains(Sources, src) {
		return fmt.Errorf("unknown import source %q (one of %s)", src, strings.Join(Sources, ", "))
	}
	return st.DeleteMeta(ctx, MarkerPrefix+src)
}

func importSource(ctx context.Context, tx *store.Tx, src string, in Input, log *slog.Logger) (Result, error) {
	switch src {
	case SourceStations:
		return importStations(ctx, tx, in.Env)
	case SourceVoices:
		return importVoices(ctx, tx, in.VoiceDir, log)
	case SourceMemory:
		return importMemory(ctx, tx, in.VoiceDir, log)
	case SourceOwners:
		return importOwners(ctx, tx, in.VoiceDir, log)
	case SourceSpotify:
		return importSpotify(ctx, tx, in.SpotifyDir, log)
	}
	return Result{}, fmt.Errorf("unknown source %s", src)
}

// dropEnvCopies deletes the settings earlier builds copied from the environment (updated_by =
// import). An edit in the UI writes the user id, so it is not affected.
func dropEnvCopies(ctx context.Context, tx *store.Tx) (Result, error) {
	rows, err := tx.SettingRows(ctx)
	if err != nil {
		return Result{}, err
	}
	var keys []string
	for _, r := range rows {
		if r.UpdatedBy != importedBy {
			continue
		}
		if err := tx.DeleteSetting(ctx, r.Key); err != nil {
			return Result{}, fmt.Errorf("%s: %w", r.Key, err)
		}
		keys = append(keys, r.Key)
	}
	return Result{Source: envCopies, Count: len(keys), Detail: strings.Join(keys, ",")}, nil
}

// importStations moves CHESHIRE_STATIONS into the table: the order, tokens as sha256. While the
// variable is set it wins; the copy remains once it is removed.
func importStations(ctx context.Context, tx *store.Tx, env settings.Source) (Result, error) {
	list, err := stations.ParseRecords(settings.Raw(env, "CHESHIRE_STATIONS"))
	if err != nil {
		return Result{}, err
	}
	if len(list) == 0 {
		return Result{Detail: "CHESHIRE_STATIONS not set"}, nil
	}
	rows := make([]store.Station, 0, len(list))
	var ids []string
	for _, s := range list {
		rows = append(rows, store.Station{DeviceID: s.DeviceID, Name: s.Name, Room: s.Room, TokenHash: s.TokenHash})
		ids = append(ids, s.DeviceID)
	}
	if err := tx.ReplaceStations(ctx, rows); err != nil {
		return Result{}, err
	}
	return Result{Count: len(rows), Detail: "stations: " + strings.Join(ids, ","), From: "CHESHIRE_STATIONS"}, nil
}

// importVoices moves the profiles with their ids: memory, marks and the turn log refer to them.
func importVoices(ctx context.Context, tx *store.Tx, dir string, log *slog.Logger) (Result, error) {
	if dir == "" {
		return Result{Detail: "CHESHIRE_VOICE_DIR not set"}, nil
	}
	list, err := people.Files(dir, log).Voices.LoadVoices()
	if err != nil {
		return Result{}, err
	}
	for _, p := range list {
		voice := &store.Voiceprint{Model: p.Model, Samples: p.Count, Embedding: p.Embedding, UpdatedAt: p.UpdatedAt}
		if err := tx.SavePerson(ctx, store.Person{ID: p.ID, Name: p.Name, Child: p.Child, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}, voice); err != nil {
			return Result{}, fmt.Errorf("profile %s: %w", p.ID, err)
		}
	}
	return Result{Count: len(list), Detail: fmt.Sprintf("%d profiles", len(list)), From: dir + "/*.json"}, nil
}

// importMemory moves the facts (with their ids) and "last heard"; memory without a profile is
// dropped, as pruneOrphans did.
func importMemory(ctx context.Context, tx *store.Tx, dir string, log *slog.Logger) (Result, error) {
	if dir == "" {
		return Result{Detail: "CHESHIRE_VOICE_DIR not set"}, nil
	}
	all, err := people.Files(dir, log).Memory.LoadMemory()
	if err != nil {
		return Result{}, err
	}
	people, err := tx.ListPeople(ctx)
	if err != nil {
		return Result{}, err
	}
	known := map[string]bool{}
	for _, p := range people {
		known[p.ID] = true
	}
	facts, persons, orphans := 0, 0, 0
	for id, rec := range all {
		if !known[id] {
			orphans++
			log.Info("import: memory without a voice profile dropped", "person", id)
			continue
		}
		fs := make([]store.Fact, 0, len(rec.Facts))
		for _, f := range rec.Facts {
			fs = append(fs, store.Fact{ID: f.ID, Text: f.Text, CreatedAt: f.CreatedAt})
		}
		if err := tx.ReplaceFacts(ctx, id, fs); err != nil {
			return Result{}, fmt.Errorf("memory %s: %w", id, err)
		}
		if !rec.LastSeen.IsZero() {
			if err := tx.SetLastSeen(ctx, id, rec.LastSeen); err != nil {
				return Result{}, err
			}
		}
		facts += len(fs)
		persons++
	}
	return Result{Count: facts + persons, Detail: fmt.Sprintf("%d facts of %d people, %d orphans dropped", facts, persons, orphans),
		From: filepath.Join(dir, "memory")}, nil
}

// importOwners moves the schedule marks. The hub skipped a broken file with a WARN before, and so it does here.
func importOwners(ctx context.Context, tx *store.Tx, dir string, log *slog.Logger) (Result, error) {
	if dir == "" {
		return Result{Detail: "CHESHIRE_VOICE_DIR not set"}, nil
	}
	all, err := people.Files(dir, log).Owners.LoadOwners()
	if err != nil {
		log.Warn("import: schedule owners unreadable, skipped", "err", err)
		return Result{Detail: "unreadable, skipped"}, nil
	}
	var rows []store.ScheduleOwner
	for dev, m := range all {
		for id, o := range m {
			rows = append(rows, store.ScheduleOwner{DeviceID: dev, ScheduleID: id, PersonID: o.Person, Kind: o.Kind, Deadline: o.Deadline, SetAt: o.SetAt})
		}
	}
	if err := tx.ReplaceScheduleOwners(ctx, rows); err != nil {
		return Result{}, err
	}
	kept, err := tx.ScheduleOwners(ctx)
	if err != nil {
		return Result{}, err
	}
	return Result{Count: len(kept), Detail: fmt.Sprintf("%d owners (%d without a profile dropped)", len(kept), len(rows)-len(kept)),
		From: filepath.Join(dir, "owners", "schedules.json")}, nil
}

// importSpotify moves the link's refresh token. The hub treated a broken file as "not linked" before.
func importSpotify(ctx context.Context, tx *store.Tx, dir string, log *slog.Logger) (Result, error) {
	if dir == "" {
		return Result{Detail: "SPOTIFY_DATA_DIR not set"}, nil
	}
	path := filepath.Join(dir, "tokens.json")
	t, err := musicaccounts.FileTokens{Dir: dir}.LoadTokens()
	if err != nil {
		log.Warn("import: Spotify token unreadable, skipped", "file", path, "err", err)
		return Result{Detail: "unreadable, skipped"}, nil
	}
	if t == nil {
		return Result{Detail: "not linked"}, nil
	}
	// Straight into an account: only opening the database moves from credentials, and the import runs after it.
	if err := tx.ImportLegacySpotify(ctx, t.RefreshToken, t.UpdatedAt); err != nil {
		return Result{}, err
	}
	return Result{Count: 1, Detail: "refresh token", From: path}, nil
}
