package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// The runner stopped reading mid-stream (barge-in): generation ends at once, without
// a final answer and without an error.
func TestGenerateStreamConsumerStops(t *testing.T) {
	var sent chatRequest
	srv := sseServer(t, &sent, []string{
		`{"model":"m","choices":[{"delta":{"content":"Раз. "}}]}`,
		`{"model":"m","choices":[{"delta":{"content":"Два. "}}]}`,
		`[DONE]`,
	})
	defer srv.Close()
	m := NewChat("m", srv.URL+"/", "key", srv.Client())
	n := 0
	for resp, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		if err != nil || !resp.Partial {
			t.Fatalf("unexpected %+v %v", resp, err)
		}
		n++
		break
	}
	if n != 1 {
		t.Fatalf("responses %d", n)
	}
}

func TestGenerateStreamErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		events []string
		want   string
	}{
		"bad chunk":     {[]string{`{"choices":[`}, "chat completions"},
		"bad tool args": {[]string{`{"model":"m","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"x","arguments":"{oops"}}]}}]}`, `[DONE]`}, "not JSON"},
		"nothing":       {[]string{`[DONE]`}, "no choices"},
	} {
		t.Run(name, func(t *testing.T) {
			var sent chatRequest
			srv := sseServer(t, &sent, tc.events)
			defer srv.Close()
			m := NewChat("m", srv.URL, "key", srv.Client())
			var got error
			for _, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
				if err != nil {
					got = err
				}
			}
			if got == nil || !strings.Contains(got.Error(), tc.want) {
				t.Fatalf("error %v, want %q", got, tc.want)
			}
		})
	}
}

func TestGenerateStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	m := NewChat("m", srv.URL, "key", srv.Client())
	var got error
	for _, err := range m.GenerateContent(context.Background(), &model.LLMRequest{}, true) {
		got = err
	}
	if got == nil || !strings.Contains(got.Error(), "HTTP 429") {
		t.Fatalf("error %v", got)
	}
}

func TestChatFinishReason(t *testing.T) {
	for r, want := range map[string]genai.FinishReason{
		"stop": genai.FinishReasonStop, "tool_calls": genai.FinishReasonStop, "length": genai.FinishReasonMaxTokens,
		"content_filter": genai.FinishReasonSafety, "": genai.FinishReasonUnspecified, "weird": genai.FinishReasonOther,
	} {
		if got := finishReason(r); got != want {
			t.Errorf("%q → %v", r, got)
		}
	}
	if m := NewChat("m", "http://x/v1/", "k", nil); m.BaseURL() != "http://x/v1" || m.Effort() != "" || m.Name() != "m" {
		t.Fatalf("NewChat %+v", m)
	}
}
