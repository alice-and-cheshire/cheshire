package store

// users.go: UI users and their OIDC links (auth.Backend). The name is stored in lower case: "Alice"
// and "alice" are one user.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
)

// ErrConflict: a record with this unique value already exists (the user name).
var ErrConflict = errors.New("already exists")

// NormalizeUsername returns the user name as it is stored.
func NormalizeUsername(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

const userColumns = `id, username, display_name, role, password_hash, person_id, disabled, created_at, updated_at`

func scanUser(sc interface{ Scan(...any) error }) (accounts.Account, error) {
	var a accounts.Account
	var role string
	var hash, person sql.NullString
	var disabled int
	var created, updated int64
	if err := sc.Scan(&a.ID, &a.Username, &a.DisplayName, &role, &hash, &person, &disabled, &created, &updated); err != nil {
		return accounts.Account{}, err
	}
	a.Role = accounts.Role(role)
	a.PasswordHash = hash.String
	a.PersonID = person.String
	a.Disabled = disabled != 0
	a.CreatedAt, a.UpdatedAt = fromMS(created), fromMS(updated)
	return a, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return err
}

// CountUsers returns how many users there are.
func (c *Conn) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := c.queryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser creates a new user; an empty ID is generated. A taken name gives ErrConflict.
func (c *Conn) CreateUser(ctx context.Context, a accounts.Account) error {
	if a.ID == "" {
		return errors.New("store: user id is required")
	}
	a.Username = NormalizeUsername(a.Username)
	if a.Username == "" || !a.Role.Valid() {
		return fmt.Errorf("store: bad user %q / role %q", a.Username, a.Role)
	}
	if _, err := c.UserByName(ctx, a.Username); err == nil {
		return fmt.Errorf("user %s: %w", a.Username, ErrConflict)
	}
	now := c.now()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	_, err := c.exec(ctx, `INSERT INTO users (`+userColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Username, a.DisplayName, string(a.Role), nullString(a.PasswordHash), nullString(a.PersonID),
		boolInt(a.Disabled), ms(a.CreatedAt), ms(now))
	return err
}

// UpdateUser rewrites the whole user (except created_at).
func (c *Conn) UpdateUser(ctx context.Context, a accounts.Account) error {
	a.Username = NormalizeUsername(a.Username)
	if a.Username == "" || !a.Role.Valid() {
		return fmt.Errorf("store: bad user %q / role %q", a.Username, a.Role)
	}
	if other, err := c.UserByName(ctx, a.Username); err == nil && other.ID != a.ID {
		return fmt.Errorf("user %s: %w", a.Username, ErrConflict)
	}
	res, err := c.exec(ctx, `UPDATE users SET username = ?, display_name = ?, role = ?, password_hash = ?, person_id = ?,
disabled = ?, updated_at = ? WHERE id = ?`,
		a.Username, a.DisplayName, string(a.Role), nullString(a.PasswordHash), nullString(a.PersonID),
		boolInt(a.Disabled), ms(c.now()), a.ID)
	if err != nil {
		return err
	}
	return affected(res, "user "+a.ID)
}

// DeleteUser deletes a user; their sessions, tokens and links go by cascade.
func (c *Conn) DeleteUser(ctx context.Context, id string) error {
	res, err := c.exec(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return affected(res, "user "+id)
}

// UserByID returns a user by id.
func (c *Conn) UserByID(ctx context.Context, id string) (accounts.Account, error) {
	a, err := scanUser(c.queryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
	return a, notFound(err, "user "+id)
}

// UserByName returns a user by name (case-insensitive).
func (c *Conn) UserByName(ctx context.Context, username string) (accounts.Account, error) {
	a, err := scanUser(c.queryRow(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, NormalizeUsername(username)))
	return a, notFound(err, "user "+username)
}

// ListUsers returns all users by name.
func (c *Conn) ListUsers(ctx context.Context) ([]accounts.Account, error) {
	return queryAll(ctx, c, scanUser, `SELECT `+userColumns+` FROM users ORDER BY username`)
}

// IdentityByKey returns an OIDC link by (issuer, subject).
func (c *Conn) IdentityByKey(ctx context.Context, issuer, subject string) (accounts.Identity, error) {
	var id accounts.Identity
	var created int64
	err := c.queryRow(ctx, `SELECT issuer, subject, user_id, email, created_at FROM user_identities WHERE issuer = ? AND subject = ?`,
		issuer, subject).Scan(&id.Issuer, &id.Subject, &id.UserID, &id.Email, &created)
	id.CreatedAt = fromMS(created)
	return id, notFound(err, "identity")
}

// LinkIdentity links an OIDC account to a user (a repeat updates the email).
func (c *Conn) LinkIdentity(ctx context.Context, id accounts.Identity) error {
	if id.CreatedAt.IsZero() {
		id.CreatedAt = c.now()
	}
	_, err := c.exec(ctx, `INSERT INTO user_identities (issuer, subject, user_id, email, created_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (issuer, subject) DO UPDATE SET email = excluded.email`,
		id.Issuer, id.Subject, id.UserID, id.Email, ms(id.CreatedAt))
	return err
}

// ListIdentities returns a user's links.
func (c *Conn) ListIdentities(ctx context.Context, userID string) ([]accounts.Identity, error) {
	return queryAll(ctx, c, func(r rowScanner) (accounts.Identity, error) {
		var id accounts.Identity
		var created int64
		err := r.Scan(&id.Issuer, &id.Subject, &id.UserID, &id.Email, &created)
		id.CreatedAt = fromMS(created)
		return id, err
	}, `SELECT issuer, subject, user_id, email, created_at FROM user_identities WHERE user_id = ? ORDER BY issuer, subject`, userID)
}

func affected(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return nil
}
