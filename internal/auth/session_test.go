package auth

import (
	"testing"
	"time"
)

// An OIDC session lives no longer than OIDCSessionMax after login, however often it is used: the
// provider's roles are checked only at login. A password session has a sliding SessionTTL without a cap.
func TestSessionExpiry(t *testing.T) {
	login := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	oidc := Session{CreatedAt: login, Method: SessionOIDC}
	if got := sessionExpiry(oidc, login); !got.Equal(login.Add(OIDCSessionMax)) {
		t.Fatalf("at login: %v", got)
	}
	later := login.Add(11 * time.Hour)
	if got := sessionExpiry(oidc, later); !got.Equal(login.Add(OIDCSessionMax)) {
		t.Fatalf("extended past the cap: %v", got)
	}
	if limit, ok := sessionCap(oidc); !ok || !later.Add(2*time.Hour).After(limit) {
		t.Fatal("session still alive after 13 hours")
	}
	for _, method := range []string{SessionPassword, ""} {
		pw := Session{CreatedAt: login, Method: method}
		if got := sessionExpiry(pw, later); !got.Equal(later.Add(SessionTTL)) {
			t.Fatalf("%q: %v", method, got)
		}
		if _, ok := sessionCap(pw); ok {
			t.Fatalf("%q: cap on a password session", method)
		}
	}
}
