package providers

// api.go: the providers page in the UI (docs/providers.md, "UI and its API"): what is chosen and
// where it comes from, testing a provider before saving, and writing settings to the storage. Keys
// are write-only: the response says "set" but never gives the value. Settings are read at
// startup, so what is saved takes effect after a hub restart.

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// SettingsWriter is the settings storage the providers page writes to. The STORE branch's
// settings source implements it (state.Settings); without a storage the page is read-only.
// value "" deletes the saved value.
type SettingsWriter interface {
	SetSetting(ctx context.Context, key, value string) error
}

// SettingsReader returns a fresh view of the settings (environment over storage) on every page
// request: the hub reads settings once at startup, and after a save the page must show what was
// saved and "restart required". Without it the page sees the startup settings.
type SettingsReader interface {
	CurrentSettings(ctx context.Context) (settings.Source, error)
}

// StoredReader returns what the storage holds by itself, without the environment: the page shows
// that a saved value already sits under an environment variable. Optional.
type StoredReader interface {
	StoredSettings(ctx context.Context) (settings.Source, error)
}

// The page's keys by kind; Legacy are the old names that are still read. search is web search and
// the agent setting next to it: Tavily has one address, so the "address changed, key is wiped"
// rule does not apply to this kind, and neither does testing.
var (
	llmKeys    = []string{"LLM_PROVIDER", "LLM_API_KEY", "LLM_MODEL", "LLM_EFFORT", "LLM_BASE_URL", "ALICE_CONVERSATION_IDLE"}
	llmLegacy  = []string{"ANTHROPIC_API_KEY", "CLAUDE_MODEL", "NEBIUS_API_KEY", "MODEL", "TOKENFACTORY_BASE_URL"}
	sttKeys    = []string{"STT_URL", "STT_MODEL", "STT_API_KEY", "STT_LANGUAGE", "STT_PROMPT"}
	ttsKeys    = []string{"TTS_PROVIDER", "TTS_URL", "TTS_VOICE", "TTS_MODEL", "TTS_API_KEY", "TTS_SAMPLE_RATE", "TTS_LANGUAGE"}
	searchKeys = []string{"TAVILY_API_KEY", "TAVILY_SEARCH_DEPTH", "ALICE_MAX_SEARCHES"}
	secretKeys = map[string][]string{
		"llm": {"LLM_API_KEY", "ANTHROPIC_API_KEY", "NEBIUS_API_KEY"},
		"stt": {"STT_API_KEY"},
		"tts": {"TTS_API_KEY"},
	}
	// agentKeys are keys not in Info: "restart required" for their edits is found by comparing
	// with the startup values.
	agentKeys = []string{"ALICE_CONVERSATION_IDLE", "TAVILY_API_KEY", "TAVILY_SEARCH_DEPTH", "ALICE_MAX_SEARCHES"}
)

// Keys returns all keys of the providers page (new and old names).
func Keys() []string {
	return slices.Concat(llmKeys, llmLegacy, sttKeys, ttsKeys, searchKeys)
}

func kindOf(key string) string {
	switch {
	case slices.Contains(llmKeys, key), slices.Contains(llmLegacy, key):
		return "llm"
	case slices.Contains(sttKeys, key):
		return "stt"
	case slices.Contains(ttsKeys, key):
		return "tts"
	case slices.Contains(searchKeys, key):
		return "search"
	}
	return ""
}

// agentChanged reports whether an agent key now differs from the one the hub started with.
func (a *API) agentChanged(cur settings.Source) bool {
	for _, k := range agentKeys {
		if strings.TrimSpace(settings.Raw(cur, k)) != strings.TrimSpace(settings.Raw(a.Settings, k)) {
			return true
		}
	}
	return false
}

// API holds the routes of the providers page.
type API struct {
	// Settings is the source the hub was built from (environment over storage).
	Settings settings.Source
	// Env is the environment: a key set there is read-only in the UI. nil means settings.Env.
	Env settings.Source
	// Writer is the storage; nil means there is nowhere to save.
	Writer SettingsWriter
	// Reader returns fresh settings per request; nil means Settings.
	Reader SettingsReader
	// Running is what the hub has been running with since startup.
	Running Info
	Log     *slog.Logger
	// Timeout caps one test; 0 means 45 s.
	Timeout time.Duration
}

