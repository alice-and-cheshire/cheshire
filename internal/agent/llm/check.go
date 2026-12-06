package llm

// check.go is a cheap model check without generation: is the server alive, is the key accepted, does the
// model exist. The hub's self-check and the «Проверить» button of the providers page call it; it spends
// no tokens.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/provider"

	"github.com/anthropics/anthropic-sdk-go"
)

// ErrModelNotListed: the server is alive and the key accepted, but the model is not in its /models. Not every
// OpenAI-compatible server lists everything it can do, so this is a warning, not a
// failure: the caller decides. The same value as provider.ErrModelNotListed.
var ErrModelNotListed = provider.ErrModelNotListed

// Provider is the provider name for the UI, traces and metrics.
func (m *Claude) Provider() string { return systemAnthropic }

// Provider: OpenAI-compatible Chat Completions (Token Factory, OpenAI, Ollama, vLLM).
func (m *Chat) Provider() string { return systemOpenAI }

// Check is GET /v1/models/{model}: the key and the model (an alias too) in one request.
func (m *Claude) Check(ctx context.Context) error {
	if _, err := m.client.Models.Get(ctx, m.name, anthropic.ModelGetParams{}); err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return fmt.Errorf("anthropic: model %q not found", m.name)
		}
		return fmt.Errorf("anthropic: %w", err)
	}
	return nil
}

// Check is GET {base}/models: the server is alive and the key accepted; a model missing from the list is
// ErrModelNotListed.
func (m *Chat) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.baseURL+"/models", nil)
	if err != nil {
		return err
	}
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat completions: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return chatHTTPError(resp)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err := json.Unmarshal(raw, &list); err != nil {
		// The server answered 200 in the wrong format: alive and let us in, but said nothing about the model.
		return nil
	}
	if len(list.Data) == 0 {
		return nil
	}
	for _, d := range list.Data {
		if strings.EqualFold(d.ID, m.name) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrModelNotListed, m.name)
}
