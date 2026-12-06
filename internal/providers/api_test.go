package providers

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"

	"github.com/gorilla/websocket"
)

// fakeProviders fakes every provider kind in one server: Anthropic Messages and models, OpenAI
// Chat Completions and models, /audio/transcriptions, /audio/speech and the speech stream over
// WebSocket. keys are the keys it accepts (empty means no key).
type fakeProviders struct {
	srv   *httptest.Server
	mu    sync.Mutex
	auth  []string // Authorization / x-api-key of all requests
	paths []string
}

func loudPCM(n int) []byte {
	b := make([]byte, 2*n)
	for i := range n {
		v := int16(8000)
		if i%2 == 1 {
			v = -8000
		}
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func newFakeProviders(t *testing.T) *fakeProviders {
	t.Helper()
	f := &fakeProviders{}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Api-Key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		f.mu.Lock()
		f.auth, f.paths = append(f.auth, key), append(f.paths, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		if key == "bad" {
			http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/anthropic/v1/models/claude-haiku-5-5":
			_, _ = io.WriteString(w, `{"type":"model","id":"claude-haiku-5-5-20261001","display_name":"Haiku","created_at":"2026-10-01T00:00:00Z"}`)
		case r.URL.Path == "/anthropic/v1/messages":
			_, _ = io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Работаю."}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
		case r.URL.Path == "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen3:8b"}]}`)
		case r.URL.Path == "/v1/chat/completions":
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Да."},"finish_reason":"stop"}]}`)
		case r.URL.Path == "/v1/audio/transcriptions":
			_ = json.NewEncoder(w).Encode(map[string]any{"text": TestPhrase})
		case r.URL.Path == "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/pcm")
			_, _ = w.Write(loudPCM(4800))
		case r.URL.Path == "/v1/audio/speech/stream":
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
			for {
				var ev struct{ Type string }
				if err := c.ReadJSON(&ev); err != nil {
					return
				}
				if ev.Type == "input.done" {
					_ = c.WriteMessage(websocket.BinaryMessage, loudPCM(4800))
					_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeProviders) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auth...)
}

// fakeWriter is a settings storage: it writes into the Map the source reads.
type fakeWriter struct {
	settings.Map
}

func (w fakeWriter) SetSetting(_ context.Context, key, value string) error {
	if value == "" {
		delete(w.Map, key)
	} else {
		w.Map[key] = value
	}
	return nil
}

func newAPI(env, store settings.Map, writable bool) *API {
	a := &API{Settings: settings.Layered(env, store), Env: env, Timeout: 10 * time.Second}
	if writable {
		a.Writer = fakeWriter{store}
	}
	if c, err := Resolve(a.Settings); err == nil {
		a.Running = c.Info()
	}
	return a
}

