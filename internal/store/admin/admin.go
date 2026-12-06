// Package admin serves the administrator pages on top of the storage (docs/architecture.md §3.1,
// §4.5): hub settings, restart and /healthz. Login and users are in internal/auth, the station
// registry in internal/hub/stationsui.
//
// Settings are read once at startup: what is saved takes effect after a restart, and the response
// says so (restart_pending). A key set by the environment is read-only in the UI: the environment
// wins (store.Source), and an edit in the database would change nothing.
//
// Error texts in the API responses are shown verbatim in the web UI, so they stay Russian.
package admin

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// Handler holds the administrator routes.
type Handler struct {
	st  *store.Store
	env settings.Source
	// check reports whether the hub starts with these settings (main: hub.ConfigFrom); nil means no check.
	check func(settings.Source) error
	log   *slog.Logger
	// restart stops the hub (main exits with 0; restarting is the job of k8s or compose).
	restart func()
	// pending: settings were saved after startup.
	pending atomic.Bool
	// started holds the startup settings (SetStarted); onIntegrations applies the integrations
	// page's edits live (OnIntegrationsSaved). Both are set before the hub listens on its port.
	started        settings.Source
	onIntegrations IntegrationsHook
}

// New returns the routes over the storage st; env is the process environment, check verifies that
// the hub starts with the settings (the error names the key; main passes hub.ConfigFrom, admin
// itself does not know the hub).
func New(st *store.Store, env settings.Source, check func(settings.Source) error, log *slog.Logger, restart func()) *Handler {
	return &Handler{st: st, env: env, check: check, log: log, restart: restart}
}

// Mount mounts /ui/api/settings*, /ui/api/integrations/settings*, /ui/api/admin/restart, /healthz.
// protect is the UI login, guard is POST protection (httpjson.Guard).
func (h *Handler) Mount(mux *http.ServeMux, protect, guard func(http.Handler) http.Handler) {
	admin := func(pattern string, fn http.HandlerFunc) {
		mux.Handle(pattern, guard(protect(auth.Require(auth.RoleAdmin, fn))))
	}
	admin("GET /ui/api/settings", h.handleSettings)
	admin("POST /ui/api/settings/save", h.handleSettingsSave)
	admin("GET /ui/api/integrations/settings", h.handleIntegrations)
	admin("POST /ui/api/integrations/settings/save", h.handleIntegrationsSave)
	admin("POST /ui/api/admin/restart", h.handleRestart)
	mux.HandleFunc("GET /healthz", h.handleHealth)
}

// handleHealth: the hub is alive and the database answers (the k8s probe and the compose healthcheck).
func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	if err := h.st.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (h *Handler) handleRestart(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	h.log.Info("restart requested from the web UI", "user", u.ID)
	httpjson.Write(w, http.StatusOK, map[string]bool{"ok": true})
	if h.restart != nil {
		// The response gets out in time: main shuts the HTTP server down with a timeout.
		time.AfterFunc(300*time.Millisecond, h.restart)
	}
}

// maxBody caps the request body of the administrator pages.
const maxBody = 256 << 10
