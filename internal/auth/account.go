package auth

// account.go: UI users and how they sign in: browser sessions, API tokens and OIDC links
// (docs/architecture.md §4.6). The storage keeps them (internal/store implements the ports
// below); here are the ports and the rules that do not depend on the database.

import (
	"context"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
)

// The records are in internal/accounts: internal/store keeps them without knowing the login
// service. Here are the same types under their old names, so auth's consumers change nothing.
type (
	Account   = accounts.Account
	Session   = accounts.Session
	APIToken  = accounts.APIToken
	Identity  = accounts.Identity
	PersonRef = accounts.PersonRef
)

// ErrNotFound: no such record (user, session, token, link).
var ErrNotFound = accounts.ErrNotFound

// How a session was opened.
const (
	SessionPassword = accounts.SessionPassword
	SessionOIDC     = accounts.SessionOIDC
)

// userOf builds the request's user for the context from its account.
func userOf(a Account) User {
	name := a.DisplayName
	if name == "" {
		name = a.Username
	}
	return User{ID: a.ID, Name: name, Role: a.Role, PersonID: a.PersonID}
}

// Storage ports by aggregate: the login service needs all of them, but each is about its own
// thing. A missing record is an error for which errors.Is(err, ErrNotFound).

// Users are the UI users.
type Users interface {
	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, a Account) error
	UpdateUser(ctx context.Context, a Account) error
	DeleteUser(ctx context.Context, id string) error
	UserByID(ctx context.Context, id string) (Account, error)
	UserByName(ctx context.Context, username string) (Account, error)
	ListUsers(ctx context.Context) ([]Account, error)
}

// Sessions are browser sessions (by sha256 of the cookie).
type Sessions interface {
	CreateSession(ctx context.Context, s Session) error
	SessionByHash(ctx context.Context, idHash string) (Session, error)
	TouchSession(ctx context.Context, idHash string, lastSeen, expires time.Time) error
	DeleteSession(ctx context.Context, idHash string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error)
}

// APITokens are the users' API tokens (by sha256 of the value).
type APITokens interface {
	CreateAPIToken(ctx context.Context, t APIToken) error
	APITokenByHash(ctx context.Context, hash string) (APIToken, error)
	TouchAPIToken(ctx context.Context, id string, at time.Time) error
	ListAPITokens(ctx context.Context, userID string) ([]APIToken, error)
	DeleteAPIToken(ctx context.Context, userID, id string) error
}

// Identities are the users' OIDC links (issuer + subject).
type Identities interface {
	IdentityByKey(ctx context.Context, issuer, subject string) (Identity, error)
	LinkIdentity(ctx context.Context, id Identity) error
	ListIdentities(ctx context.Context, userID string) ([]Identity, error)
}

// People are the persons to link to; PersonExists checks an id on save.
type People interface {
	People(ctx context.Context) ([]PersonRef, error)
	PersonExists(ctx context.Context, id string) (bool, error)
}

// Backend is where the users live: all login ports. The storage (internal/store) implements each,
// and main puts it into every field.
type Backend struct {
	Users      Users
	Sessions   Sessions
	APITokens  APITokens
	Identities Identities
	People     People
}
