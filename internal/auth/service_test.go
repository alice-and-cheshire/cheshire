package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// env is a hub in miniature: the login routes and a protected /ui/api/ping.
type env struct {
	t   *testing.T
	st  *store.Store
	svc *auth.Service
	mux *http.ServeMux
}

func noGuard(h http.Handler) http.Handler { return h }

func newEnv(t *testing.T, st *store.Store, cfg auth.Config) *env {
	t.Helper()
	svc := auth.NewService(auth.Backend{Users: st, Sessions: st, APITokens: st, Identities: st, People: st}, cfg)
	mux := http.NewServeMux()
	svc.Mount(mux, noGuard)
	mux.Handle("/", svc.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if !ok {
			_, _ = w.Write([]byte("static"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": u.ID, "role": u.Role, "open": u.Open})
	})))
	return &env{t: t, st: st, svc: svc, mux: mux}
}

// do makes a request with cookies; returns the response.
func (e *env) do(method, path, body string, cookies []*http.Cookie, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:1234"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func (e *env) login(user, pw string) []*http.Cookie {
	e.t.Helper()
	w := e.do("POST", "/ui/api/auth/login", `{"username":"`+user+`","password":"`+pw+`"}`, nil)
	if w.Code != 200 {
		e.t.Fatalf("login %s: %d %s", user, w.Code, w.Body)
	}
	return w.Result().Cookies()
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	return out
}

func TestBootstrapLoginLogout(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired})
		ctx := context.Background()
		// A short password and an incomplete pair do not fail startup: the hub falls back to a setup token.
		for _, pair := range [][2]string{{"admin", "short"}, {"admin", ""}, {"", "correct horse"}} {
			if err := e.svc.Bootstrap(ctx, pair[0], pair[1]); err != nil {
				t.Fatalf("%q: %v", pair, err)
			}
			if n, _ := st.CountUsers(ctx); n != 0 {
				t.Fatalf("%q: administrator created", pair)
			}
			if me := decode(t, e.do("GET", "/ui/api/auth/me", "", nil)); me["setup"] != true {
				t.Fatalf("%q: no setup token: %v", pair, me)
			}
		}
		if err := e.svc.Bootstrap(ctx, "Admin", "correct horse"); err != nil {
			t.Fatal(err)
		}
		// A second start with the same variables touches nothing.
		if err := e.svc.Bootstrap(ctx, "admin", "another password"); err != nil {
			t.Fatal(err)
		}
		if w := e.do("GET", "/ui/api/ping", "", nil); w.Code != 401 {
			t.Fatalf("without login: %d", w.Code)
		}
		if w := e.do("GET", "/index.html", "", nil); w.Code != 200 || w.Body.String() != "static" {
			t.Fatalf("static files without login: %d", w.Code)
		}
		me := decode(t, e.do("GET", "/ui/api/auth/me", "", nil))
		if me["user"] != "" || me["auth"] != "required" || me["setup"] != false {
			t.Fatalf("me without login: %v", me)
		}
		if w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"wrong password"}`, nil); w.Code != 401 {
			t.Fatalf("wrong password: %d", w.Code)
		}
		cookies := e.login("ADMIN", "correct horse")
		c := cookies[0]
		if c.Name != auth.SessionCookie || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
			t.Fatalf("cookie: %+v", c)
		}
		if w := e.do("GET", "/ui/api/ping", "", cookies); w.Code != 200 || decode(t, w)["role"] != "admin" {
			t.Fatalf("with a session: %d %s", w.Code, w.Body)
		}
		me = decode(t, e.do("GET", "/ui/api/auth/me", "", cookies))
		if me["user"] != "admin" || me["role"] != "admin" || me["password"] != true {
			t.Fatalf("me: %v", me)
		}
		// Behind a TLS proxy the cookie has Secure.
		w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"correct horse"}`, nil, "X-Forwarded-Proto", "https")
		if !w.Result().Cookies()[0].Secure {
			t.Fatal("Secure behind an https proxy")
		}
		e.do("POST", "/ui/api/auth/logout", `{}`, cookies)
		if w := e.do("GET", "/ui/api/ping", "", cookies); w.Code != 401 {
			t.Fatalf("after logout: %d", w.Code)
		}
	})
}

func TestLoginRateLimit(t *testing.T) {
	st := storetest.SQLite(t)
	e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired})
	if err := e.svc.Bootstrap(context.Background(), "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"nope nope"}`, nil); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"correct horse"}`, nil); w.Code != 429 {
		t.Fatalf("sixth attempt: %d", w.Code)
	}
}

func TestSetupToken(t *testing.T) {
	st := storetest.SQLite(t)
	var logged strings.Builder
	e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, Log: logger(&logged)})
	if err := e.svc.Bootstrap(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	token := setupTokenFrom(t, logged.String())
	if me := decode(t, e.do("GET", "/ui/api/auth/me", "", nil)); me["setup"] != true {
		t.Fatalf("me: %v", me)
	}
	if w := e.do("POST", "/ui/api/auth/setup", `{"token":"wrong","username":"root","password":"correct horse"}`, nil); w.Code != 403 {
		t.Fatalf("foreign token: %d", w.Code)
	}
	w := e.do("POST", "/ui/api/auth/setup", `{"token":"`+token+`","username":"root","password":"correct horse"}`, nil)
	if w.Code != 200 || len(w.Result().Cookies()) == 0 {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/ui/api/auth/setup", `{"token":"`+token+`","username":"root2","password":"correct horse"}`, nil); w.Code != 409 {
		t.Fatalf("second setup: %d", w.Code)
	}
	if n, _ := st.CountUsers(context.Background()); n != 1 {
		t.Fatal(n)
	}
}

