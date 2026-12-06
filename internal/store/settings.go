package store

// settings.go: settings added in the UI (the environment is not copied here: it wins anyway,
// legacy/). The key is the environment variable name from the catalog (internal/settings); the
// catalog's secrets are stored encrypted. The hub reads settings once at startup (Settings → a
// snapshot under the environment, source.go): an edit in the UI takes effect after a restart.

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// SettingRow is a table row for the settings page.
type SettingRow struct {
	Key string
	// Value is the decrypted value; "" for a secret that did not decrypt.
	Value string
	// Broken: the secret did not decrypt (another key); the value counts as not set.
	Broken    bool
	UpdatedAt time.Time
	UpdatedBy string
}

func settingWhere(key string) string { return "settings/" + key }

// isSecretKey reports a catalog key with the Secret flag. A key not in the catalog is not a
// secret: the storage does not write such keys (the API checks), but it must read an old row.
func isSecretKey(key string) bool {
	k, ok := settings.Get(key)
	return ok && k.Secret
}

// SettingRows returns all rows, by key.
func (c *Conn) SettingRows(ctx context.Context) ([]SettingRow, error) {
	rows, err := c.query(ctx, `SELECT key, value, updated_at, updated_by FROM settings ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SettingRow
	for rows.Next() {
		var r SettingRow
		var raw string
		var at int64
		if err := rows.Scan(&r.Key, &raw, &at, &r.UpdatedBy); err != nil {
			return nil, err
		}
		r.UpdatedAt = fromMS(at)
		r.Value = raw
		if isSecretKey(r.Key) || IsSealed(raw) {
			v, err := c.open(settingWhere(r.Key), raw)
			r.Value, r.Broken = v, err != nil
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Settings returns the settings snapshot read at startup; broken are the secret keys that did not
// decrypt (they are left out of the snapshot).
func (c *Conn) Settings(ctx context.Context) (snap settings.Map, broken []string, err error) {
	rows, err := c.SettingRows(ctx)
	if err != nil {
		return nil, nil, err
	}
	snap = settings.Map{}
	for _, r := range rows {
		if r.Broken {
			broken = append(broken, r.Key)
			continue
		}
		snap[r.Key] = r.Value
	}
	return snap, broken, nil
}

// Setting returns one value; false when absent or not decrypted.
func (c *Conn) Setting(ctx context.Context, key string) (string, bool, error) {
	var raw string
	err := c.queryRow(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if isSecretKey(key) || IsSealed(raw) {
		v, err := c.open(settingWhere(key), raw)
		if err != nil {
			return "", false, nil
		}
		return v, true, nil
	}
	return raw, true, nil
}

// PutSetting writes a value (a catalog secret encrypted); by is the user id or "import".
func (c *Conn) PutSetting(ctx context.Context, key, value, by string) error {
	stored := value
	if isSecretKey(key) {
		var err error
		if stored, err = c.seal(settingWhere(key), value); err != nil {
			return err
		}
	}
	_, err := c.exec(ctx, `INSERT INTO settings (key, value, updated_at, updated_by) VALUES (?, ?, ?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		key, stored, ms(c.now()), by)
	return err
}

// DeleteSetting removes a value: the default (or the environment) applies.
func (c *Conn) DeleteSetting(ctx context.Context, key string) error {
	_, err := c.exec(ctx, `DELETE FROM settings WHERE key = ?`, key)
	return err
}
