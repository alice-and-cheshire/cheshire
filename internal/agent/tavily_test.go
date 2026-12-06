package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTavilySearch(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tvly-test" {
			t.Errorf("auth header %q", r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answer":  "Tomorrow +14, rain",
			"results": []map[string]string{{"title": "Погода", "url": "https://example.com", "content": strings.Repeat("ж", 2000)}},
		})
	}))
	defer srv.Close()

	tv := &Tavily{Key: "tvly-test", Depth: "fast", URL: srv.URL, HTTP: srv.Client()}
	out, err := tv.Search(context.Background(), searchArgs{Query: "погода в Берлине завтра", Topic: "sports"})
	if err != nil {
		t.Fatal(err)
	}
	if body["topic"] != "general" || body["search_depth"] != "fast" || body["include_answer"] != true || body["time_range"] != nil {
		t.Fatalf("request body %v", body)
	}
	if out.Answer != "Tomorrow +14, rain" || len(out.Results) != 1 {
		t.Fatalf("result %+v", out)
	}
	if n := utf8.RuneCountInString(out.Results[0].Content); n != maxExcerpt+1 {
		t.Fatalf("excerpt is %d runes, want %d", n, maxExcerpt+1)
	}
}

func TestTavilyErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"Unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	tv := &Tavily{Key: "bad", Depth: "fast", URL: srv.URL, HTTP: srv.Client()}
	if _, err := tv.Search(context.Background(), searchArgs{Query: "x"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want a 401 error, got %v", err)
	}
	if _, err := tv.Search(context.Background(), searchArgs{}); err == nil {
		t.Fatal("an empty query should fail before calling Tavily")
	}
}

func TestTavilyFreshness(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil // Decode merges into an existing map
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()
	tv := &Tavily{Key: "k", Depth: "fast", URL: srv.URL, HTTP: srv.Client()}

	_, _ = tv.Search(context.Background(), searchArgs{Query: "новости", Topic: "news"})
	if body["topic"] != "news" || body["time_range"] != "week" {
		t.Fatalf("news without a range should default to a week: %v", body)
	}
	_, _ = tv.Search(context.Background(), searchArgs{Query: "новости", Topic: "news", TimeRange: "day"})
	if body["time_range"] != "day" {
		t.Fatalf("explicit range ignored: %v", body)
	}
	_, _ = tv.Search(context.Background(), searchArgs{Query: "x", TimeRange: "forever"})
	if body["time_range"] != nil {
		t.Fatalf("unknown range passed through: %v", body)
	}
}
