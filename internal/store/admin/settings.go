package admin

// settings.go: the "Settings" page: the key catalog with the source of each value, and editing what
// the environment does not set. Secrets are never sent out: only "set".

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// Where a key's value comes from.
const (
	sourceEnv     = "env"
	sourceStore   = "store"
	sourceDefault = "default"
)

// pageOf says where a key is edited: the station registry by its own editor on the settings page,
// the rest by the key's page (settings.Key.Page). Provider keys are edited only on the providers
// page: only it knows that changing the address wipes the saved key (providers.candidate).
func pageOf(k settings.Key) string {
	if k.Name == "CHESHIRE_STATIONS" {
		return "stations"
	}
	return k.Page()
}

// addressSecrets are addresses and the secrets the hub sends to them. If the address changed and
// the secret was not entered again, the saved secret is wiped (the old token does not go to the new
// address), and a secret from the environment forbids the change here: address and secret change
// together in the deployment.
var addressSecrets = map[string][]string{
	settings.HassURL: {settings.HassToken},
	"OIDC_ISSUER":    {"OIDC_CLIENT_SECRET"},
	"MQTT_BROKER":    {"MQTT_PASSWORD"},
	"CLICKHOUSE_URL": {"CLICKHOUSE_PASSWORD"},
}

// uiKey is a key on the settings page.
type uiKey struct {
	Name      string   `json:"name"`
	Group     string   `json:"group"`
	Type      string   `json:"type"`
	Default   string   `json:"default,omitempty"`
	Options   []string `json:"options,omitempty"`
	Doc       string   `json:"doc"`
	Secret    bool     `json:"secret"`
	Bootstrap bool     `json:"bootstrap"`
	// EnvOnly: environment only, even though the storage is already open (settings.Key.EnvOnly).
	EnvOnly bool     `json:"env_only,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
	// Value is the value (not for secrets); Set says whether it is set at all.
	Value string `json:"value,omitempty"`
	Set   bool   `json:"set"`
	// Source is where the effective value comes from: env, store or default.
	Source string `json:"source"`
	// ReadOnly: not editable in the UI: environment, bootstrap or its own page (ManagedBy).
	ReadOnly bool `json:"readonly"`
	// ManagedBy is the page where the key is edited, if not this one: stations, providers, integrations.
	ManagedBy string `json:"managed_by,omitempty"`
	// StoredToo: set by the environment, and the database has its own value, which takes effect
	// once the variable is removed from the deployment (for example after cheshire-hub settings import-env).
	StoredToo bool `json:"stored_too,omitempty"`
	// Broken: the database has a value, but the hub key does not decrypt it.
	Broken    bool       `json:"broken,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	keys, err := h.keyViews(r.Context(), settings.PageSettings, func(settings.Key) bool { return true })
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"keys": keys, "restart_pending": h.pending.Load(), "database": h.st.Where()})
}

// keyViews returns the catalog keys that filter accepts, with the source of their value; page is
// the page showing them: a key of another page gets ManagedBy and is read-only.
func (h *Handler) keyViews(ctx context.Context, page string, filter func(settings.Key) bool) ([]uiKey, error) {
	rows, err := h.st.SettingRows(ctx)
	if err != nil {
		return nil, err
	}
	stored := map[string]store.SettingRow{}
	for _, row := range rows {
		stored[row.Key] = row
	}
	keys := []uiKey{}
	for _, k := range settings.All() {
		if !filter(k) {
			continue
		}
		u := uiKey{Name: k.Name, Group: k.Group, Type: string(k.Type), Default: k.Default, Options: k.Options, Doc: k.Doc,
			Secret: k.Secret, Bootstrap: k.Bootstrap, EnvOnly: k.EnvOnly, Aliases: k.Aliases, Source: sourceDefault}
		if p := pageOf(k); p != page {
			u.ManagedBy = p
		}
		row, inStore := stored[k.Name]
		storedValue := inStore && !k.FromEnvOnly() && !row.Broken && strings.TrimSpace(row.Value) != ""
		switch {
		case store.EnvHas(h.env, k.Name):
			u.Source, u.Set, u.ReadOnly, u.StoredToo = sourceEnv, true, true, storedValue
			if !k.Secret {
				u.Value = settings.String(store.Source(h.env, nil), k.Name, "")
			}
		case storedValue:
			u.Source, u.Set = sourceStore, true
			if !k.Secret {
				u.Value = row.Value
			}
		}
		if inStore {
			at := row.UpdatedAt
			u.UpdatedAt, u.Broken = &at, row.Broken
		}
		if k.FromEnvOnly() || u.ManagedBy != "" {
			u.ReadOnly = true
		}
		keys = append(keys, u)
	}
	return keys, nil
}

// saveRequest is {values: {KEY: "…"}, unset: ["KEY"]}. An empty value is the same as unset.
type saveRequest struct {
	Values map[string]string `json:"values"`
	Unset  []string          `json:"unset"`
}

// saveResult is what was written: set and unset (with the secrets wiped by an address change in cleared).
type saveResult struct {
	set     map[string]string
	unset   []string
	cleared []string
}

// changed returns the names of the written keys in alphabetical order.
func (s saveResult) changed() []string {
	out := slices.Concat(slices.Collect(maps.Keys(s.set)), s.unset)
	slices.Sort(out)
	return slices.Compact(out)
}

