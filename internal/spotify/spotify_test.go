// spotify_test.go tests the Web API client against a fake server: refresh token,
// search, transfer. The request shapes are checked against the API.
package spotify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchAndTransfer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/token":
			tokenJSON(w, map[string]any{"access_token": "test", "expires_in": 3600})
		case r.URL.Path == "/v1/search":
			if r.URL.Query().Get("q") != "radiohead" {
				t.Errorf("query: %s", r.URL.Query().Get("q"))
			}
			_, _ = w.Write([]byte(`{"tracks":{"items":[{"name":"Karma Police","uri":"spotify:track:123",
				"artists":[{"name":"Radiohead"}],"duration_ms":264000}]}}`))
		case r.URL.Path == "/v1/me/player" && r.Method == "PUT":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["device_ids"] == nil {
				t.Error("device_ids missing")
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/me/player/play" && r.Method == "PUT":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["context_uri"] == nil && body["uris"] == nil {
				t.Error("play: neither context_uri nor uris")
			}
			w.WriteHeader(http.StatusNoContent)
		case (r.URL.Path == "/v1/me/player/shuffle" || r.URL.Path == "/v1/me/player/repeat") && r.Method == "PUT":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// The API base is hardwired into the URL, so the test swaps it through a RoundTripper.
	c := New(OAuthConfig("id", "secret", ""), "refresh", &http.Client{
		Transport: rewriteTransport{base: srv.URL},
	}, nil)

	ctx := context.Background()
	res, err := c.Search(ctx, "track", "radiohead")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if res.Tracks.Items[0].Name != "Karma Police" {
		t.Fatalf("track not found: %+v", res.Tracks.Items)
	}
	if _, err := c.start(ctx, "dev1", false, map[string]any{"context_uri": "spotify:album:123"}); err != nil {
		t.Fatalf("start: %v", err)
	}
}

// Like used PUT /me/tracks, and Spotify removed it for apps in Development Mode.
func TestLikeAndUnlikeUseLibrary(t *testing.T) {
	const uri = "spotify:track:43wRpmuf20UPAZLAqooho5"
	type call struct{ method, uris, auth string }
	var got []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			tokenJSON(w, map[string]any{"access_token": "test", "expires_in": 3600})
		case "/v1/me/library":
			got = append(got, call{r.Method, r.URL.Query().Get("uris"), r.Header.Get("Authorization")})
			w.WriteHeader(http.StatusOK) // an empty body, like the real one
		default:
			t.Errorf("request outside the API: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// A new client for every call, as in the hub: it has no token yet.
	fresh := func() *Client {
		return New(OAuthConfig("id", "secret", ""), "refresh", &http.Client{Transport: rewriteTransport{base: srv.URL}}, nil)
	}
	ctx := context.Background()
	if err := fresh().Like(ctx, uri); err != nil {
		t.Fatalf("Like: %v", err)
	}
	if err := fresh().Unlike(ctx, uri); err != nil {
		t.Fatalf("Unlike: %v", err)
	}
	want := []call{{http.MethodPut, uri, "Bearer test"}, {http.MethodDelete, uri, "Bearer test"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("requests %+v", got)
	}
}

// rewriteTransport replaces the Spotify host with the fake.
type rewriteTransport struct{ base string }

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Scheme = "http"
	if req.URL.Host == "accounts.spotify.com" || req.URL.Host == "api.spotify.com" {
		req.URL.Host = rt.base[len("http://"):]
	}
	return http.DefaultTransport.RoundTrip(req)
}
