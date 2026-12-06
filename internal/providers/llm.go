package providers

// llm.go: which model answers the turns: provider, key, model, effort, address. The new names
// (LLM_*) win over the old names of their provider; the old ones work as they did
// (docs/providers.md, "LLM").

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/agent/llm"
	"github.com/alice-and-cheshire/cheshire/internal/settings"

	"github.com/anthropics/anthropic-sdk-go/option"
	"google.golang.org/adk/v2/model"
)

// LLM providers.
const (
	Anthropic = "anthropic"
	OpenAI    = "openai"
)

// TokenFactoryURL is the address of the old path: NEBIUS_API_KEY or TOKENFACTORY_BASE_URL (as it
// was before providers). The new names do not lead there.
const TokenFactoryURL = "https://api.tokenfactory.nebius.com/v1"

// OpenAIURL is the openai address without LLM_BASE_URL: an OpenAI key goes only to OpenAI itself,
// never to a third-party provider.
const OpenAIURL = "https://api.openai.com/v1"

// DefaultEffort is Claude's reasoning effort: for voice the first sentence within a second matters more.
const DefaultEffort = "low"

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// LLMConfig is the chosen model. APIKey never goes into the log, JSON or the UI.
type LLMConfig struct {
	// Provider is Anthropic, OpenAI or "" (not configured: Missing says what is lacking).
	Provider string
	Model    string
	// Effort is for anthropic only.
	Effort string
	// BaseURL is empty for anthropic: the SDK's own address.
	BaseURL string
	APIKey  string `json:"-"`
	// ModelKey, APIKeyKey are the settings the model and the key came from ("" for a default
	// value or no key): the UI shows that an old name is still in use.
	ModelKey, APIKeyKey string
	// Missing says what is lacking when Provider is empty.
	Missing string
}

// Configured reports whether there is a model.
func (c LLMConfig) Configured() bool { return c.Provider != "" }

// firstKey returns the first set value of keys: the value and the name.
func firstKey(src settings.Source, keys ...string) (string, string) {
	for _, k := range keys {
		if v := settings.String(src, k, ""); v != "" {
			return v, k
		}
	}
	return "", ""
}

// ResolveLLM picks the model from the settings. An error only comes from a value that cannot be
// understood (unknown provider, effort, address); nothing set is not an error but Missing.
func ResolveLLM(src settings.Source) (LLMConfig, error) {
	var c LLMConfig
	provider, err := llmProvider(src)
	if err != nil {
		return c, err
	}
	baseURL := settings.String(src, "LLM_BASE_URL", "")
	if baseURL != "" {
		if err := checkURL("LLM_BASE_URL", baseURL, "http", "https"); err != nil {
			return c, err
		}
	}
	if provider == "" {
		if provider = autoProvider(src, baseURL); provider == "" {
			c.Missing = "LLM_API_KEY (or ANTHROPIC_API_KEY / NEBIUS_API_KEY)"
			return c, nil
		}
	}
	if provider == Anthropic {
		err = c.resolveAnthropic(src, baseURL)
	} else {
		err = c.resolveOpenAI(src, baseURL)
	}
	if err != nil || c.Missing != "" {
		return c, err
	}
	c.Provider = provider
	return c, nil
}

// llmProvider reads LLM_PROVIDER: anthropic, openai or "" (choose by the keys).
func llmProvider(src settings.Source) (string, error) {
	provider := strings.ToLower(settings.String(src, "LLM_PROVIDER", ""))
	switch provider {
	case "", Anthropic, OpenAI:
		return provider, nil
	}
	return "", fmt.Errorf("LLM_PROVIDER=%q: want anthropic or openai", provider)
}

// autoProvider picks the provider without LLM_PROVIDER ("" when there is nothing to choose by).
// As before: an Anthropic key means Claude, otherwise a Token Factory key means Chat Completions.
// New names: an Anthropic key is recognised by its prefix, an own address without a key is Ollama.
func autoProvider(src settings.Source, baseURL string) string {
	newKey := settings.String(src, "LLM_API_KEY", "")
	switch {
	case strings.HasPrefix(newKey, "sk-ant-"):
		return Anthropic
	case newKey != "":
		return OpenAI
	case settings.String(src, "ANTHROPIC_API_KEY", "") != "":
		return Anthropic
	case settings.String(src, "NEBIUS_API_KEY", "") != "", baseURL != "":
		return OpenAI
	}
	return ""
}

