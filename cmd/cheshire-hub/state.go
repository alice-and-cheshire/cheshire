package main

// state.go — where the hub keeps its state and who lets people into the UI (docs/architecture.md
// §4, §8). Opens the store (a SQLite file in CHESHIRE_DATA_DIR or Postgres at
// CHESHIRE_DATABASE_URL), runs migrations and the one-time import of old files and the station
// registry, puts the database under the environment in Settings (the environment wins) and turns
// on the UI login (CHESHIRE_AUTH).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/admin"
	"github.com/alice-and-cheshire/cheshire/internal/store/hubstate"
	"github.com/alice-and-cheshire/cheshire/internal/store/legacy"
)

// state — the hub's state for main.
type state struct {
	// Settings — where the hub, agent, providers and tools read settings from.
	Settings settings.Source
	// Protect — the UI login: puts the user into ctx (internal/auth) or answers 401.
	Protect func(http.Handler) http.Handler
	// Routes — its own routes (login, logout, users, settings); nil if none.
	Routes routes
	// Close — closes the store after HTTP stops.
	Close func(context.Context) error

	// auth — login: HubService checks API tokens with it (userhub.go).
	auth *auth.Service
	// mcp — MCP servers added in the UI (table mcp_servers): the integration registry in tools.go.
	mcp mcpreg.Store
	// admin — the admin pages: main sets the integrations page hook on it (tools.go).
	admin *admin.Handler
	// turns — the turn journal in the database: the hub writes turns there, the UI reads them from there.
	turns *store.TurnJournal
	// store — the database itself: problem reports (reportstore) and the users whose names they hide.
	store *store.Store
	// stations, held — the hub's store in its dependencies (hub.Deps) and for music: the live station
	// registry; people with voices, memory and labels (People) and Spotify accounts (the adapter itself).
	stations *stations.Registry
	held     *hubstate.Adapter
	// pairs — station pairing requests: the station's stream files them (hub/pairing), the registry
	// page approves them (hub/stationsui).
	pairs *stations.Pairings
}

// stateSource — settings (environment over the database) together with the store: the providers
// page reads and writes saved values through it.
type stateSource struct {
	settings.Source
	store *store.Store
}

// SetSetting — a write from the providers page (providers.SettingsWriter): into the database, with
// the edit's author; "" deletes. The hub sees the value after a restart, like edits on the settings page.
func (s stateSource) SetSetting(ctx context.Context, key, value string) error {
	if value == "" {
		return s.store.DeleteSetting(ctx, key)
	}
	by := ""
	if u, ok := auth.UserFrom(ctx); ok {
		by = u.ID
	}
	return s.store.PutSetting(ctx, key, value, by)
}

// CurrentSettings — the environment over what is in the database now (providers.SettingsReader):
// the providers page shows what was saved before a restart.
func (s stateSource) CurrentSettings(ctx context.Context) (settings.Source, error) {
	return s.snapshot(ctx, settings.Env)
}

// StoredSettings — what is in the database by itself (providers.StoredReader): the providers page
// shows that a saved value already sits under the environment variable.
func (s stateSource) StoredSettings(ctx context.Context) (settings.Source, error) {
	return s.snapshot(ctx, nil)
}

// snapshot — the database now, under the environment env (nil — without it).
func (s stateSource) snapshot(ctx context.Context, env settings.Source) (settings.Source, error) {
	snap, _, err := s.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return store.Source(env, snap), nil
}

// openStore — the secrets key and the database from the bootstrap settings; a path shared by the
// hub and the cheshire-hub user/import subcommands.
func openStore(ctx context.Context, log *slog.Logger, boot settings.Bootstrap) (*store.Store, error) {
	d, err := store.DialectOf(boot.DatabaseURL)
	if err != nil {
		return nil, err
	}
	key, created, err := store.LoadKey(boot.SecretKey, boot.DataDir, d)
	if err != nil {
		return nil, dataDirHint(err, boot.DataDir)
	}
	if created {
		log.Info("secret key created: back it up together with the database", "file", boot.DataDir+"/"+store.KeyFile)
	}
	st, err := store.Open(ctx, boot.DatabaseURL, key)
	if err != nil {
		return nil, dataDirHint(err, boot.DataDir)
	}
	return st, nil
}

