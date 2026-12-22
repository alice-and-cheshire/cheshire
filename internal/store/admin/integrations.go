package admin

// integrations.go: integration settings on the "Integrations" page (next to the MCP servers): the
// Home Assistant (HASS_*, MQTT_*) and Spotify (SPOTIFY_*, SOLOIST_API_KEY) cards. The rules are the
// same as on the settings page (save): secrets are write-only, a key from the environment is
// read-only, changing HASS_URL or MQTT_BROKER without a new secret wipes the saved one. What the
// hub can apply at once is applied by the hook (OnIntegrationsSaved: the Home Assistant MCP server
// reconnects), the rest after a restart, and the response says so.

import (
	"context"
	"net/http"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// IntegrationsHook applies what was saved without a restart. changed are the written keys; applied
// is what was applied (for the UI); an error means applying failed (it is saved anyway).
type IntegrationsHook func(ctx context.Context, changed []string) (applied []string, err error)

// SetStarted sets the settings the hub started with: the integrations page uses them to say whether
// a restart is needed. nil means "needed" after any edit.
func (h *Handler) SetStarted(src settings.Source) { h.started = src }

// OnIntegrationsSaved sets the hook run after a save on the integrations page. It is set before the
// hub starts listening on its port.
func (h *Handler) OnIntegrationsSaved(fn IntegrationsHook) { h.onIntegrations = fn }

func integrationKey(k settings.Key) bool { return k.Page() == settings.PageIntegrations }

// restartRequired reports whether the integration key's value now (environment over database)
// differs from the one the hub started with. GitHub keys do not count: problem reports read them
// at every report (internal/hub/reporting); nor does CHESHIRE_HA_AUTOMATIONS, read on every turn.
func (h *Handler) restartRequired(ctx context.Context) (bool, error) {
	if h.started == nil {
		return h.pending.Load(), nil
	}
	snap, _, err := h.st.Settings(ctx)
	if err != nil {
		return false, err
	}
	now := store.Source(h.env, snap)
	for _, k := range settings.All() {
		if integrationKey(k) && k.Group != settings.GroupGitHub && k.Name != settings.HAAutomations && strings.TrimSpace(settings.Raw(now, k.Name)) != strings.TrimSpace(settings.Raw(h.started, k.Name)) {
			return true, nil
		}
	}
	return false, nil
}

// handleIntegrations serves GET /ui/api/integrations/settings: the cards' keys with their source.
func (h *Handler) handleIntegrations(w http.ResponseWriter, r *http.Request) {
	keys, err := h.keyViews(r.Context(), settings.PageIntegrations, integrationKey)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	restart, err := h.restartRequired(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"keys": keys, "restart_required": restart})
}

// handleIntegrationsSave — POST /ui/api/integrations/settings/save {values, unset}.
func (h *Handler) handleIntegrationsSave(w http.ResponseWriter, r *http.Request) {
	var req saveRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	res, ok := h.save(w, r, settings.PageIntegrations, req)
	if !ok {
		return
	}
	resp := map[string]any{"ok": true, "applied": []string{}}
	if len(res.cleared) > 0 {
		resp["cleared"] = res.cleared
	}
	if changed := res.changed(); len(changed) > 0 && h.onIntegrations != nil {
		applied, err := h.onIntegrations(r.Context(), changed)
		if err != nil {
			h.log.Warn("integration settings saved, applying them live failed", "keys", strings.Join(changed, ","), "err", err)
			resp["apply_error"] = err.Error()
		}
		if applied != nil {
			resp["applied"] = applied
		}
	}
	restart, err := h.restartRequired(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp["restart_required"] = restart
	httpjson.Write(w, http.StatusOK, resp)
}
