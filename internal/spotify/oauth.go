package spotify

// oauth.go is Spotify OAuth on golang.org/x/oauth2 (docs/architecture-review/libraries.md §2.1):
// the login URL and code exchange (linking an account in the hub, internal/hub/music/auth.go) and refreshing the
// Web API client's access token. This request used to be written by hand three times.

import (
	"context"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	spotifyoauth "golang.org/x/oauth2/spotify"
)

// Scopes are the permissions linking asks for: Web API (search, remote, library, playlists) and
// streaming for Soloist of the same account.
var Scopes = []string{"streaming", "user-read-email", "user-read-private",
	"user-library-read", "user-library-modify",
	"user-read-playback-state", "user-modify-playback-state",
	"playlist-read-private", "playlist-modify-private"}

// expiryMargin: the access token is refreshed a minute before it expires, as before x/oauth2 (its
// default is 10 s): a request started in the token's last seconds must not get a 401.
const expiryMargin = time.Minute

// OAuthConfig is the Spotify app (client id and secret from its dashboard); redirectURL is
// <CHESHIRE_PUBLIC_URL>/spotify/callback, which must also be in the app's Redirect URIs.
// The secret goes in a Basic header, as Spotify asks.
func OAuthConfig(clientID, clientSecret, redirectURL string) *oauth2.Config {
	ep := spotifyoauth.Endpoint
	ep.AuthStyle = oauth2.AuthStyleInHeader
	return &oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, Endpoint: ep, RedirectURL: redirectURL, Scopes: Scopes}
}

// WithHTTP is a ctx in which x/oauth2 calls Spotify with client h (timeout, test transport).
func WithHTTP(ctx context.Context, h *http.Client) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, h)
}

// refresher gets a new access token by refresh token. On refresh Spotify may also issue a new
// refresh token (it does so for PKCE clients): it used to be lost silently, and the account
// fell off once the old one stopped working. The new one is remembered here and passed to
// rotated, and the hub writes it into the account. Only ReuseTokenSource calls Token, under its own
// lock, so no lock of its own is needed.
type refresher struct {
	conf    *oauth2.Config
	ctx     context.Context
	refresh string
	rotated func(string)
}

func (r *refresher) Token() (*oauth2.Token, error) {
	t, err := r.conf.TokenSource(r.ctx, &oauth2.Token{RefreshToken: r.refresh}).Token()
	if err != nil {
		return nil, err
	}
	if t.RefreshToken != "" && t.RefreshToken != r.refresh {
		r.refresh = t.RefreshToken
		if r.rotated != nil {
			r.rotated(t.RefreshToken)
		}
	}
	return t, nil
}