func call(t *testing.T, a *API, role auth.Role, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	req = req.WithContext(auth.WithUser(req.Context(), auth.User{Role: role}))
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestAPIGetHidesSecrets(t *testing.T) {
	env := settings.Map{"ANTHROPIC_API_KEY": "sk-ant-env-HIDDEN1", "SPEACHES_URL": "http://whisper/v1"}
	store := settings.Map{"TTS_URL": "http://tts/v1", "TTS_API_KEY": "HIDDEN2"}
	a := newAPI(env, store, true)
	rec, out := call(t, a, auth.RoleAdmin, "GET", "/ui/api/providers", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if strings.Contains(body, "HIDDEN") {
		t.Fatalf("secret in the response: %s", body)
	}
	byKey := map[string]map[string]any{}
	for _, s := range out["settings"].([]any) {
		m := s.(map[string]any)
		byKey[m["key"].(string)] = m
	}
	if k := byKey["ANTHROPIC_API_KEY"]; k["set"] != true || k["source"] != "env" || k["read_only"] != true {
		t.Fatalf("key from the environment: %v", k)
	}
	if k := byKey["STT_URL"]; k["source"] != "env" || k["env_name"] != "SPEACHES_URL" || k["value"] != "http://whisper/v1" {
		t.Fatalf("address under the old name: %v", k)
	}
	if k := byKey["TTS_API_KEY"]; k["set"] != true || k["source"] != "store" || k["read_only"] == true || k["value"] != nil {
		t.Fatalf("key from the storage: %v", k)
	}
	if out["writable"] != true || out["restart_required"] != false {
		t.Fatalf("%v", out)
	}
	running := out["running"].(map[string]any)
	if running["tts"].(map[string]any)["provider"] != "openai" || running["llm"].(map[string]any)["provider"] != "anthropic" {
		t.Fatalf("running %v", running)
	}

	if rec, _ := call(t, a, auth.RoleMember, "GET", "/ui/api/providers", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("for a member: %d", rec.Code)
	}
}

func TestAPISave(t *testing.T) {
	env := settings.Map{"SPEACHES_URL": "http://whisper/v1"}
	store := settings.Map{"TTS_URL": "http://tts/v1", "TTS_API_KEY": "old-key", "TTS_VOICE": "alloy"}
	a := newAPI(env, store, true)

	// An empty string for a secret means "do not change"; an empty non-secret is wiped.
	rec, out := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"LLM_PROVIDER": "openai", "LLM_BASE_URL": "http://ollama:11434/v1", "LLM_MODEL": "qwen3:8b",
			"TTS_API_KEY": "", "TTS_VOICE": ""},
	})
	if rec.Code != 200 || out["restart_required"] != true {
		t.Fatal(rec.Code, rec.Body)
	}
	if store["LLM_MODEL"] != "qwen3:8b" || store["TTS_API_KEY"] != "old-key" || store["TTS_VOICE"] != "" {
		t.Fatalf("storage: %v", store)
	}

	// A key from the environment cannot be changed in the UI.
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"STT_URL": "http://other/v1"}}); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "SPEACHES_URL") {
		t.Fatalf("environment: %d %s", rec.Code, rec.Body)
	}
	// A value that cannot be understood is not saved.
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"TTS_SAMPLE_RATE": "fast"}}); rec.Code != http.StatusBadRequest || store["TTS_SAMPLE_RATE"] != "" {
		t.Fatalf("garbage: %d %v", rec.Code, store)
	}
	// A foreign key is not a provider setting.
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"HASS_TOKEN": "x"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign key: %d", rec.Code)
	}
	// The synthesis address changed and the key was not entered again: the saved key is wiped.
	rec, out = call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"TTS_URL": "http://elsewhere/v1"}})
	if rec.Code != 200 || store["TTS_API_KEY"] != "" || store["TTS_URL"] != "http://elsewhere/v1" {
		t.Fatalf("address change: %d %s %v", rec.Code, rec.Body, store)
	}
	if cl, _ := out["cleared"].([]any); len(cl) != 1 || cl[0] != "TTS_API_KEY" {
		t.Fatalf("cleared %v", out["cleared"])
	}
	// clear wipes explicitly.
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{"clear": []string{"LLM_MODEL"}}); rec.Code != 200 || store["LLM_MODEL"] != "" {
		t.Fatalf("clear: %d %v", rec.Code, store)
	}

	// Without a storage there is nowhere to save.
	ro := newAPI(env, settings.Map{}, false)
	if rec, _ := call(t, ro, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"TTS_URL": "http://x/v1"}}); rec.Code != http.StatusConflict {
		t.Fatalf("without a storage: %d", rec.Code)
	}
}

