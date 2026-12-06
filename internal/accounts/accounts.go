// Package accounts holds the records of UI users and how they sign in: the account and its role,
// the browser session, the API token, the OIDC link and the person to link to
// (docs/architecture.md §4.6). This is data without login rules: the storage (internal/store)
// keeps it, and the login service (internal/auth) works with it through its own ports. The
// package imports nothing from the module, so the storage does not depend on the login service
// with its HTTP handlers, and the service does not depend on the database.
package accounts

import (
	"errors"
	"time"
)

// ErrNotFound: no such record (user, session, token, link).
var ErrNotFound = errors.New("not found")

// Role is the set of rights in the UI.
type Role string

const (
	// RoleAdmin can do everything: settings, users, stations, MCP, the log of all turns.
	RoleAdmin Role = "admin"
	// RoleMember sees their own voice and memory and controls stations (volume, stop, announcements).
	RoleMember Role = "member"
)

// Valid reports whether the role is known.
func (r Role) Valid() bool { return r == RoleAdmin || r == RoleMember }

// Account is a UI user.
type Account struct {
	ID          string
	Username    string
	DisplayName string
	Role        Role
	// PasswordHash is argon2id in PHC format (internal/auth); "" means no password login (OIDC only).
	PasswordHash string
	// PersonID is the person (voice profile) whose voice and memory the user sees; "" means nobody.
	PersonID  string
	Disabled  bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Session is a browser login. The cookie carries a random value, the database only its sha256.
type Session struct {
	IDHash     string
	UserID     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSeenAt time.Time
	UserAgent  string
	// Method is how it was opened: SessionPassword or SessionOIDC ("" for sessions from before
	// schema v2, treated as password).
	Method string
}

// How a session was opened.
const (
	SessionPassword = "password"
	SessionOIDC     = "oidc"
)

// APIToken is a token for scripts and HA: "chs_…", stored as sha256.
type APIToken struct {
	ID         string
	UserID     string
	Name       string
	TokenHash  string
	CreatedAt  time.Time
	LastUsedAt time.Time
	// ExpiresAt: zero means it never expires.
	ExpiresAt time.Time
}

// Identity links a user to an account at an OIDC provider.
type Identity struct {
	Issuer    string
	Subject   string
	UserID    string
	Email     string
	CreatedAt time.Time
}

// PersonRef is a person to choose when linking a user.
type PersonRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
