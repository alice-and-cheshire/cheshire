package auth_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// fakeIssuer is an OIDC provider for tests: discovery, JWKS, RS256 tokens. It puts the roles, as
// Keycloak does by default, only into the access token (realm_access.roles).
type fakeIssuer struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]grant // code → who it was issued to
	sub   string
	roles []string
}

type grant struct{ nonce, challenge string }

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{t: t, key: key, codes: map[string]grant{}, sub: "sub-1"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/auth", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64.EncodeToString(key.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		id, secret, _ := r.BasicAuth()
		f.mu.Lock()
		g, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		sub, roles := f.sub, f.roles
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || id != "cheshire" || secret != "client-secret" || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		now := time.Now().Unix()
		idTok := f.sign(map[string]any{"iss": f.srv.URL, "sub": sub, "aud": "cheshire", "exp": now + 300, "iat": now,
			"nonce": g.nonce, "preferred_username": "Alice", "email": "alice@example.lan", "name": "Alice A."})
		access := f.sign(map[string]any{"iss": f.srv.URL, "sub": sub, "aud": "account", "exp": now + 300, "iat": now,
			"realm_access": map[string]any{"roles": roles}})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "id_token": idTok, "token_type": "Bearer", "expires_in": 300})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) sign(claims map[string]any) string {
	b64 := base64.RawURLEncoding
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	body, _ := json.Marshal(claims)
	input := b64.EncodeToString(head) + "." + b64.EncodeToString(body)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		f.t.Fatal(err)
	}
	return input + "." + b64.EncodeToString(sig)
}

// authorize is "the person signed in at the provider": a code for this authorization request.
func (f *fakeIssuer) authorize(authURL string) (code, state string) {
	u, err := url.Parse(authURL)
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cheshire" || !strings.Contains(q.Get("scope"), "openid") {
		f.t.Fatalf("authorize: %s", authURL)
	}
	code = "code-" + q.Get("state")[:8]
	f.mu.Lock()
	f.codes[code] = grant{nonce: q.Get("nonce"), challenge: q.Get("code_challenge")}
	f.mu.Unlock()
	return code, q.Get("state")
}

func TestOIDCLogin(t *testing.T) {
	st := storetest.SQLite(t)
	idp := newFakeIssuer(t)
	e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: &auth.OIDCConfig{
		Issuer: idp.srv.URL, ClientID: "cheshire", ClientSecret: "client-secret",
		RedirectURL: "https://hub.example.lan/auth/oidc/callback", RolesClaim: "realm_access.roles",
		AdminRole: "cheshire-admin", MemberRole: "cheshire", HTTP: idp.srv.Client(),
	}})

	// login is the whole round: /auth/oidc/login → provider → /auth/oidc/callback.
	login := func(next string) *httptest.ResponseRecorder {
		t.Helper()
		w := e.do("GET", "/auth/oidc/login?next="+url.QueryEscape(next), "", nil)
		if w.Code != http.StatusFound {
			t.Fatalf("login: %d %s", w.Code, w.Body)
		}
		code, state := idp.authorize(w.Header().Get("Location"))
		return e.do("GET", "/auth/oidc/callback?code="+code+"&state="+state, "", w.Result().Cookies())
	}

	idp.roles = []string{"offline_access"}
	if w := login("/"); w.Code != http.StatusForbidden {
		t.Fatalf("without a role: %d", w.Code)
	}
	if n, _ := st.CountUsers(context.Background()); n != 0 {
		t.Fatal("user without a role created")
	}

	idp.roles = []string{"cheshire-admin"}
	w := login("/#/people")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/#/people" {
		t.Fatalf("login: %d %s", w.Code, w.Header().Get("Location"))
	}
	cookies := w.Result().Cookies()
	me := decode(t, e.do("GET", "/ui/api/auth/me", "", cookies))
	if me["user"] != "alice" || me["role"] != "admin" || me["display_name"] != "Alice A." || me["password"] != false {
		t.Fatalf("me: %v", me)
	}
	// An OIDC session is capped from the login: a role removed at the provider closes access no later than that.
	for _, c := range cookies {
		if c.Name != auth.SessionCookie {
			continue
		}
		sess, err := st.SessionByHash(context.Background(), auth.HashToken(c.Value))
		if err != nil || sess.Method != auth.SessionOIDC || sess.ExpiresAt.After(sess.CreatedAt.Add(auth.OIDCSessionMax)) {
			t.Fatalf("OIDC session: %+v %v", sess, err)
		}
		if c.MaxAge > int(auth.OIDCSessionMax/time.Second) {
			t.Fatalf("cookie longer than the cap: %d", c.MaxAge)
		}
	}

	// The role is recomputed at login; the user is the same.
	idp.roles = []string{"cheshire"}
	cookies = login("//evil.example/").Result().Cookies()
	me = decode(t, e.do("GET", "/ui/api/auth/me", "", cookies))
	if me["role"] != "member" || me["user"] != "alice" {
		t.Fatalf("role not recomputed: %v", me)
	}
	if n, _ := st.CountUsers(context.Background()); n != 1 {
		t.Fatal("second user for the same subject")
	}

	// A callback without this browser's cookie is refused (someone else's link with a code).
	w = e.do("GET", "/auth/oidc/login", "", nil)
	code, state := idp.authorize(w.Header().Get("Location"))
	if w := e.do("GET", "/auth/oidc/callback?code="+code+"&state="+state, "", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("without the cookie: %d", w.Code)
	}
	// Another person at the provider with the same preferred_username is a new user, not someone else's.
	idp.sub = "sub-2"
	login("/")
	if users, _ := st.ListUsers(context.Background()); len(users) != 2 || users[1].Username != "alice-2" {
		t.Fatalf("%+v", users)
	}
}
