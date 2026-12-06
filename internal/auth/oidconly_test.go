package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// oidcConfig is the provider idp with Keycloak roles.
func oidcConfig(idp *fakeIssuer) *auth.OIDCConfig {
	return &auth.OIDCConfig{
		Issuer: idp.srv.URL, ClientID: "cheshire", ClientSecret: "client-secret",
		RedirectURL: "https://hub.example.lan/auth/oidc/callback", RolesClaim: "realm_access.roles",
		AdminRole: "cheshire-admin", MemberRole: "cheshire", HTTP: idp.srv.Client(),
	}
}

// oidcLogin runs the whole login round through the provider; the callback's response.
func (e *env) oidcLogin(idp *fakeIssuer) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do("GET", "/auth/oidc/login?next="+url.QueryEscape("/"), "", nil)
	if w.Code != http.StatusFound {
		e.t.Fatalf("oidc login: %d %s", w.Code, w.Body)
	}
	code, state := idp.authorize(w.Header().Get("Location"))
	return e.do("GET", "/auth/oidc/callback?code="+code+"&state="+state, "", w.Result().Cookies())
}

// With OIDC the password and the setup token are off: the first administrator comes from the provider.
func TestOIDCOnlyNoPassword(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	idp := newFakeIssuer(t)
	var logged strings.Builder
	e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp), Log: logger(&logged)})
	if err := e.svc.Bootstrap(ctx, "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountUsers(ctx); n != 0 {
		t.Fatal("administrator from the environment created while the password is off")
	}
	if strings.Contains(logged.String(), "setup_token") || !strings.Contains(logged.String(), "CHESHIRE_ADMIN_USER and CHESHIRE_ADMIN_PASSWORD are ignored") {
		t.Fatalf("log: %s", logged.String())
	}
	me := decode(t, e.do("GET", "/ui/api/auth/me", "", nil))
	if me["setup"] != false || me["password_login"] != false || me["oidc"] != true {
		t.Fatalf("me: %v", me)
	}
	if w := e.do("POST", "/ui/api/auth/setup", `{"token":"x","username":"root","password":"correct horse"}`, nil); w.Code != http.StatusForbidden {
		t.Fatalf("setup: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"correct horse"}`, nil); w.Code != http.StatusForbidden {
		t.Fatalf("login: %d", w.Code)
	}

	idp.roles = []string{"cheshire-admin"}
	cookies := e.oidcLogin(idp).Result().Cookies()
	me = decode(t, e.do("GET", "/ui/api/auth/me", "", cookies))
	if me["role"] != "admin" || me["password_login"] != false {
		t.Fatalf("first login through the provider: %v", me)
	}
	if w := e.do("POST", "/ui/api/auth/password", `{"current":"","new":"correct horse"}`, cookies); w.Code != http.StatusForbidden {
		t.Fatalf("own password: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/users/save", `{"username":"bob","role":"member","password":"correct horse"}`, cookies); w.Code != http.StatusForbidden {
		t.Fatalf("password for a new user: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/users/save", `{"username":"bob","role":"member"}`, cookies); w.Code != http.StatusOK {
		t.Fatalf("user without a password: %d %s", w.Code, w.Body)
	}
	users := decode(t, e.do("GET", "/ui/api/users", "", cookies))
	if users["password_login"] != false {
		t.Fatalf("users: %v", users)
	}
}

// A password session opened before OIDC no longer lets in once OIDC is on; the break-glass
// CHESHIRE_PASSWORD_LOGIN brings password login back.
func TestOIDCPasswordSessionsAndBreakGlass(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	before := newEnv(t, st, auth.Config{Mode: auth.ModeRequired})
	if err := before.svc.Bootstrap(ctx, "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	old := before.login("admin", "correct horse")

	idp := newFakeIssuer(t)
	after := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp)})
	if w := after.do("GET", "/ui/api/ping", "", old); w.Code != http.StatusUnauthorized {
		t.Fatalf("old password session: %d", w.Code)
	}

	var logged strings.Builder
	glass := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp), PasswordLogin: true, Log: logger(&logged)})
	cookies := glass.login("admin", "correct horse")
	me := decode(t, glass.do("GET", "/ui/api/auth/me", "", cookies))
	if me["role"] != "admin" || me["password_login"] != true || me["oidc"] != true {
		t.Fatalf("me: %v", me)
	}

	// An empty database with the break-glass key: as without OIDC, a setup token in the log.
	empty := newEnv(t, storetest.SQLite(t), auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp), PasswordLogin: true, Log: logger(&logged)})
	if err := empty.svc.Bootstrap(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	setupTokenFrom(t, logged.String())
	if me := decode(t, empty.do("GET", "/ui/api/auth/me", "", nil)); me["setup"] != true {
		t.Fatalf("setup: %v", me)
	}
}

// With OIDC and no password an API token lets in only while its owner can sign in through the
// provider: a token of a local user with a password stops working (and the startup log says so),
// a provider user's token works; the break-glass password brings the old tokens back.
func TestOIDCOnlyTokensNeedIdentity(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	before := newEnv(t, st, auth.Config{Mode: auth.ModeRequired})
	if err := before.svc.Bootstrap(ctx, "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	cookies := before.login("admin", "correct horse")
	local, _ := decode(t, before.do("POST", "/ui/api/auth/tokens/create", `{"name":"ha","days":0}`, cookies))["token"].(string)
	if _, err := before.svc.TokenUser(ctx, local); err != nil {
		t.Fatalf("token with a password: %v", err)
	}

	idp := newFakeIssuer(t)
	var logged strings.Builder
	after := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp), Log: logger(&logged)})
	if err := after.svc.Bootstrap(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "API tokens of a user without an OIDC login are refused") || !strings.Contains(logged.String(), "user=admin") {
		t.Fatalf("log: %s", logged.String())
	}
	if _, err := after.svc.TokenUser(ctx, local); err == nil {
		t.Fatal("token of a user without the provider lets in while the password is off")
	}
	if w := after.do("GET", "/ui/api/ping", "", nil, "Authorization", "Bearer "+local); w.Code != http.StatusUnauthorized {
		t.Fatalf("request with the token: %d", w.Code)
	}

	idp.roles = []string{"cheshire-admin"}
	oidcCookies := after.oidcLogin(idp).Result().Cookies()
	viaOIDC, _ := decode(t, after.do("POST", "/ui/api/auth/tokens/create", `{"name":"ha","days":0}`, oidcCookies))["token"].(string)
	if u, err := after.svc.TokenUser(ctx, viaOIDC); err != nil || u.Role != auth.RoleAdmin {
		t.Fatalf("token of a provider user: %+v %v", u, err)
	}

	glass := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, OIDC: oidcConfig(idp), PasswordLogin: true})
	if _, err := glass.svc.TokenUser(ctx, local); err != nil {
		t.Fatalf("break-glass password: %v", err)
	}
}
