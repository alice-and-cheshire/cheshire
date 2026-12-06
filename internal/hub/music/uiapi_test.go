package music

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
)

// uiEnv — a manager with linking and three accounts: the shared one (default), Tasya's and Fedya's.
func uiEnv(t *testing.T) (*Spotify, *http.ServeMux) {
	t.Helper()
	store := &memAccounts{list: []musicaccounts.Account{
		{ID: "def", Default: true, RefreshToken: "t0", DisplayName: "Общий", CreatedAt: time.Unix(1, 0)},
		{ID: "tasya", PersonID: "p-tasya", RefreshToken: "t1", DisplayName: "Тася", DeviceName: "Cheshire · Тася", CreatedAt: time.Unix(2, 0)},
		{ID: "fedya", PersonID: "p-fedya", RefreshToken: "t2", DisplayName: "Федя", DeviceName: "Cheshire · Федя", CreatedAt: time.Unix(3, 0)},
	}}
	a := NewAuthWith("id", "secret", "https://hub.example.lan", t.TempDir(), store)
	s := newWithStations(a, "", &fakeStations{people: map[string]string{"p-tasya": "Тася", "p-fedya": "Федя", "p-kid": "Кид"}})
	mux := http.NewServeMux()
	s.MountUI(mux, func(h http.Handler) http.Handler { return h }, func(h http.Handler) http.Handler { return h })
	return s, mux
}

func call(t *testing.T, mux http.Handler, u *auth.User, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if u != nil {
		req = req.WithContext(auth.WithUser(req.Context(), *u))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

var (
	adminUser = &auth.User{ID: "u0", Role: auth.RoleAdmin}
	tasyaUser = &auth.User{ID: "u1", Role: auth.RoleMember, PersonID: "p-tasya"}
	kidUser   = &auth.User{ID: "u2", Role: auth.RoleMember, PersonID: "p-kid"}
)

// A member sees and touches only their own account; assigning people and "default" is for the admin.
func TestUIAccountRoles(t *testing.T) {
	s, mux := uiEnv(t)
	var list uiAccounts
	_ = json.Unmarshal(call(t, mux, tasyaUser, "GET", "/ui/api/spotify/accounts", "").Body.Bytes(), &list)
	if len(list.Accounts) != 1 || list.Accounts[0].ID != "tasya" || list.CanManage || list.Accounts[0].PersonName != "Тася" ||
		list.Accounts[0].Device != "Cheshire · Тася" || list.Accounts[0].Paired {
		t.Fatalf("the member sees: %+v", list)
	}
	list = uiAccounts{}
	_ = json.Unmarshal(call(t, mux, adminUser, "GET", "/ui/api/spotify/accounts", "").Body.Bytes(), &list)
	if len(list.Accounts) != 3 || !list.CanManage || !list.Accounts[0].Default || list.Accounts[0].Device != "" {
		t.Fatalf("the admin sees: %+v", list)
	}
	if rec := call(t, mux, nil, "GET", "/ui/api/spotify/accounts", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", rec.Code)
	}

	for _, c := range []struct {
		user *auth.User
		path string
		body string
		want int
	}{
		{tasyaUser, "/ui/api/spotify/accounts/save", `{"id":"tasya","default":true}`, 403},
		{tasyaUser, "/ui/api/spotify/accounts/delete", `{"id":"fedya"}`, 403},
		{tasyaUser, "/ui/api/spotify/accounts/delete", `{"id":"def"}`, 403},
		{tasyaUser, "/ui/api/spotify/accounts/pair", `{"id":"fedya"}`, 403},
		{tasyaUser, "/ui/api/spotify/link", `{"person_id":"p-fedya"}`, 403},
		{tasyaUser, "/ui/api/spotify/link", `{"account_id":"fedya"}`, 403},
		{kidUser, "/ui/api/spotify/link", `{"person_id":"p-kid","default":true}`, 403},
		{kidUser, "/ui/api/spotify/link", `{}`, 403},
		{adminUser, "/ui/api/spotify/link", `{"person_id":"nobody"}`, 400},
		{adminUser, "/ui/api/spotify/accounts/save", `{"id":"tasya","person_id":"p-fedya"}`, 409}, // Fedya already has one
		{adminUser, "/ui/api/spotify/accounts/pair", `{"id":"def"}`, 409},
	} {
		if rec := call(t, mux, c.user, "POST", c.path, c.body); rec.Code != c.want {
			t.Errorf("%s %s %s: %d %s, want %d", c.user.PersonID, c.path, c.body, rec.Code, rec.Body, c.want)
		}
	}

	// A member starts linking their own account: the state remembers their person.
	rec := call(t, mux, kidUser, "POST", "/ui/api/spotify/link", `{"person_id":"p-kid"}`)
	var link struct{ URL string }
	_ = json.Unmarshal(rec.Body.Bytes(), &link)
	u, err := url.Parse(link.URL)
	if rec.Code != 200 || err != nil {
		t.Fatalf("member linking: %d %s", rec.Code, rec.Body)
	}
	if req, ok := s.auth.takeState(u.Query().Get("state"), time.Now()); !ok || req.PersonID != "p-kid" || req.Admin || req.MakeDefault {
		t.Fatalf("state: %+v", req)
	}

	// A member unlinks their own account; the admin assigns people and "default".
	if rec := call(t, mux, tasyaUser, "POST", "/ui/api/spotify/accounts/delete", `{"id":"tasya"}`); rec.Code != 200 {
		t.Fatalf("own unlink: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, mux, adminUser, "POST", "/ui/api/spotify/accounts/save", `{"id":"fedya","person_id":"","default":true}`); rec.Code != 200 {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
	if def, _ := s.accounts.Default(); def.ID != "fedya" || def.PersonID != "" || len(s.accounts.List()) != 2 {
		t.Fatalf("after the edits: %+v %+v", def, s.accounts.List())
	}
}

// Without linking (no keys) the API answers «не настроен» rather than 404.
func TestUIAccountsNotConfigured(t *testing.T) {
	var s *Spotify
	mux := http.NewServeMux()
	s.MountUI(mux, func(h http.Handler) http.Handler { return h }, func(h http.Handler) http.Handler { return h })
	rec := call(t, mux, adminUser, "GET", "/ui/api/spotify/accounts", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := call(t, mux, adminUser, "POST", "/ui/api/spotify/link", `{}`); rec.Code != http.StatusConflict {
		t.Fatal(rec.Code)
	}
}