func TestModeOff(t *testing.T) {
	e := newEnv(t, storetest.SQLite(t), auth.Config{Mode: auth.ModeOff})
	if err := e.svc.Bootstrap(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	w := e.do("GET", "/ui/api/ping", "", nil)
	if w.Code != 200 || decode(t, w)["open"] != true {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
	if me := decode(t, e.do("GET", "/ui/api/auth/me", "", nil)); me["auth"] != "off" || me["role"] != "admin" || me["setup"] != false {
		t.Fatalf("me: %v", me)
	}
}

func TestUsersAdminAndTokens(t *testing.T) {
	storetest.Each(t, func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired})
		if err := e.svc.Bootstrap(ctx, "admin", "correct horse"); err != nil {
			t.Fatal(err)
		}
		if err := st.SavePerson(ctx, store.Person{ID: "p1", Name: "Alice"}, nil); err != nil {
			t.Fatal(err)
		}
		adm := e.login("admin", "correct horse")
		w := e.do("POST", "/ui/api/users/save", `{"username":"alice","role":"member","person_id":"p1","password":"alice password"}`, adm)
		if w.Code != 200 {
			t.Fatalf("create: %d %s", w.Code, w.Body)
		}
		aliceID := decode(t, w)["id"].(string)
		if w := e.do("POST", "/ui/api/users/save", `{"username":"Alice","role":"member"}`, adm); w.Code != 409 {
			t.Fatalf("taken name: %d", w.Code)
		}
		if w := e.do("POST", "/ui/api/users/save", `{"username":"bob","role":"member","person_id":"ghost"}`, adm); w.Code != 400 {
			t.Fatalf("unknown person: %d", w.Code)
		}
		list := decode(t, e.do("GET", "/ui/api/users", "", adm))
		if users := list["users"].([]any); len(users) != 2 || strings.Contains(w.Body.String(), "argon2") {
			t.Fatalf("list: %v", list)
		}

		alice := e.login("alice", "alice password")
		if w := e.do("GET", "/ui/api/users", "", alice); w.Code != 403 {
			t.Fatalf("member sees users: %d", w.Code)
		}
		me := decode(t, e.do("GET", "/ui/api/auth/me", "", alice))
		if me["role"] != "member" || me["person_id"] != "p1" {
			t.Fatalf("member's me: %v", me)
		}

		// A token works as Bearer with the owner's role and can be revoked.
		w = e.do("POST", "/ui/api/auth/tokens/create", `{"name":"ha","days":0}`, alice)
		token, _ := decode(t, w)["token"].(string)
		if w.Code != 200 || !strings.HasPrefix(token, auth.APITokenPrefix) {
			t.Fatalf("token: %d %s", w.Code, w.Body)
		}
		if w := e.do("GET", "/ui/api/ping", "", nil, "Authorization", "Bearer "+token); w.Code != 200 || decode(t, w)["role"] != "member" {
			t.Fatalf("Bearer: %d %s", w.Code, w.Body)
		}
		if u, err := e.svc.TokenUser(ctx, token); err != nil || u.ID != aliceID {
			t.Fatal(u, err)
		}
		toks := decode(t, e.do("GET", "/ui/api/auth/tokens", "", alice))["tokens"].([]any)
		tokID := toks[0].(map[string]any)["id"].(string)
		if strings.Contains(e.do("GET", "/ui/api/auth/tokens", "", alice).Body.String(), token) {
			t.Fatal("token value in the list")
		}
		e.do("POST", "/ui/api/auth/tokens/delete", `{"id":"`+tokID+`"}`, alice)
		if w := e.do("GET", "/ui/api/ping", "", nil, "Authorization", "Bearer "+token); w.Code != 401 {
			t.Fatalf("revoked token: %d", w.Code)
		}

		// A disabled user loses the session.
		if w := e.do("POST", "/ui/api/users/save", `{"id":"`+aliceID+`","username":"alice","role":"member","disabled":true}`, adm); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if w := e.do("GET", "/ui/api/ping", "", alice); w.Code != 401 {
			t.Fatalf("disabled: %d", w.Code)
		}
		// The last administrator cannot be demoted or disabled, and one cannot delete oneself.
		admID := decode(t, e.do("GET", "/ui/api/auth/me", "", adm))["id"].(string)
		if w := e.do("POST", "/ui/api/users/save", `{"id":"`+admID+`","username":"admin","role":"member"}`, adm); w.Code != 409 {
			t.Fatalf("last administrator: %d", w.Code)
		}
		if w := e.do("POST", "/ui/api/users/delete", `{"id":"`+admID+`"}`, adm); w.Code != 409 {
			t.Fatalf("delete oneself: %d", w.Code)
		}
		if w := e.do("POST", "/ui/api/users/delete", `{"id":"`+aliceID+`"}`, adm); w.Code != 200 {
			t.Fatal(w.Code)
		}
		// Changing one's own password: the old one stops working.
		if w := e.do("POST", "/ui/api/auth/password", `{"current":"correct horse","new":"brand new pass"}`, adm); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if w := e.do("POST", "/ui/api/auth/login", `{"username":"admin","password":"correct horse"}`, nil); w.Code != 401 {
			t.Fatalf("old password: %d", w.Code)
		}
		e.login("admin", "brand new pass")
	})
}