// Handler serves GET /ui/api/providers, POST /ui/api/providers/test and POST
// /ui/api/providers/save, all for administrators only. main sets up login (protect) and POST
// protection (httpjson.Guard).
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ui/api/providers", a.handleGet)
	mux.HandleFunc("POST /ui/api/providers/test", a.handleTest)
	mux.HandleFunc("POST /ui/api/providers/save", a.handleSave)
	return auth.Require(auth.RoleAdmin, mux)
}

// current returns the settings for the request: fresh ones from Reader, otherwise the startup ones.
func (a *API) current(ctx context.Context) (settings.Source, error) {
	if a.Reader == nil {
		return a.Settings, nil
	}
	return a.Reader.CurrentSettings(ctx)
}

func (a *API) env() settings.Source {
	if a.Env != nil {
		return a.Env
	}
	return settings.Env
}

// SettingView is one setting on the page.
type SettingView struct {
	Key     string   `json:"key"`
	Kind    string   `json:"kind"`
	Legacy  bool     `json:"legacy,omitempty"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
	Doc     string   `json:"doc"`
	Secret  bool     `json:"secret,omitempty"`
	Set     bool     `json:"set"`
	// Value is set for non-secret settings only.
	Value string `json:"value,omitempty"`
	// Source is env, store or "" (not set).
	Source string `json:"source,omitempty"`
	// EnvName is the name the key is set under in the environment (an old name too).
	EnvName string `json:"env_name,omitempty"`
	// ReadOnly: set by the environment, cannot be changed in the UI (saving without a storage is
	// not possible at all; the response's writable says so).
	ReadOnly bool `json:"read_only,omitempty"`
	// StoredToo: set by the environment, and the storage has its own value, which takes effect
	// once the variable is removed from the deployment (cheshire-hub settings import-env).
	StoredToo bool `json:"stored_too,omitempty"`
}

// envName returns the name the key is set under in the environment; "" when not set.
func envName(env settings.Source, key string) string {
	names := []string{key}
	if k, ok := settings.Get(key); ok {
		names = append(names, k.Aliases...)
	}
	for _, n := range names {
		if v, ok := env.Lookup(n); ok && strings.TrimSpace(v) != "" {
			return n
		}
	}
	return ""
}

// stored returns the storage without the environment; nil means unknown (no StoredReader).
func (a *API) stored(ctx context.Context) settings.Source {
	r, ok := a.Reader.(StoredReader)
	if !ok {
		return nil
	}
	src, err := r.StoredSettings(ctx)
	if err != nil {
		return nil
	}
	return src
}

func (a *API) views(cur, stored settings.Source) []SettingView {
	out := make([]SettingView, 0, len(Keys()))
	for _, key := range Keys() {
		k, _ := settings.Get(key)
		v := SettingView{Key: key, Kind: kindOf(key), Legacy: slices.Contains(llmLegacy, key), Type: string(k.Type),
			Options: k.Options, Default: k.Default, Doc: k.Doc, Secret: k.Secret}
		if n := envName(a.env(), key); n != "" {
			v.Source, v.EnvName, v.ReadOnly, v.Set = "env", n, true, true
			if stored != nil {
				_, v.StoredToo = stored.Lookup(key)
			}
		} else if settings.Has(cur, key) {
			v.Source, v.Set = "store", true
		}
		if v.Set && !v.Secret {
			v.Value = settings.Raw(cur, key)
		}
		out = append(out, v)
	}
	return out
}

// overviewResponse — GET /ui/api/providers.
type overviewResponse struct {
	// Writable: there is a storage, saving is possible.
	Writable bool `json:"writable"`
	// Running is what the hub runs with; Configured is what it will run with after a restart.
	Running    Info   `json:"running"`
	Configured *Info  `json:"configured,omitempty"`
	Error      string `json:"error,omitempty"`
	// RestartRequired: what is saved differs from what the hub runs with.
	RestartRequired bool          `json:"restart_required"`
	Settings        []SettingView `json:"settings"`
}

func (a *API) handleGet(w http.ResponseWriter, r *http.Request) {
	cur, err := a.current(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "settings: "+err.Error())
		return
	}
	resp := overviewResponse{Writable: a.Writer != nil, Running: a.Running, Settings: a.views(cur, a.stored(r.Context()))}
	if c, err := Resolve(cur); err != nil {
		resp.Error = err.Error()
	} else {
		info := c.Info()
		resp.Configured = &info
		resp.RestartRequired = !reflect.DeepEqual(info, a.Running) || a.agentChanged(cur)
	}
	httpjson.Write(w, http.StatusOK, resp)
}

// changeRequest is the body of test and save.
type changeRequest struct {
	Kind string `json:"kind"`
	// Values are the new values; an empty string for a secret means "do not change".
	Values map[string]string `json:"values"`
	// Clear wipes saved values.
	Clear []string `json:"clear"`
}

// overlay applies edits on top of the source: set wins, drop means "as if not set".
type overlay struct {
	base settings.Source
	set  map[string]string
	drop map[string]bool
}

func (o overlay) Lookup(key string) (string, bool) {
	if v, ok := o.set[key]; ok && strings.TrimSpace(v) != "" {
		return v, true
	}
	if o.drop[key] {
		return "", false
	}
	return o.base.Lookup(key)
}

// endpoint is where the provider of kind goes with the key: if the address changed, the saved key
// does not go there (otherwise the page would hand the key to any address typed into it).
func endpoint(c Config, kind string) string {
	switch kind {
	case "llm":
		return c.LLM.Provider + " " + c.LLM.BaseURL
	case "stt":
		return c.STT.URL
	case "tts":
		return c.TTS.Provider + " " + c.TTS.URL
	}
	return ""
}

// candidate returns the settings with the edits of req. dropped are the kinds whose old keys were
// discarded because the address changed and the key was not entered again.
func (a *API) candidate(cur settings.Source, req changeRequest) (src settings.Source, c Config, dropped []string, err error) {
	set, drop, err := parseChange(req)
	if err != nil {
		return nil, c, nil, err
	}
	current, curErr := Resolve(cur)
	first := overlay{base: cur, set: set, drop: drop}
	c, err = Resolve(first)
	if err != nil {
		return nil, c, nil, &badRequest{err.Error()}
	}
	for _, kind := range []string{"llm", "stt", "tts"} {
		if curErr == nil && endpoint(c, kind) == endpoint(current, kind) {
			continue
		}
		if dropSavedKeys(cur, set, drop, kind) {
			dropped = append(dropped, kind)
		}
	}
	src = overlay{base: cur, set: set, drop: drop}
	if c, err = Resolve(src); err != nil {
		return nil, c, nil, &badRequest{err.Error()}
	}
	return src, c, dropped, nil
}

// parseChange returns the edits of req: set is what to write, drop is what to wipe (an empty
// non-secret and clear). An empty secret means "do not change".
func parseChange(req changeRequest) (set map[string]string, drop map[string]bool, err error) {
	set = map[string]string{}
	drop = map[string]bool{}
	for k, v := range req.Values {
		if kindOf(k) == "" {
			return nil, nil, &badRequest{k + ": not a provider setting"}
		}
		k2, _ := settings.Get(k)
		if strings.TrimSpace(v) == "" {
			if !k2.Secret {
				drop[k] = true // an empty non-secret is wiped
			}
			continue
		}
		if err := settings.Check(k2, v); err != nil {
			return nil, nil, &badRequest{err.Error()}
		}
		set[k] = v
	}
	for _, k := range req.Clear {
		if kindOf(k) == "" {
			return nil, nil, &badRequest{k + ": not a provider setting"}
		}
		drop[k] = true
	}
	return set, drop, nil
}

// dropSavedKeys marks in drop the saved keys of kind that were not entered again; true if at
// least one was marked.
func dropSavedKeys(cur settings.Source, set map[string]string, drop map[string]bool, kind string) bool {
	changed := false
	for _, k := range secretKeys[kind] {
		if _, typed := set[k]; !typed && settings.Has(cur, k) {
			drop[k], changed = true, true
		}
	}
	return changed
}

type badRequest struct{ msg string }

func (e *badRequest) Error() string { return e.msg }

func (a *API) handleTest(w http.ResponseWriter, r *http.Request) {
	var req changeRequest
	if !httpjson.ReadWith(w, r, &req, maxBody, badBody) {
		return
	}
	if !slices.Contains([]string{"llm", "stt", "tts"}, req.Kind) {
		httpjson.Error(w, http.StatusBadRequest, "kind: want llm, stt or tts (search has no test)")
		return
	}
	cur, err := a.current(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "settings: "+err.Error())
		return
	}
	_, c, dropped, err := a.candidate(cur, req)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	var res TestResult
	if req.Kind == "llm" {
		res = TestLLM(ctx, NewLLM(c.LLM, timeout))
	} else {
		res = TestSpeech(ctx, req.Kind, NewTTS(c.TTS), NewSTT(c.STT))
	}
	if slices.Contains(dropped, req.Kind) {
		note := "the address changed, so the saved API key was not sent; type it again to test with a key"
		res.Warning = strings.TrimPrefix(res.Warning+"; "+note, "; ")
	}
	if a.Log != nil {
		a.Log.Info("provider test", "kind", res.Kind, "provider", res.Provider, "ok", res.OK)
	}
	httpjson.Write(w, http.StatusOK, res)
}

// saveResponse — POST /ui/api/providers/save.
type saveResponse struct {
	OK              bool     `json:"ok"`
	RestartRequired bool     `json:"restart_required"`
	Cleared         []string `json:"cleared,omitempty"`
	Configured      Info     `json:"configured"`
}

func (a *API) handleSave(w http.ResponseWriter, r *http.Request) {
	if a.Writer == nil {
		httpjson.Error(w, http.StatusConflict, "no settings store: set these variables in the hub's environment")
		return
	}
	var req changeRequest
	if !httpjson.ReadWith(w, r, &req, maxBody, badBody) {
		return
	}
	cur, err := a.current(r.Context())
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "settings: "+err.Error())
		return
	}
	_, c, dropped, err := a.candidate(cur, req)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	writes, cleared := saveWrites(cur, req, dropped)
	for k := range writes {
		if n := envName(a.env(), k); n != "" {
			httpjson.Error(w, http.StatusConflict, k+" is set by the environment ("+n+"); change it there")
			return
		}
	}
	keys, err := a.write(r.Context(), writes)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	if a.Log != nil {
		a.Log.Info("provider settings saved", "keys", keys)
	}
	info := c.Info()
	restart := !reflect.DeepEqual(info, a.Running)
	if after, err := a.current(r.Context()); err == nil {
		restart = restart || a.agentChanged(after)
	}
	httpjson.Write(w, http.StatusOK, saveResponse{OK: true, RestartRequired: restart, Cleared: cleared, Configured: info})
}

// saveWrites returns what to write: what was entered, what was wiped, and the keys of kinds whose
// address changed (cleared lists those keys, in order).
func saveWrites(cur settings.Source, req changeRequest, dropped []string) (writes map[string]string, cleared []string) {
	writes = map[string]string{}
	for k, v := range req.Values {
		if strings.TrimSpace(v) != "" {
			writes[k] = strings.TrimSpace(v)
		} else if k2, _ := settings.Get(k); !k2.Secret {
			writes[k] = ""
		}
	}
	for _, k := range req.Clear {
		writes[k] = ""
	}
	cleared = staleKeys(cur, req.Values, dropped)
	for _, k := range cleared {
		writes[k] = ""
	}
	return writes, cleared
}

// staleKeys returns the saved keys of the dropped kinds that were not entered again, in order.
func staleKeys(cur settings.Source, typed map[string]string, dropped []string) []string {
	var out []string
	for _, kind := range dropped {
		for _, k := range secretKeys[kind] {
			if strings.TrimSpace(typed[k]) == "" && settings.Has(cur, k) {
				out = append(out, k)
			}
		}
	}
	slices.Sort(out)
	return out
}

// write applies writes to the storage in key order; the first error stops writing and names the
// key.
func (a *API) write(ctx context.Context, writes map[string]string) ([]string, error) {
	keys := slices.Sorted(maps.Keys(writes))
	for _, k := range keys {
		if err := a.Writer.SetSetting(ctx, k, writes[k]); err != nil {
			return nil, errors.New(k + ": " + err.Error())
		}
	}
	return keys, nil
}

// maxBody caps the request body of the providers page; badBody is the start of the error text for
// a body that could not be parsed (on this page it is in English, as always).
const (
	maxBody = 64 << 10
	badBody = "bad request body: "
)
