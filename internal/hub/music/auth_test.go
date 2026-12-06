package music

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
)

// spotifyFake — the token endpoint and /v1/me: the code "code-<user>" logs in to Spotify account <user>.
type spotifyFake struct {
	mu          sync.Mutex
	forms       []url.Values
	tokenStatus int
}

func (f *spotifyFake) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		status := f.tokenStatus
		f.mu.Unlock()
		if status != 0 && status != http.StatusOK {
			http.Error(w, "bad", status)
			return
		}
		user := strings.TrimPrefix(r.PostForm.Get("code"), "code-")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"refresh_token": "refresh-" + user, "access_token": "access-" + user})
	})
	mux.HandleFunc("GET /me", func(w http.ResponseWriter, r *http.Request) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer access-")
		_ = json.NewEncoder(w).Encode(map[string]string{"id": user, "display_name": strings.ToUpper(user[:1]) + user[1:]})
	})
	return mux
}

func newTestAuth(t *testing.T, tokenStatus int) (*Auth, *http.ServeMux, *spotifyFake) {
	t.Helper()
	fake := &spotifyFake{tokenStatus: tokenStatus}
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	// The hub before accounts: the only token in tokens.json.
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(`{"refresh_token":"working"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := NewAuthWith("id", "secret", "https://spotify.example/", dir, nil)
	a.oauth.Endpoint.TokenURL = srv.URL + "/token"
	a.meURL = srv.URL + "/me"
	a.http = srv.Client()
	mux := http.NewServeMux()
	a.Mount(mux)
	return a, mux, fake
}

func get(mux *http.ServeMux, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	return rec
}

// stateOf — the state from the address of Spotify's login page.
func stateOf(t *testing.T, to string) string {
	t.Helper()
	loc, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	if q.Get("redirect_uri") != "https://spotify.example/spotify/callback" || q.Get("show_dialog") != "true" {
		t.Fatalf("authorize: %s", loc)
	}
	return q.Get("state")
}

// The old /spotify/login relinks the default account (migrated from tokens.json); repeating the same
// state is not accepted.
func TestAuthLoginCallback(t *testing.T) {
	a, mux, fake := newTestAuth(t, http.StatusOK)
	if def, ok := a.Accounts().Default(); !ok || def.ID != musicaccounts.LegacyAccountID || def.RefreshToken != "working" {
		t.Fatalf("tokens.json did not become the default account: %+v", def)
	}
	rec := get(mux, "/spotify/login")
	if rec.Code != http.StatusFound {
		t.Fatal(rec.Code)
	}
	state := stateOf(t, rec.Header().Get("Location"))
	if len(state) != 32 {
		t.Fatalf("state %q", state)
	}
	code := "code-owner"
	rec = get(mux, "/spotify/callback?state="+state+"&code="+url.QueryEscape(code))
	def, _ := a.Accounts().Default()
	if rec.Code != http.StatusOK || def.ID != musicaccounts.LegacyAccountID || def.RefreshToken != "refresh-owner" || def.SpotifyUserID != "owner" {
		t.Fatalf("callback: %d %+v", rec.Code, def)
	}
	if f := fake.forms[0]; f.Get("code") != code || f.Get("grant_type") != "authorization_code" ||
		f.Get("redirect_uri") != "https://spotify.example/spotify/callback" || f.Get("client_secret") != "" {
		t.Fatalf("code exchange: %v", f)
	}
	if rec := get(mux, "/spotify/callback?state="+state+"&code=x"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a repeated state was accepted: %d", rec.Code)
	}
	// The accounts file: a hub restart sees the same set.
	again := NewAuthWith("id", "secret", "https://spotify.example/", a.DataDir(), nil)
	if d, _ := again.Accounts().Default(); d.RefreshToken != "refresh-owner" {
		t.Fatalf("after a restart: %+v", d)
	}
	// Another site does not start linking by navigation.
	req := httptest.NewRequest("GET", "/spotify/login", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site login: %d", rec.Code)
	}
}

// An unauthenticated GET /spotify/callback?code=x used to replace a working token with an empty one.
func TestAuthCallbackNeverWipesToken(t *testing.T) {
	a, mux, fake := newTestAuth(t, http.StatusBadRequest)
	if rec := get(mux, "/spotify/callback?code=x"); rec.Code != http.StatusBadRequest || len(fake.forms) != 0 {
		t.Fatalf("a callback without a state reached the exchange: %d", rec.Code)
	}
	to, _ := a.begin(linkRequest{Admin: true}, time.Now())
	rec := get(mux, "/spotify/callback?state="+stateOf(t, to)+"&code=x")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "Прежние привязки не тронуты") {
		t.Fatalf("failed exchange: %d", rec.Code)
	}
	if d, _ := a.Accounts().Default(); d.RefreshToken != "working" || len(a.Accounts().List()) != 1 {
		t.Fatal("the working token was overwritten")
	}
	// A Spotify refusal is shown, and escaped.
	to, _ = a.begin(linkRequest{Admin: true}, time.Now())
	rec = get(mux, "/spotify/callback?state="+stateOf(t, to)+"&error="+url.QueryEscape("<script>x</script>"))
	if strings.Contains(rec.Body.String(), "<script>x") || !strings.Contains(rec.Body.String(), "&lt;script&gt;") {
		t.Fatalf("the Spotify error is not shown safely: %s", rec.Body.String())
	}
}

func TestAuthStateExpires(t *testing.T) {
	a, _, _ := newTestAuth(t, http.StatusOK)
	to, err := a.begin(linkRequest{Admin: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.takeState(stateOf(t, to), time.Now().Add(stateTTL+time.Second)); ok {
		t.Fatal("an expired state was accepted")
	}
}

// The state remembers what the linking was started for: Tasya's account is linked to Tasya, as a
// separate entry, with a personal device; the default account stays as it was.
func TestAuthStatePerAccount(t *testing.T) {
	a, mux, _ := newTestAuth(t, http.StatusOK)
	toTasya, _ := a.begin(linkRequest{PersonID: "p-tasya"}, time.Now())
	toNew, _ := a.begin(linkRequest{Admin: true, PersonID: "p-fedya"}, time.Now())
	// Callbacks in reverse order: each state leads to its own person.
	if rec := get(mux, "/spotify/callback?state="+stateOf(t, toNew)+"&code=code-fedya"); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := get(mux, "/spotify/callback?state="+stateOf(t, toTasya)+"&code=code-tasya"); rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	tasya, ok := a.Accounts().ForPerson("p-tasya")
	if !ok || tasya.SpotifyUserID != "tasya" || tasya.RefreshToken != "refresh-tasya" || tasya.Default || tasya.DeviceName != "Cheshire · Tasya" {
		t.Fatalf("Tasya: %+v", tasya)
	}
	if fedya, ok := a.Accounts().ForPerson("p-fedya"); !ok || fedya.SpotifyUserID != "fedya" {
		t.Fatalf("Fedya: %+v", fedya)
	}
	if def, _ := a.Accounts().Default(); def.ID != musicaccounts.LegacyAccountID {
		t.Fatalf("the default changed: %+v", def)
	}

	// Tasya's account cannot be relinked with another Spotify account.
	to, _ := a.begin(linkRequest{AccountID: tasya.ID, PersonID: "p-tasya"}, time.Now())
	if rec := get(mux, "/spotify/callback?state="+stateOf(t, to)+"&code=code-fedya"); rec.Code != http.StatusBadGateway {
		t.Fatalf("account swap: %d", rec.Code)
	}
	// A member does not take someone else's already linked account.
	to, _ = a.begin(linkRequest{PersonID: "p-fedya"}, time.Now())
	if rec := get(mux, "/spotify/callback?state="+stateOf(t, to)+"&code=code-tasya"); rec.Code != http.StatusBadGateway {
		t.Fatalf("someone else's account: %d", rec.Code)
	}
	// The same account once more is not a duplicate but a new token.
	to, _ = a.begin(linkRequest{AccountID: tasya.ID, PersonID: "p-tasya"}, time.Now())
	if rec := get(mux, "/spotify/callback?state="+stateOf(t, to)+"&code=code-tasya"); rec.Code != http.StatusOK {
		t.Fatal(rec.Code)
	}
	if n := len(a.Accounts().List()); n != 3 {
		t.Fatalf("%d accounts", n)
	}
	// "Make default" is not given to a member, even through a state.
	to, _ = a.begin(linkRequest{AccountID: tasya.ID, PersonID: "p-tasya", MakeDefault: true}, time.Now())
	get(mux, "/spotify/callback?state="+stateOf(t, to)+"&code=code-tasya")
	if def, _ := a.Accounts().Default(); def.ID != musicaccounts.LegacyAccountID {
		t.Fatal("a member made their account the default")
	}
}

// One Web API client per account while the token is the same: otherwise every call went for an access token again.
func TestAccountsAPICached(t *testing.T) {
	store := &memAccounts{list: []musicaccounts.Account{{ID: "a", RefreshToken: "t1"}}}
	made := 0
	acc, err := NewAccounts(store, func(string, func(string)) WebAPI { made++; return &fakeAPI{} })
	if err != nil {
		t.Fatal(err)
	}
	first, again := acc.API("a"), acc.API("a")
	if first == nil || first != again || made != 1 {
		t.Fatal("the client is not cached")
	}
	if d, _ := acc.Default(); d.ID != "a" {
		t.Fatal("the only account did not become the default")
	}
	if err := acc.update(func(l []musicaccounts.Account) ([]musicaccounts.Account, error) {
		l[0].RefreshToken = "t2"
		return l, nil
	}); err != nil {
		t.Fatal(err)
	}
	if acc.API("a") == first {
		t.Fatal("a token change did not rebuild the client")
	}
	if acc.API("nope") != nil {
		t.Fatal("a client for an account that does not exist")
	}
}

// Exactly one default account: a deleted one passes the mark to the oldest, a person has at most one
// account, a store failure changes nothing.
func TestAccountsInvariants(t *testing.T) {
	store := &memAccounts{list: []musicaccounts.Account{
		{ID: "a", Default: true, RefreshToken: "1", CreatedAt: time.Unix(1, 0)},
		{ID: "b", PersonID: "p1", RefreshToken: "2", CreatedAt: time.Unix(2, 0)},
		{ID: "c", RefreshToken: "3", CreatedAt: time.Unix(3, 0)},
	}}
	acc, _ := NewAccounts(store, func(string, func(string)) WebAPI { return nil })
	if err := acc.SetDefault("c"); err != nil {
		t.Fatal(err)
	}
	if d, _ := acc.Default(); d.ID != "c" {
		t.Fatal(d)
	}
	if err := acc.SetPerson("c", "p1"); err == nil {
		t.Fatal("a second account for a person")
	}
	if err := acc.Delete("c"); err != nil {
		t.Fatal(err)
	}
	if d, _ := acc.Default(); d.ID != "a" {
		t.Fatalf("default after the deletion: %+v", d)
	}
	store.fail = os.ErrPermission
	if err := acc.Delete("a"); err == nil {
		t.Fatal("the store failure did not come through")
	}
	if len(acc.List()) != 2 {
		t.Fatal("the set changed without a write")
	}
}

// Without CHESHIRE_PUBLIC_URL music is not turned off: the accounts are there and refresh their
// tokens, and a new link answers 409 with the setting's name (before, NewAuthWith returned nil, and
// main turned off all music for a deployment that set only SPOTIFY_AUTH_HOST).
func TestAuthWithoutPublicURL(t *testing.T) {
	a := NewAuthWith("id", "secret", "", t.TempDir(), nil)
	if a == nil || a.Accounts() == nil || a.RedirectURI() != "" {
		t.Fatalf("linking without an address: %+v", a)
	}
	mux := http.NewServeMux()
	a.Mount(mux)
	rec := get(mux, "/spotify/login")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CHESHIRE_PUBLIC_URL") {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	if New(a, "", slog.New(slog.DiscardHandler), nil) == nil {
		t.Fatal("music without an address")
	}
	if NewAuthWith("", "secret", "https://hub.example.lan", t.TempDir(), nil) != nil {
		t.Fatal("linking exists without a client id")
	}
}
