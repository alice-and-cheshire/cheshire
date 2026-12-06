package store

// credentials.go: tokens the hub gets by itself while running (the Spotify refresh token), not
// settings people enter. Always encrypted.

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// CredentialSpotifyRefresh is the refresh token of the linked Spotify account.
const CredentialSpotifyRefresh = "spotify.refresh_token"

func credentialWhere(name string) string { return "credentials/" + name }

// Credential returns the value and when it was written; false when absent or not decrypted.
func (c *Conn) Credential(ctx context.Context, name string) (string, time.Time, bool, error) {
	var raw string
	var at int64
	err := c.queryRow(ctx, `SELECT value, updated_at FROM credentials WHERE name = ?`, name).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	v, err := c.open(credentialWhere(name), raw)
	if err != nil {
		return "", time.Time{}, false, nil
	}
	return v, fromMS(at), true, nil
}

// PutCredential writes the value (encrypted); a zero at means now.
func (c *Conn) PutCredential(ctx context.Context, name, value string, at time.Time) error {
	sealed, err := c.seal(credentialWhere(name), value)
	if err != nil {
		return err
	}
	if at.IsZero() {
		at = c.now()
	}
	_, err = c.exec(ctx, `INSERT INTO credentials (name, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT (name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, name, sealed, ms(at))
	return err
}

// BrokenCredentials returns the names of values this key does not decrypt.
func (c *Conn) BrokenCredentials(ctx context.Context) ([]string, error) {
	rows, err := c.query(ctx, `SELECT name, value FROM credentials ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type row struct{ name, raw string }
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.name, &r.raw); err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range all {
		if _, err := c.open(credentialWhere(r.name), r.raw); err != nil {
			out = append(out, r.name)
		}
	}
	return out, nil
}