// dataDirHint — a clear reason instead of a bare EROFS/EACCES: the data volume is not mounted or
// is mounted read-only (readOnlyRootFilesystem in the pod, a compose volume without permissions).
// The hub keeps its database and secret.key there; a temporary directory is worse than failing: a
// lost database re-imports the old files on the next start and silently loses everything since.
func dataDirHint(err error, dir string) error {
	if errors.Is(err, syscall.EROFS) || errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w: CHESHIRE_DATA_DIR=%s is not writable; mount a persistent volume there "+
			"or point CHESHIRE_DATA_DIR at one (the hub keeps its database and secret.key in it)", err, dir)
	}
	return err
}

// openState — the store, the one-time import, settings and login.
func openState(ctx context.Context, log *slog.Logger, boot settings.Bootstrap) (*state, error) {
	if err := auth.CheckMode(boot.Auth); err != nil {
		return nil, err
	}
	st, err := openStore(ctx, log, boot)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = st.Close()
		}
	}()
	ver, _ := st.SchemaVersion(ctx)
	log.Info("store opened", "database", st.Where(), "schema", ver)

	if _, err := legacy.Import(ctx, st, legacy.Input{Env: settings.Env, VoiceDir: boot.VoiceDir, SpotifyDir: boot.SpotifyDir}, log, false); err != nil {
		return nil, err
	}
	snap, broken, err := st.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if creds, err := st.BrokenCredentials(ctx); err == nil {
		broken = append(broken, creds...)
	}
	if len(broken) > 0 {
		log.Warn("stored secrets do not decrypt with this secret key and are ignored (was CHESHIRE_SECRET_KEY or secret.key replaced?)",
			"keys", strings.Join(broken, ","))
	}
	src := store.Source(settings.Env, snap)
	for _, msg := range settings.Retired(src) {
		log.Warn(msg)
	}

	adapter, err := hubstate.Open(ctx, st)
	if err != nil {
		return nil, err
	}
	reg, err := adapter.Registry(settings.Raw(settings.Env, "CHESHIRE_STATIONS"))
	if err != nil {
		return nil, err
	}

	acfg, err := auth.ConfigFrom(boot, src, log)
	if err != nil {
		return nil, err
	}
	svc := auth.NewService(authBackend(st), acfg)
	if err := svc.Bootstrap(ctx, boot.AdminUser, boot.AdminPassword); err != nil {
		return nil, fmt.Errorf("first admin: %w", err)
	}
	adm := admin.New(st, settings.Env, checkHubConfig, log, restartSelf)
	adm.SetStarted(src)

	ok = true
	return &state{
		Settings: stateSource{Source: src, store: st},
		Protect:  svc.Protect,
		Routes: func(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
			svc.Mount(mux, httpjson.Guard)
			adm.Mount(mux, protect, httpjson.Guard)
		},
		Close: func(context.Context) error { return st.Close() },
		auth:  svc,
		mcp:   st,
		admin: adm,
		turns: st.Turns(),
		store: st,

		stations: reg,
		pairs:    stations.NewPairings(reg),
		held:     adapter,
	}, nil
}

// checkHubConfig — whether the hub starts with these settings (settings and integrations pages,
// admin): the same check as in main, with providers, integrations and HA (hubconfig.go).
func checkHubConfig(src settings.Source) error {
	_, err := hub.ConfigFrom(src, hubChecks...)
	return err
}

// restartSelf — "restart" from the UI: the same path as SIGTERM from k8s. main shuts down HTTP and
// exits with 0, and the container's restart policy brings the hub up with the new settings.
func restartSelf() {
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}

// authBackend — the store in every login port.
func authBackend(st *store.Store) auth.Backend {
	return auth.Backend{Users: st, Sessions: st, APITokens: st, Identities: st, People: st}
}
