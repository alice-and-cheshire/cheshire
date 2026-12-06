package providers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// journalWriter is a fakeWriter that remembers the order of writes and refuses on the key fail.
type journalWriter struct {
	fakeWriter
	calls *[]string
	fail  string
}

func (w journalWriter) SetSetting(ctx context.Context, key, value string) error {
	*w.calls = append(*w.calls, key+"="+value)
	if key == w.fail {
		return errors.New("disk full")
	}
	return w.fakeWriter.SetSetting(ctx, key, value)
}

// A whole save: the order of writes, the response, the log line; a key entered again on an
// address change is written, not wiped; a storage refusal is a 500 with the key name, and nothing
// is written after it.
func TestAPISaveJournal(t *testing.T) {
	store := settings.Map{"TTS_URL": "http://tts/v1", "TTS_API_KEY": "old-key", "LLM_BASE_URL": "http://ollama:11434/v1",
		"LLM_MODEL": "qwen3:8b", "LLM_API_KEY": "llm-old", "NEBIUS_API_KEY": "neb-old"}
	a := newAPI(settings.Map{}, store, true)
	var calls []string
	a.Writer = journalWriter{fakeWriter{store}, &calls, ""}
	var logs bytes.Buffer
	a.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{ReplaceAttr: func(_ []string, at slog.Attr) slog.Attr {
		if at.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return at
	}}))

	// The LLM address changed: LLM_API_KEY was entered again and is written, NEBIUS_API_KEY is wiped.
	rec, _ := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"TTS_URL": "http://elsewhere/v1", "TTS_API_KEY": " new-key ", "LLM_BASE_URL": "http://vllm/v1",
			"LLM_API_KEY": "llm-new", "TTS_VOICE": ""},
		"clear": []string{"STT_PROMPT"},
	})
	const want = "LLM_API_KEY=llm-new LLM_BASE_URL=http://vllm/v1 NEBIUS_API_KEY= STT_PROMPT= TTS_API_KEY=new-key TTS_URL=http://elsewhere/v1 TTS_VOICE= | " +
		`{"ok":true,"restart_required":true,"cleared":["NEBIUS_API_KEY"],"configured":{` +
		`"llm":{"provider":"openai","model":"qwen3:8b","base_url":"http://vllm/v1","model_key":"LLM_MODEL","api_key_key":"LLM_API_KEY"},` +
		`"stt":{"provider":"none","model":"deepdml/faster-whisper-large-v3-turbo-ct2","language":"ru","prompt":"builtin","has_key":false,"missing":"STT_URL"},` +
		`"tts":{"provider":"openai","url":"http://elsewhere/v1","voice":"alloy","model":"tts-1","sample_rate":24000,"has_key":true}}}` + "\n | " +
		`level=INFO msg="provider settings saved" keys="[LLM_API_KEY LLM_BASE_URL NEBIUS_API_KEY STT_PROMPT TTS_API_KEY TTS_URL TTS_VOICE]"` + "\n"
	got := strings.Join(calls, " ") + " | " + rec.Body.String() + " | " + logs.String()
	if rec.Code != http.StatusOK || got != want {
		t.Fatalf("%d\n%s", rec.Code, got)
	}

	calls = nil
	a.Writer = journalWriter{fakeWriter{store}, &calls, "TTS_VOICE"}
	rec, _ = call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", map[string]any{
		"values": map[string]string{"TTS_VOICE": "nova", "TTS_MODEL": "tts-2"}})
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"error":"TTS_VOICE: disk full"}`+"\n" ||
		strings.Join(calls, " ") != "TTS_MODEL=tts-2 TTS_VOICE=nova" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, calls)
	}
}

// candidate's refusals word for word (both save and test see them): a foreign key in values and in
// clear, a value that cannot be understood, a config that cannot be built.
func TestAPICandidateRefusals(t *testing.T) {
	a := newAPI(settings.Map{}, settings.Map{"ANTHROPIC_API_KEY": "a", "LLM_EFFORT": "turbo"}, true)
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"values": map[string]string{"HASS_TOKEN": "x"}}, "HASS_TOKEN: not a provider setting"},
		{map[string]any{"clear": []string{"HASS_URL"}}, "HASS_URL: not a provider setting"},
		{map[string]any{"values": map[string]string{"LLM_PROVIDER": "gemini"}}, "LLM_PROVIDER: одно из anthropic, openai"},
		{map[string]any{"values": map[string]string{"LLM_BASE_URL": "ollama:11434"}}, "LLM_BASE_URL: нужен URL со схемой и хостом"},
		// A saved value that cannot be parsed refuses an edit next to it as well.
		{map[string]any{"values": map[string]string{"TTS_VOICE": "nova"}}, `LLM_EFFORT="turbo": want one of low, medium, high, xhigh, max`},
	} {
		rec, out := call(t, a, auth.RoleAdmin, "POST", "/ui/api/providers/save", c.body)
		if rec.Code != http.StatusBadRequest || out["error"] != c.want {
			t.Errorf("%v: %d %s", c.body, rec.Code, rec.Body)
		}
	}
}