func TestAPITestEachProvider(t *testing.T) {
	f := newFakeProviders(t)
	base := f.srv.URL
	for _, c := range []struct {
		name, kind string
		store      settings.Map
		values     map[string]string
		wantKey    string
	}{
		{"anthropic", "llm", settings.Map{"LLM_PROVIDER": "anthropic", "LLM_API_KEY": "sk-ant-k", "LLM_BASE_URL": base + "/anthropic"}, nil, "sk-ant-k"},
		{"openai-compatible (ollama, no key)", "llm", settings.Map{}, map[string]string{"LLM_BASE_URL": base + "/v1", "LLM_MODEL": "qwen3:8b"}, ""},
		{"stt", "stt", settings.Map{"STT_URL": base + "/v1", "STT_API_KEY": "stt-k", "TTS_URL": base + "/v1"}, nil, "stt-k"},
		{"tts openai", "tts", settings.Map{"STT_URL": base + "/v1", "TTS_URL": base + "/v1", "TTS_API_KEY": "tts-k"}, nil, "tts-k"},
		{"tts stream", "tts", settings.Map{"STT_URL": base + "/v1", "TTS_URL": "ws" + strings.TrimPrefix(base, "http") + "/v1/audio/speech/stream"}, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := len(f.keys())
			a := newAPI(settings.Map{}, c.store, true)
			rec, out := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{"kind": c.kind, "values": c.values})
			if rec.Code != 200 || out["ok"] != true {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			keys := f.keys()[before:]
			if len(keys) == 0 || !contains(keys, c.wantKey) {
				t.Fatalf("request keys %q, want %q", keys, c.wantKey)
			}
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// A test with a new address does not send the saved key there: the page does not give keys away.
func TestAPITestDoesNotLeakKeys(t *testing.T) {
	f := newFakeProviders(t)
	store := settings.Map{"LLM_PROVIDER": "openai", "LLM_API_KEY": "saved-secret", "LLM_BASE_URL": "https://api.example/v1", "LLM_MODEL": "qwen3:8b"}
	a := newAPI(settings.Map{}, store, true)
	rec, out := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{
		"kind": "llm", "values": map[string]string{"LLM_BASE_URL": f.srv.URL + "/v1"}})
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	for _, k := range f.keys() {
		if k == "saved-secret" {
			t.Fatal("saved key went to the new address")
		}
	}
	if w, _ := out["warning"].(string); !strings.Contains(w, "address changed") {
		t.Fatalf("warning %v", out)
	}
}

func TestAPITestFailures(t *testing.T) {
	f := newFakeProviders(t)
	a := newAPI(settings.Map{}, settings.Map{"ANTHROPIC_API_KEY": "bad", "LLM_BASE_URL": f.srv.URL + "/anthropic"}, false)
	_, out := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{"kind": "llm"})
	if out["ok"] != false || !strings.Contains(rec(out), "401") {
		t.Fatalf("bad key: %v", out)
	}
	// Nothing configured: the error says which variable is missing.
	a = newAPI(settings.Map{}, settings.Map{}, false)
	_, out = call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{"kind": "stt"})
	if out["ok"] != false || !strings.Contains(rec(out), "set TTS_URL") {
		t.Fatalf("not configured: %v", out)
	}
	if r, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{"kind": "vision"}); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown kind: %d", r.Code)
	}
}

// rec collects the error texts of the test steps.
func rec(out map[string]any) string {
	var b strings.Builder
	steps, _ := out["steps"].([]any)
	for _, s := range steps {
		if e, ok := s.(map[string]any)["error"].(string); ok {
			b.WriteString(e + "; ")
		}
	}
	return b.String()
}