func (h *Handler) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	var req saveRequest
	if !httpjson.Read(w, r, &req, maxBody) {
		return
	}
	res, ok := h.save(w, r, settings.PageSettings, req)
	if !ok {
		return
	}
	resp := map[string]any{"ok": true, "restart_pending": h.pending.Load()}
	if len(res.cleared) > 0 {
		resp["cleared"] = res.cleared
	}
	httpjson.Write(w, http.StatusOK, resp)
}

// save edits the keys of page page in the database. All or nothing: an error in one key saves none;
// ok=false means the error response is already written.
func (h *Handler) save(w http.ResponseWriter, r *http.Request, page string, req saveRequest) (res saveResult, ok bool) {
	ctx := r.Context()
	set := map[string]string{}
	unset := slices.Clone(req.Unset)
	for name, v := range req.Values {
		k, ok := settings.Get(name)
		if !ok {
			httpjson.Error(w, http.StatusBadRequest, name+": нет такой настройки")
			return res, false
		}
		if !k.Secret {
			v = strings.TrimSpace(v)
		}
		if strings.TrimSpace(v) == "" {
			unset = append(unset, name)
			continue
		}
		if err := settings.Check(k, v); err != nil {
			httpjson.Error(w, http.StatusBadRequest, err.Error())
			return res, false
		}
		set[name] = v
	}
	for _, name := range append(slices.Collect(maps.Keys(set)), unset...) {
		k, ok := settings.Get(name)
		switch {
		case !ok:
			httpjson.Error(w, http.StatusBadRequest, name+": нет такой настройки")
			return res, false
		case k.FromEnvOnly():
			httpjson.Error(w, http.StatusConflict, name+": задаётся только окружением")
			return res, false
		case pageOf(k) != page:
			httpjson.Error(w, http.StatusConflict, name+": правится на своей странице ("+pageOf(k)+")")
			return res, false
		case store.EnvHas(h.env, name):
			httpjson.Error(w, http.StatusConflict, name+": задан окружением, правится в деплое")
			return res, false
		}
	}
	cleared, err := h.dropMovedSecrets(r, set, &unset)
	var moved *movedSecretError
	switch {
	case errors.As(err, &moved):
		httpjson.Error(w, http.StatusConflict, err.Error())
		return res, false
	case err != nil:
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return res, false
	}
	if err := h.checkConfig(r, set, unset); err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return res, false
	}
	u, _ := auth.UserFrom(ctx)
	err = h.st.InTx(ctx, func(tx *store.Tx) error {
		for name, v := range set {
			if err := tx.PutSetting(ctx, name, v, u.ID); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		for _, name := range unset {
			if err := tx.DeleteSetting(ctx, name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return res, false
	}
	if len(set)+len(unset) > 0 {
		h.pending.Store(true)
	}
	h.log.Info("settings saved in the web UI", "page", page, "user", u.ID, "set", strings.Join(slices.Sorted(maps.Keys(set)), ","),
		"unset", strings.Join(unset, ","), "cleared", strings.Join(cleared, ","))
	return saveResult{set: set, unset: unset, cleared: cleared}, true
}

// movedSecretError: an address changes while its secret is set by the environment.
type movedSecretError struct{ addr, secret string }

// Error is shown verbatim in the web UI: "<secret> is set by the environment and would go to the
// new address; change both in the deployment".
func (e *movedSecretError) Error() string {
	return e.addr + ": " + e.secret + " задан окружением и ушёл бы на новый адрес; меняйте оба в деплое"
}

// dropMovedSecrets: an address from addressSecrets changes, so its secrets not entered in the same
// request are added to unset (cleared lists which). A secret from the environment is an error: it
// cannot be wiped from here, and the hub must not send it to the new address.
func (h *Handler) dropMovedSecrets(r *http.Request, set map[string]string, unset *[]string) (cleared []string, err error) {
	snap, _, err := h.st.Settings(r.Context())
	if err != nil {
		return nil, err
	}
	before := store.Source(h.env, snap)
	for addr, secrets := range addressSecrets {
		next, touched := set[addr]
		if !touched && !slices.Contains(*unset, addr) {
			continue
		}
		if strings.TrimSpace(next) == strings.TrimSpace(settings.String(before, addr, "")) {
			continue
		}
		for _, sk := range secrets {
			if _, typed := set[sk]; typed || slices.Contains(*unset, sk) {
				continue
			}
			switch {
			case store.EnvHas(h.env, sk):
				return nil, &movedSecretError{addr: addr, secret: sk}
			case settings.Has(before, sk):
				*unset = append(*unset, sk)
				cleared = append(cleared, sk)
			}
		}
	}
	slices.Sort(cleared)
	return cleared, nil
}

// checkConfig reports whether the hub starts with these settings: the hub check (New, check) on the
// database snapshot with the edit. An error naming a key that was not edited existed before, so it
// does not block the save. UI text below: "the hub does not start with this value: …".
func (h *Handler) checkConfig(r *http.Request, set map[string]string, unset []string) error {
	if h.check == nil {
		return nil
	}
	snap, _, err := h.st.Settings(r.Context())
	if err != nil {
		return err
	}
	for k, v := range set {
		snap[k] = v
	}
	for _, k := range unset {
		delete(snap, k)
	}
	err = h.check(store.Source(h.env, snap))
	if err == nil {
		return nil
	}
	for _, line := range strings.Split(err.Error(), "\n") {
		for name := range set {
			if strings.Contains(line, name) {
				return fmt.Errorf("с этим значением хаб не стартует: %s", line)
			}
		}
	}
	return nil
}
