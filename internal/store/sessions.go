package store

// sessions.go: browser sessions and API tokens (auth.Backend): only sha256 of the values.

import (
	"context"
	"database/sql"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
)

// CreateSession stores a new session.
func (c *Conn) CreateSession(ctx context.Context, s accounts.Session) error {
	_, err := c.exec(ctx, `INSERT INTO sessions (id_hash, user_id, created_at, expires_at, last_seen_at, user_agent, method)
VALUES (?, ?, ?, ?, ?, ?, ?)`, s.IDHash, s.UserID, ms(s.CreatedAt), ms(s.ExpiresAt), ms(s.LastSeenAt), s.UserAgent, s.Method)
	return err
}

// SessionByHash returns a session by the sha256 of its cookie.
func (c *Conn) SessionByHash(ctx context.Context, idHash string) (accounts.Session, error) {
	var s accounts.Session
	var created, expires, seen int64
	err := c.queryRow(ctx, `SELECT id_hash, user_id, created_at, expires_at, last_seen_at, user_agent, method FROM sessions WHERE id_hash = ?`,
		idHash).Scan(&s.IDHash, &s.UserID, &created, &expires, &seen, &s.UserAgent, &s.Method)
	s.CreatedAt, s.ExpiresAt, s.LastSeenAt = fromMS(created), fromMS(expires), fromMS(seen)
	return s, notFound(err, "session")
}

// TouchSession: the session was used, extend it.
func (c *Conn) TouchSession(ctx context.Context, idHash string, lastSeen, expires time.Time) error {
	_, err := c.exec(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id_hash = ?`, ms(lastSeen), ms(expires), idHash)
	return err
}

// DeleteSession logs out.
func (c *Conn) DeleteSession(ctx context.Context, idHash string) error {
	_, err := c.exec(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash)
	return err
}

// DeleteUserSessions deletes all sessions of a user (disabled, changed the password).
func (c *Conn) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := c.exec(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// DeleteExpiredSessions cleans up expired sessions; returns how many were deleted.
func (c *Conn) DeleteExpiredSessions(ctx context.Context, now time.Time) (int, error) {
	res, err := c.exec(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, ms(now))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// CreateAPIToken stores a new token.
func (c *Conn) CreateAPIToken(ctx context.Context, t accounts.APIToken) error {
	_, err := c.exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_hash, created_at, last_used_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)`, t.ID, t.UserID, t.Name, t.TokenHash, ms(t.CreatedAt), nullMS(t.LastUsedAt), nullMS(t.ExpiresAt))
	return err
}

const tokenColumns = `id, user_id, name, token_hash, created_at, last_used_at, expires_at`

func scanToken(sc interface{ Scan(...any) error }) (accounts.APIToken, error) {
	var t accounts.APIToken
	var created int64
	var used, expires sql.NullInt64
	if err := sc.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &created, &used, &expires); err != nil {
		return accounts.APIToken{}, err
	}
	t.CreatedAt, t.LastUsedAt, t.ExpiresAt = fromMS(created), fromNullMS(used), fromNullMS(expires)
	return t, nil
}

// APITokenByHash returns a token by the sha256 of its value.
func (c *Conn) APITokenByHash(ctx context.Context, hash string) (accounts.APIToken, error) {
	t, err := scanToken(c.queryRow(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE token_hash = ?`, hash))
	return t, notFound(err, "api token")
}

// TouchAPIToken: the token was used.
func (c *Conn) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	_, err := c.exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, ms(at), id)
	return err
}

// ListAPITokens returns a user's tokens, newest first.
func (c *Conn) ListAPITokens(ctx context.Context, userID string) ([]accounts.APIToken, error) {
	return queryAll(ctx, c, scanToken, `SELECT `+tokenColumns+` FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC, id`, userID)
}

// DeleteAPIToken revokes a user's token.
func (c *Conn) DeleteAPIToken(ctx context.Context, userID, id string) error {
	res, err := c.exec(ctx, `DELETE FROM api_tokens WHERE user_id = ? AND id = ?`, userID, id)
	if err != nil {
		return err
	}
	return affected(res, "api token "+id)
}
