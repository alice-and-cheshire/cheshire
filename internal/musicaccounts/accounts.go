// Package musicaccounts holds linked Spotify accounts as data (docs/spotify.md, "Several
// accounts"): the account record, the AccountStore storage port and the old files (tokens.json,
// accounts.json). The set's rules (default, people, Web API clients) are in internal/hub/music;
// here is what the storage adapters (store/hubstate, store/legacy) also see, without knowing the hub.
package musicaccounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// LegacyAccountID is the account the old single token was moved into (store.
// LegacySpotifyAccountID). Its per-station bundles live in the old Soloist directories: stations
// paired before accounts existed need not be paired again.
const LegacyAccountID = "legacy"

// Account is a linked Spotify account.
type Account struct {
	ID            string    `json:"id"`
	SpotifyUserID string    `json:"spotify_user_id,omitempty"`
	DisplayName   string    `json:"display_name,omitempty"`
	DeviceName    string    `json:"device_name,omitempty"`
	PersonID      string    `json:"person_id,omitempty"`
	Default       bool      `json:"default,omitempty"`
	RefreshToken  string    `json:"refresh_token"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Label is how to name the account to a person: the Spotify name, the id or «аккаунт по умолчанию».
func (a Account) Label() string {
	switch {
	case a.DisplayName != "":
		return a.DisplayName
	case a.SpotifyUserID != "":
		return a.SpotifyUserID
	case a.Default:
		return "аккаунт по умолчанию"
	}
	return "аккаунт " + a.ID
}

// AccountStore is where accounts live: the hub's store (store/hubstate) or a file (FileAccounts).
// music.Accounts reads and writes the whole set.
type AccountStore interface {
	LoadAccounts() ([]Account, error)
	// SaveAccounts writes the whole set: whatever is not in it is deleted.
	SaveAccounts(list []Account) error
}

// Tokens is the old single token in DIR/tokens.json: that is how the import of old files reads it.
type Tokens struct {
	RefreshToken string    `json:"refresh_token"`
	UpdatedAt    time.Time `json:"updated_at"`
}

const (
	tokensFile   = "tokens.json"
	accountsFile = "accounts.json"
)

// FileTokens is DIR/tokens.json from before the hub's store.
type FileTokens struct{ Dir string }

// LoadTokens returns the token; nil without an error means not linked.
func (f FileTokens) LoadTokens() (*Tokens, error) {
	raw, err := os.ReadFile(filepath.Join(f.Dir, tokensFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t Tokens
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", tokensFile, err)
	}
	if t.RefreshToken == "" {
		return nil, nil
	}
	return &t, nil
}

// FileAccounts keeps accounts in DIR/accounts.json (a hub without a store). Until the file exists, the token from
// tokens.json is read as the default account LegacyAccountID.
type FileAccounts struct{ Dir string }

func (f FileAccounts) LoadAccounts() ([]Account, error) {
	raw, err := os.ReadFile(filepath.Join(f.Dir, accountsFile))
	if errors.Is(err, os.ErrNotExist) {
		t, err := FileTokens(f).LoadTokens()
		if err != nil || t == nil {
			return nil, err
		}
		return []Account{{ID: LegacyAccountID, Default: true, RefreshToken: t.RefreshToken,
			CreatedAt: t.UpdatedAt, UpdatedAt: t.UpdatedAt}}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Account
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", accountsFile, err)
	}
	return out, nil
}

func (f FileAccounts) SaveAccounts(list []Account) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(f.Dir, accountsFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(f.Dir, accountsFile))
}
