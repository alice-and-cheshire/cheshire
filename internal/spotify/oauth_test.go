package spotify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// tokenJSON is a token endpoint response as Spotify sends it: application/json (x/oauth2 reads text/plain
// as a form).
func tokenJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// tokenFake is the token endpoint and /v1/me: it remembers forms and Basic, hands out tokens in turn.
type tokenFake struct {
	t       *testing.T
	mu      sync.Mutex
	forms   []url.Values
	basic   []string
	answers []map[string]any
	bearers []string
}

func (f *tokenFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/token":
		_ = r.ParseForm()
		id, secret, _ := r.BasicAuth()
		f.forms, f.basic = append(f.forms, r.PostForm), append(f.basic, id+":"+secret)
		next := f.answers[0]
		if len(f.answers) > 1 {
			f.answers = f.answers[1:]
		}
		tokenJSON(w, next)
	case "/v1/me":
		f.bearers = append(f.bearers, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"id":"owner"}`))
	default:
		f.t.Errorf("unexpected: %s", r.URL.Path)
	}
}

// Token refresh: a refresh_token form with Basic, Bearer on requests, and the token with a
// minute's margin: 59 seconds before expiry it is already refreshed.
func TestRefreshFormAndMargin(t *testing.T) {
	f := &tokenFake{t: t, answers: []map[string]any{
		{"access_token": "a1", "expires_in": 59, "token_type": "Bearer"},
		{"access_token": "a2", "expires_in": 3600, "token_type": "Bearer"},
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := New(OAuthConfig("id", "secret", ""), "refresh-1", &http.Client{Transport: rewriteTransport{base: srv.URL}}, nil)
	ctx := context.Background()
	for range 3 {
		if _, err := c.Me(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.forms) != 2 {
		t.Fatalf("%d refreshes, expected 2: a token for 59 s does not do, one for an hour does", len(f.forms))
	}
	form := f.forms[0]
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "refresh-1" || form.Get("client_secret") != "" || f.basic[0] != "id:secret" {
		t.Fatalf("form %v, basic %q", form, f.basic[0])
	}
	if strings.Join(f.bearers, ",") != "Bearer a1,Bearer a2,Bearer a2" {
		t.Fatalf("bearer: %v", f.bearers)
	}
}

// A new refresh token in a refresh response goes to rotated once, and the next refresh
// uses it; a response without a refresh token keeps the old one.
func TestRefreshKeepsRotatedToken(t *testing.T) {
	f := &tokenFake{t: t, answers: []map[string]any{
		{"access_token": "a1", "expires_in": 1, "refresh_token": "refresh-2"},
		{"access_token": "a2", "expires_in": 1},
		{"access_token": "a3", "expires_in": 3600},
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var rotated []string
	c := New(OAuthConfig("id", "secret", ""), "refresh-1", &http.Client{Transport: rewriteTransport{base: srv.URL}},
		func(tok string) { rotated = append(rotated, tok) })
	for range 3 {
		if _, err := c.Me(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	got := []string{f.forms[0].Get("refresh_token"), f.forms[1].Get("refresh_token"), f.forms[2].Get("refresh_token")}
	if strings.Join(got, ",") != "refresh-1,refresh-2,refresh-2" || strings.Join(rotated, ",") != "refresh-2" {
		t.Fatalf("refreshes with %v, rotated %v", got, rotated)
	}
}

// The login URL: the app, redirect URI and scopes from OAuthConfig.
func TestOAuthConfig(t *testing.T) {
	c := OAuthConfig("id", "secret", "https://hub.example.lan/spotify/callback")
	u, err := url.Parse(c.AuthCodeURL("st"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "accounts.spotify.com" || q.Get("client_id") != "id" || q.Get("redirect_uri") != "https://hub.example.lan/spotify/callback" ||
		!strings.Contains(q.Get("scope"), "user-modify-playback-state") || q.Get("response_type") != "code" {
		t.Fatalf("%s", u)
	}
}
