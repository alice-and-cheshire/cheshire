package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequire(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	serve := func(h http.Handler, u *User) int {
		r := httptest.NewRequest(http.MethodGet, "/ui/api/x", nil)
		if u != nil {
			r = r.WithContext(WithUser(r.Context(), *u))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	admin, member, bogus := &User{Role: RoleAdmin}, &User{Role: RoleMember}, &User{Role: "root"}
	for _, c := range []struct {
		want Role
		u    *User
		code int
	}{
		{RoleMember, nil, http.StatusUnauthorized},
		{RoleMember, member, http.StatusNoContent},
		{RoleMember, admin, http.StatusNoContent},
		{RoleAdmin, member, http.StatusForbidden},
		{RoleAdmin, admin, http.StatusNoContent},
		{RoleMember, bogus, http.StatusForbidden},
	} {
		if got := serve(Require(c.want, ok), c.u); got != c.code {
			t.Errorf("want %s, user %+v: %d, want %d", c.want, c.u, got, c.code)
		}
	}
	// Open is an administrator without a name: everything is open, as before users.
	if got := serve(Open(Require(RoleAdmin, ok)), nil); got != http.StatusNoContent {
		t.Fatalf("Open: %d", got)
	}
}
