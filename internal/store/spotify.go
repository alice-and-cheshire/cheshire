package store

// spotify.go: Spotify accounts (docs/spotify.md, "Several accounts"): each refresh token is
// encrypted, a person has at most one account, at most one is the default (schema), and at least
// one is, if there are accounts (internal/hub/music sees to that: it changes the whole set).
//
// The former single token lay in credentials['spotify.refresh_token']. adoptSpotifyCredential moves
// it into the account LegacySpotifyAccountID on every database open while there are no accounts: an
// SQL migration cannot re-encrypt the value for its new location (AAD).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LegacySpotifyAccountID is the account the former single token moves into. Under this id music
// finds the Soloist working files paired before accounts existed (the same directory, no new
// pairing of the speakers).
const LegacySpotifyAccountID = "legacy"

// SpotifyAccount is a linked Spotify account.
type SpotifyAccount struct {
	ID            string
	SpotifyUserID string // the Spotify user id (/v1/me); "" when not known yet
	DisplayName   string
	DeviceName    string // the personal Connect device; "" for a migrated one until assigned
	PersonID      string // "" means nobody
	Default       bool
	// RefreshToken is "" for a record this key did not decrypt: the account is visible but cannot
	// play until it is linked again.
	RefreshToken string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func spotifyWhere(id string) string { return "spotify_accounts/" + id }

// SpotifyAccounts returns all accounts, oldest first.
func (c *Conn) SpotifyAccounts(ctx context.Context) ([]SpotifyAccount, error) {
	rows, err := c.query(ctx, `SELECT id, spotify_user_id, display_name, device_name, person_id, is_default,
       refresh_token, created_at, updated_at FROM spotify_accounts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SpotifyAccount
	for rows.Next() {
		var a SpotifyAccount
		var person sql.NullString
		var def int
		var raw string
		var created, updated int64
		if err := rows.Scan(&a.ID, &a.SpotifyUserID, &a.DisplayName, &a.DeviceName, &person, &def, &raw, &created, &updated); err != nil {
			return nil, err
		}
		a.PersonID, a.Default = person.String, def != 0
		a.CreatedAt, a.UpdatedAt = fromMS(created), fromMS(updated)
		if tok, err := c.open(spotifyWhere(a.ID), raw); err == nil {
			a.RefreshToken = tok
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ReplaceSpotifyAccounts writes the whole set of accounts in one transaction: what is not in list
// is deleted. An account with an empty RefreshToken (not decrypted) keeps what is in the database.
func (c *Conn) ReplaceSpotifyAccounts(ctx context.Context, list []SpotifyAccount) error {
	if err := checkSpotifyAccounts(list); err != nil {
		return err
	}
	return c.atomically(ctx, func(c *Conn) error {
		existing, err := dropSpotifyAccountsBut(ctx, c, list)
		if err != nil {
			return err
		}
		// Unique indexes are checked row by row: first clear the flags and people, then write.
		if _, err := c.exec(ctx, `UPDATE spotify_accounts SET is_default = 0, person_id = NULL, spotify_user_id = ''`); err != nil {
			return err
		}
		now := c.now()
		for _, a := range list {
			if err := c.putSpotifyAccount(ctx, a, existing[a.ID], now); err != nil {
				return fmt.Errorf("store: spotify account %s: %w", a.ID, err)
			}
		}
		return nil
	})
}

// checkSpotifyAccounts checks that every account in the set has an id and at most one is the default.
func checkSpotifyAccounts(list []SpotifyAccount) error {
	defaults := 0
	for _, a := range list {
		if a.ID == "" {
			return errors.New("store: spotify account without id")
		}
		if a.Default {
			defaults++
		}
	}
	if defaults > 1 {
		return fmt.Errorf("store: %d default spotify accounts", defaults)
	}
	return nil
}

// dropSpotifyAccountsBut deletes the accounts not in list and returns the ids of all that were in
// the database before.
func dropSpotifyAccountsBut(ctx context.Context, c *Conn, list []SpotifyAccount) (map[string]bool, error) {
	keep := map[string]bool{}
	for _, a := range list {
		keep[a.ID] = true
	}
	have, err := queryAll(ctx, c, func(r rowScanner) (id string, err error) {
		err = r.Scan(&id)
		return id, err
	}, `SELECT id FROM spotify_accounts`)
	if err != nil {
		return nil, err
	}
	existing := map[string]bool{}
	for _, id := range have {
		existing[id] = true
		if keep[id] {
			continue
		}
		if _, err := c.exec(ctx, `DELETE FROM spotify_accounts WHERE id = ?`, id); err != nil {
			return nil, err
		}
	}
	return existing, nil
}

func (c *Conn) putSpotifyAccount(ctx context.Context, a SpotifyAccount, exists bool, now time.Time) error {
	created, updated := a.CreatedAt, a.UpdatedAt
	if created.IsZero() {
		created = now
	}
	if updated.IsZero() {
		updated = now
	}
	var person any
	if a.PersonID != "" {
		person = a.PersonID
	}
	if a.RefreshToken == "" {
		if !exists {
			return errors.New("no refresh token")
		}
		_, err := c.exec(ctx, `UPDATE spotify_accounts SET spotify_user_id = ?, display_name = ?, device_name = ?,
       person_id = ?, is_default = ?, updated_at = ? WHERE id = ?`,
			a.SpotifyUserID, a.DisplayName, a.DeviceName, person, boolInt(a.Default), ms(updated), a.ID)
		return err
	}
	sealed, err := c.seal(spotifyWhere(a.ID), a.RefreshToken)
	if err != nil {
		return err
	}
	_, err = c.exec(ctx, `INSERT INTO spotify_accounts (id, spotify_user_id, display_name, device_name, person_id, is_default,
       refresh_token, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET spotify_user_id = excluded.spotify_user_id, display_name = excluded.display_name,
       device_name = excluded.device_name, person_id = excluded.person_id, is_default = excluded.is_default,
       refresh_token = excluded.refresh_token, updated_at = excluded.updated_at`,
		a.ID, a.SpotifyUserID, a.DisplayName, a.DeviceName, person, boolInt(a.Default), sealed, ms(created), ms(updated))
	return err
}

// ImportLegacySpotify imports the token from the old tokens.json (legacy import) into the account
// LegacySpotifyAccountID; it becomes the default if there is none yet.
func (c *Conn) ImportLegacySpotify(ctx context.Context, token string, at time.Time) error {
	return c.atomically(ctx, func(c *Conn) error {
		list, err := c.SpotifyAccounts(ctx)
		if err != nil {
			return err
		}
		found, hasDefault := false, false
		for i := range list {
			if list[i].Default {
				hasDefault = true
			}
			if list[i].ID == LegacySpotifyAccountID {
				list[i].RefreshToken, list[i].UpdatedAt, found = token, at, true
			}
		}
		if !found {
			list = append(list, SpotifyAccount{ID: LegacySpotifyAccountID, RefreshToken: token, Default: !hasDefault,
				CreatedAt: at, UpdatedAt: at})
		}
		return c.ReplaceSpotifyAccounts(ctx, list)
	})
}

// adoptSpotifyCredential turns the former single token into the default account if there are no
// accounts yet. A value that does not decrypt stays in credentials: the hub names it in the log
// (BrokenCredentials), and the link has to be made again. Without a secret key, nothing.
func (c *Conn) adoptSpotifyCredential(ctx context.Context) (bool, error) {
	if c.box == nil {
		return false, nil
	}
	adopted := false
	err := c.atomically(ctx, func(c *Conn) error {
		var n int
		if err := c.queryRow(ctx, `SELECT COUNT(*) FROM spotify_accounts`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		tok, at, ok, err := c.Credential(ctx, CredentialSpotifyRefresh)
		if err != nil || !ok || tok == "" {
			return err
		}
		if err := c.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{
			ID: LegacySpotifyAccountID, Default: true, RefreshToken: tok, CreatedAt: at, UpdatedAt: at,
		}}); err != nil {
			return err
		}
		if _, err := c.exec(ctx, `DELETE FROM credentials WHERE name = ?`, CredentialSpotifyRefresh); err != nil {
			return err
		}
		adopted = true
		return nil
	})
	return adopted, err
}
