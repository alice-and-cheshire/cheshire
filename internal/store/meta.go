package store

// meta.go: housekeeping "key → value" pairs: the installation id and one-off import marks
// (import.<source>, legacy/).

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
)

// MetaInstallationID is the permanent id of this hub installation.
const MetaInstallationID = "installation_id"

// Meta returns the key's value; false when absent.
func (c *Conn) Meta(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := c.queryRow(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// SetMeta writes a key.
func (c *Conn) SetMeta(ctx context.Context, key, value string) error {
	_, err := c.exec(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// DeleteMeta removes a key (to re-import a source, delete its mark).
func (c *Conn) DeleteMeta(ctx context.Context, key string) error {
	_, err := c.exec(ctx, `DELETE FROM meta WHERE key = ?`, key)
	return err
}

// InstallationID returns the installation id; it is created on first use.
func (c *Conn) InstallationID(ctx context.Context) (string, error) {
	if v, ok, err := c.Meta(ctx, MetaInstallationID); err != nil || ok {
		return v, err
	}
	id := newID()
	if _, err := c.exec(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`,
		MetaInstallationID, id); err != nil {
		return "", err
	}
	v, _, err := c.Meta(ctx, MetaInstallationID)
	return v, err
}

// newID returns a random record id: 16 hex characters, like voice profiles.
func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
