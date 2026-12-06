package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
)

func TestClaudeCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-Api-Key") != "key":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
		case r.URL.Path == "/v1/models/claude-haiku-5-5":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"type":"model","id":"claude-haiku-5-5-20261001","display_name":"Claude Haiku 5.5","created_at":"2026-10-01T00:00:00Z"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"not_found_error","message":"model"}}`)
		}
	}))
	defer srv.Close()
	opts := []option.RequestOption{option.WithBaseURL(srv.URL), option.WithMaxRetries(0)}
	if err := NewClaude("key", "claude-haiku-5-5", "low", time.Second, opts...).Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if err := NewClaude("key", "claude-nope", "low", time.Second, opts...).Check(context.Background()); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("no model: %v", err)
	}
	if err := NewClaude("bad", "claude-haiku-5-5", "low", time.Second, opts...).Check(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad key: %v", err)
	}
	if NewClaude("k", "m", "", time.Second).Provider() != "anthropic" {
		t.Fatal("provider name")
	}
}

func TestChatCheck(t *testing.T) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") == "Bearer bad" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen3:8b"},{"id":"llama3.2"}]}`)
	}))
	defer srv.Close()
	ctx := context.Background()
	if err := NewChat("qwen3:8b", srv.URL+"/v1", "", nil).Check(ctx); err != nil {
		t.Fatalf("Ollama without a key: %v", err)
	}
	if auth[0] != "" {
		t.Fatalf("an empty key is not sent: %q", auth[0])
	}
	if err := NewChat("gpt-x", srv.URL+"/v1", "k", nil).Check(ctx); !errors.Is(err, ErrModelNotListed) {
		t.Fatalf("model not in the list: %v", err)
	}
	if err := NewChat("qwen3:8b", srv.URL+"/v1", "bad", nil).Check(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad key: %v", err)
	}
	if NewChat("m", "u", "", nil).Provider() != "openai" {
		t.Fatal("provider name")
	}
}

// Chat Completions without a key (Ollama, vLLM on their own network) sends no empty Bearer.
func TestChatWithoutKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := r.Header["Authorization"]; ok {
			t.Errorf("Authorization %q without a key", a)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"да"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	m := NewChat("llama3.2", srv.URL, "", nil)
	resp, err := m.post(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
