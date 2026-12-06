package providers

import (
	"fmt"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// ResolveLLM errors word for word, with what the function had filled in by the error.
func TestResolveLLMErrors(t *testing.T) {
	for _, c := range []struct {
		src  settings.Map
		want string
	}{
		{settings.Map{"LLM_PROVIDER": "Gemini"},
			`{Provider: Model: Effort: BaseURL: APIKey: ModelKey: APIKeyKey: Missing:} LLM_PROVIDER="gemini": want anthropic or openai`},
		{settings.Map{"LLM_API_KEY": "sk-ant-x", "LLM_MODEL": "m", "LLM_EFFORT": "Turbo"},
			`{Provider: Model:m Effort:turbo BaseURL: APIKey:sk-ant-x ModelKey:LLM_MODEL APIKeyKey:LLM_API_KEY Missing:} LLM_EFFORT="turbo": want one of low, medium, high, xhigh, max`},
		{settings.Map{"LLM_BASE_URL": "ollama:11434"},
			"{Provider: Model: Effort: BaseURL: APIKey: ModelKey: APIKeyKey: Missing:} " + checkURL("LLM_BASE_URL", "ollama:11434", "http", "https").Error()},
		{settings.Map{"NEBIUS_API_KEY": "n", "TOKENFACTORY_BASE_URL": "ftp://gate/v1"},
			"{Provider: Model: Effort: BaseURL:ftp://gate/v1 APIKey:n ModelKey: APIKeyKey:NEBIUS_API_KEY Missing:} " + checkURL("TOKENFACTORY_BASE_URL", "ftp://gate/v1", "http", "https").Error()},
	} {
		got, err := ResolveLLM(c.src)
		if err == nil {
			t.Fatalf("%v: want an error, got %+v", c.src, got)
		}
		if s := fmt.Sprintf("%+v %v", got, err); s != c.want {
			t.Errorf("%v:\ngot  %s\nwant %s", c.src, s, c.want)
		}
	}
}