// resolveAnthropic fills c for Claude; no key means Missing.
func (c *LLMConfig) resolveAnthropic(src settings.Source, baseURL string) error {
	c.APIKey, c.APIKeyKey = firstKey(src, "LLM_API_KEY", "ANTHROPIC_API_KEY")
	if c.APIKey == "" {
		c.Missing = "LLM_API_KEY (or ANTHROPIC_API_KEY)"
		return nil
	}
	c.Model, c.ModelKey = firstKey(src, "LLM_MODEL", "CLAUDE_MODEL")
	if c.Model == "" {
		c.Model = llm.DefaultClaudeModel
	}
	c.Effort = strings.ToLower(settings.String(src, "LLM_EFFORT", DefaultEffort))
	if !slices.Contains(efforts, c.Effort) {
		return fmt.Errorf("LLM_EFFORT=%q: want one of %s", c.Effort, strings.Join(efforts, ", "))
	}
	c.BaseURL = baseURL
	return nil
}

// resolveOpenAI fills c for Chat Completions; no key (not an own server), or no model where there
// is no default model, means Missing.
func (c *LLMConfig) resolveOpenAI(src settings.Source, baseURL string) error {
	c.APIKey, c.APIKeyKey = firstKey(src, "LLM_API_KEY", "NEBIUS_API_KEY")
	legacyURL := settings.String(src, "TOKENFACTORY_BASE_URL", "")
	// Token Factory is only the old path: its key or its address. A new key without an address
	// is an OpenAI key, and it never goes to someone else's provider.
	legacy := legacyURL != "" || (c.APIKeyKey == "NEBIUS_API_KEY" && c.APIKey != "")
	if err := c.openAIBaseURL(baseURL, legacyURL, legacy); err != nil {
		return err
	}
	ownServer := c.BaseURL != TokenFactoryURL && c.BaseURL != OpenAIURL
	if c.APIKey == "" && !ownServer {
		c.Missing = "LLM_API_KEY (or NEBIUS_API_KEY), or LLM_BASE_URL of your own server"
		return nil
	}
	c.Model, c.ModelKey = firstKey(src, "LLM_MODEL", "MODEL")
	if c.Model != "" {
		return nil
	}
	if c.BaseURL != TokenFactoryURL && (baseURL != "" || !legacy) {
		// OpenAI, Ollama and vLLM have no "default" model: the Token Factory name means nothing
		// there, and we will not guess on someone's behalf which OpenAI model to pay for.
		c.Missing = "LLM_MODEL"
		return nil
	}
	c.Model = llm.DefaultChatModel
	return nil
}

// openAIBaseURL is LLM_BASE_URL; on the old path the Token Factory address, otherwise OpenAI.
func (c *LLMConfig) openAIBaseURL(baseURL, legacyURL string, legacy bool) error {
	switch {
	case baseURL != "":
		c.BaseURL = baseURL
	case legacy:
		c.BaseURL = cmp.Or(legacyURL, TokenFactoryURL)
		if err := checkURL("TOKENFACTORY_BASE_URL", c.BaseURL, "http", "https"); err != nil {
			return err
		}
	default:
		c.BaseURL = OpenAIURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	return nil
}

// NewLLM builds the model from the config; when not configured, NotConfiguredLLM.
func NewLLM(c LLMConfig, timeout time.Duration) model.LLM {
	switch c.Provider {
	case Anthropic:
		var opts []option.RequestOption
		if c.BaseURL != "" {
			opts = append(opts, option.WithBaseURL(c.BaseURL))
		}
		return llm.NewClaude(c.APIKey, c.Model, c.Effort, timeout, opts...)
	case OpenAI:
		return llm.NewChat(c.Model, c.BaseURL, c.APIKey, &http.Client{Timeout: timeout})
	}
	return NotConfiguredLLM{Missing: c.Missing}
}

// NotConfiguredLLM is the absence of a model: every call is ErrNotConfigured. The hub starts with
// it and answers with its own fallback phrases until a model is configured.
type NotConfiguredLLM struct{ Missing string }

func (NotConfiguredLLM) Name() string     { return "" }
func (NotConfiguredLLM) Effort() string   { return "" }
func (NotConfiguredLLM) Provider() string { return None }

// GenerateContent fails right away.
func (m NotConfiguredLLM) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(nil, notConfigured("llm", m.Missing))
	}
}

// Check reports that the model is not configured.
func (m NotConfiguredLLM) Check(context.Context) error { return notConfigured("llm", m.Missing) }

// checkURL checks that the address parses and has a scheme from the list.
func checkURL(key, raw string, schemes ...string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || !slices.Contains(schemes, strings.ToLower(u.Scheme)) {
		return fmt.Errorf("%s=%q: want a %s URL", key, raw, strings.Join(schemes, "/"))
	}
	return nil
}