func TestFromSettingsNotConfigured(t *testing.T) {
	set, err := FromSettings(context.Background(), nil, settings.Map{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.STT.Transcribe(context.Background(), strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "STT_URL") {
		t.Fatalf("STT: %v", err)
	}
	if _, err := set.TTS.Session(context.Background()); err == nil {
		t.Fatal("TTS")
	}
	for _, err := range set.LLM.GenerateContent(context.Background(), nil, false) {
		if err == nil {
			t.Fatal("LLM")
		}
	}
	if len(set.Info.Missing()) != 3 {
		t.Fatalf("%v", set.Info.Missing())
	}
}

// liveReader is a storage the page rereads on every request.
type liveReader struct{ env, store settings.Map }

func (r liveReader) CurrentSettings(context.Context) (settings.Source, error) {
	return settings.Layered(r.env, r.store), nil
}

// The hub reads settings once at startup; after a save the page shows what was saved and
// "restart required", if it has a Reader.
func TestAPIReaderShowsSavedBeforeRestart(t *testing.T) {
	env := settings.Map{}
	store := settings.Map{"STT_URL": "http://whisper/v1"}
	startup := settings.Map{"STT_URL": "http://whisper/v1"} // the startup snapshot, never changes
	a := &API{Settings: startup, Env: env, Writer: fakeWriter{store}, Reader: liveReader{env, store}, Timeout: 10 * time.Second}
	if c, err := Resolve(a.Settings); err == nil {
		a.Running = c.Info()
	}
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"STT_MODEL": "whisper-1"}}); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body)
	}
	rec, out := call(t, a, auth.RoleAdmin, "GET", "/ui/api/providers", nil)
	if rec.Code != 200 || out["restart_required"] != true {
		t.Fatalf("after save: %d %s", rec.Code, rec.Body)
	}
	for _, s := range out["settings"].([]any) {
		m := s.(map[string]any)
		if m["key"] == "STT_MODEL" && (m["value"] != "whisper-1" || m["source"] != "store") {
			t.Fatalf("saved value not visible: %v", m)
		}
	}
}

// storedReader is a liveReader that also returns the storage without the environment.
type storedReader struct{ liveReader }

func (r storedReader) StoredSettings(context.Context) (settings.Source, error) { return r.store, nil }

// Web search and agent settings are on the providers page: saved with a type check, "restart
// required" shows although they are not in Info; the saved value shows under an environment variable.
func TestAPISearchKind(t *testing.T) {
	env := settings.Map{"TAVILY_API_KEY": "tvly-env-HIDDEN"}
	store := settings.Map{"TAVILY_API_KEY": "tvly-stored-HIDDEN"}
	startup := settings.Layered(env, settings.Map{"TAVILY_API_KEY": "tvly-stored-HIDDEN"})
	a := &API{Settings: startup, Env: env, Writer: fakeWriter{store}, Reader: storedReader{liveReader{env, store}}, Timeout: 10 * time.Second}
	if c, err := Resolve(a.Settings); err == nil {
		a.Running = c.Info()
	}
	rec, out := call(t, a, auth.RoleAdmin, "GET", "/ui/api/providers", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "HIDDEN") || out["restart_required"] != false {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	for _, s := range out["settings"].([]any) {
		m := s.(map[string]any)
		if m["key"] == "TAVILY_API_KEY" && (m["kind"] != "search" || m["source"] != "env" || m["stored_too"] != true) {
			t.Fatalf("TAVILY_API_KEY: %v", m)
		}
	}
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"kind": "search", "values": map[string]string{"ALICE_MAX_SEARCHES": "many"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("not an int: %d", rec.Code)
	}
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"kind": "search", "values": map[string]string{"TAVILY_API_KEY": "x"}}); rec.Code != http.StatusConflict {
		t.Fatalf("key from the environment: %d", rec.Code)
	}
	rec, out = call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"kind": "search", "values": map[string]string{"ALICE_MAX_SEARCHES": "5", "TAVILY_SEARCH_DEPTH": "advanced"}})
	if rec.Code != 200 || out["restart_required"] != true || store["ALICE_MAX_SEARCHES"] != "5" {
		t.Fatalf("save: %d %s %v", rec.Code, rec.Body, store)
	}
	if rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/test", map[string]any{"kind": "search"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("search has no test: %d", rec.Code)
	}
}

// The providers page shows exactly the catalog keys with the providers page.
func TestKeysMatchCatalogPage(t *testing.T) {
	var want []string
	for _, k := range settings.All() {
		if k.Page() == settings.PageProviders {
			want = append(want, k.Name)
		}
	}
	got := Keys()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("Keys %v, catalog %v", got, want)
	}
}
