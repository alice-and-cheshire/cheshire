// Package auth says who is signed in to the hub UI: the user in the request context and the role
// check. How the user gets there (password, session, OIDC, API token) is decided by the storage
// (the STORE branch, docs/architecture.md §4); the rest of the hub only asks UserFrom and wraps
// its routes in Require. Without a storage the UI is open, as it was: Open puts an administrator
// without a name into every request.
//
// Error texts in the API responses are shown verbatim in the web UI, so they stay Russian.
package auth

import (
	"context"
	"net/http"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
)

// Role is the set of rights in the UI (internal/accounts).
type Role = accounts.Role

const (
	// RoleAdmin can do everything: settings, users, stations, MCP, the log of all turns.
	RoleAdmin = accounts.RoleAdmin
	// RoleMember sees their own voice and memory and controls stations (volume, stop, announcements).
	RoleMember = accounts.RoleMember
)

// covers reports whether role r grants the rights of want.
func covers(r, want Role) bool {
	switch r {
	case RoleAdmin:
		return true
	case RoleMember:
		return want == RoleMember
	}
	return false
}

// User is the signed-in user.
type User struct {
	ID   string
	Name string
	Role Role
	// PersonID is the person (voice profile) linked to the user; "" means nobody.
	PersonID string
	// Open: login is off (Open); the user is not real, the UI is open to whoever reaches it.
	Open bool
}

type userKey struct{}

// WithUser puts the user into the request context.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

// UserFrom returns the request's user; false means not signed in.
func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userKey{}).(User)
	return u, ok
}

// Open is the UI without login: every request comes from an administrator without a name. This
// is how the hub worked before users, and how it works without a storage.
func Open(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), User{Role: RoleAdmin, Open: true})))
	})
}

// Require restricts a route to role want and above: not signed in is 401, too few rights is 403.
// The response is JSON {"error": "…"}, like the rest of /ui/api.
func Require(want Role, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFrom(r.Context())
		switch {
		case !ok:
			httpjson.Error(w, http.StatusUnauthorized, "нужно войти") // "login required"
		case !covers(u.Role, want):
			httpjson.Error(w, http.StatusForbidden, "недостаточно прав") // "not enough rights"
		default:
			next.ServeHTTP(w, r)
		}
	})
}
