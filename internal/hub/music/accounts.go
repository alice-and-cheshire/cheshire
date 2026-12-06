// accounts.go — Spotify accounts (docs/spotify.md, "Several accounts"): each has its own refresh
// token and Web API client, an account is linked to a person or to nobody, exactly one is the
// default. The set lives in memory and is written to AccountStore (internal/musicaccounts) whole
// after every edit: only linking (auth.go) and the integrations page (uiapi.go), i.e. the hub
// itself, edit it. Errors that reach the UI stay in Russian: it shows them verbatim.
package music

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

// devicePrefix — the start of an account's personal Connect device name: «Cheshire · Тася».
const devicePrefix = "Cheshire · "

// NewWebAPI — a Web API client from a refresh token; rotated — Spotify gave this client a new
// refresh token (Accounts writes it into the account).
type NewWebAPI func(refreshToken string, rotated func(string)) WebAPI

// Accounts — the accounts and their Web API clients.
type Accounts struct {
	store musicaccounts.AccountStore
	// newAPI — a Web API client from a refresh token; a field for the tests.
	newAPI NewWebAPI
	now    func() time.Time

	mu      sync.Mutex
	list    []musicaccounts.Account
	clients map[string]cachedAPI
	// onChange — the set changed (Spotify rebuilds the bundles); called without the lock.
	onChange func()
}

// cachedAPI — one account's client: one per account while the token is the same, otherwise every
// call would exchange the refresh token for an access token again. A token the client got in
// exchange (rotated) is carried on by the same client.
type cachedAPI struct {
	token string
	api   WebAPI
}

// NewAccounts — accounts from store. A read error gives an empty set: music is "not linked" rather
// than the hub not starting; an edit in the UI would rewrite the whole set, so there will be none (saveErr).
func NewAccounts(store musicaccounts.AccountStore, newAPI NewWebAPI) (*Accounts, error) {
	a := &Accounts{store: store, newAPI: newAPI, now: time.Now, clients: map[string]cachedAPI{}}
	list, err := store.LoadAccounts()
	if err != nil {
		return nil, err
	}
	a.list = normalize(list)
	return a, nil
}

// List — a copy of the set, oldest first.
func (a *Accounts) List() []musicaccounts.Account {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.list)
}

// Get — an account by id.
func (a *Accounts) Get(id string) (musicaccounts.Account, bool) {
	return a.find(func(x musicaccounts.Account) bool { return x.ID == id })
}

// Default — the default account.
func (a *Accounts) Default() (musicaccounts.Account, bool) {
	return a.find(func(x musicaccounts.Account) bool { return x.Default })
}

// ForPerson — the person's account.
func (a *Accounts) ForPerson(personID string) (musicaccounts.Account, bool) {
	if personID == "" {
		return musicaccounts.Account{}, false
	}
	return a.find(func(x musicaccounts.Account) bool { return x.PersonID == personID })
}

func (a *Accounts) find(match func(musicaccounts.Account) bool) (musicaccounts.Account, bool) {
	if a == nil {
		return musicaccounts.Account{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := slices.IndexFunc(a.list, match); i >= 0 {
		return a.list[i], true
	}
	return musicaccounts.Account{}, false
}

// Linked — there is at least one account with a working token.
func (a *Accounts) Linked() bool {
	return slices.ContainsFunc(a.List(), func(x musicaccounts.Account) bool { return x.RefreshToken != "" })
}

// API — the account's Web API client; nil if there is no such account or the token did not decrypt.
func (a *Accounts) API(id string) WebAPI {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.list, func(x musicaccounts.Account) bool { return x.ID == id })
	if i < 0 || a.list[i].RefreshToken == "" {
		return nil
	}
	tok := a.list[i].RefreshToken
	if c, ok := a.clients[id]; ok && c.token == tok {
		return c.api
	}
	// cur — the token the client refreshes with now; rotated is called under its ReuseTokenSource's
	// lock, one at a time, so no lock of its own is needed.
	cur := tok
	api := a.newAPI(tok, func(fresh string) {
		if a.rotated(id, cur, fresh) {
			cur = fresh
		}
	})
	a.clients[id] = cachedAPI{token: tok, api: api}
	return api
}

// rotated — the client of account id, refreshing with token old, got a new refresh token from
// Spotify: it is written into the account (the previous one may stop working), and the client
// stays in the cache under the new token. An account that was unlinked or linked again in the
// meantime is not touched (false).
func (a *Accounts) rotated(id, old, fresh string) bool {
	err := a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 || list[i].RefreshToken != old {
			return nil, errStaleRotation
		}
		list[i].RefreshToken, list[i].UpdatedAt = fresh, a.now()
		return list, nil
	})
	if err != nil {
		return false
	}
	a.mu.Lock()
	if c, ok := a.clients[id]; ok && c.token == old {
		a.clients[id] = cachedAPI{token: fresh, api: c.api}
	}
	a.mu.Unlock()
	return true
}

// update — an edit of the set in one transaction: fn changes a copy, normalize fixes "default",
// store writes, and only then the set in memory changes. A store error means nothing changed.
func (a *Accounts) update(fn func(list []musicaccounts.Account) ([]musicaccounts.Account, error)) error {
	a.mu.Lock()
	next, err := fn(slices.Clone(a.list))
	if err != nil {
		a.mu.Unlock()
		return err
	}
	next = normalize(next)
	if err := a.store.SaveAccounts(next); err != nil {
		a.mu.Unlock()
		return fmt.Errorf("spotify accounts: %w", err)
	}
	a.list = next
	onChange := a.onChange
	a.mu.Unlock()
	if onChange != nil {
		onChange()
	}
	return nil
}

// normalize — exactly one default account if there are accounts: the oldest of the marked ones or,
// without a mark, the oldest one.
func normalize(list []musicaccounts.Account) []musicaccounts.Account {
	slices.SortStableFunc(list, func(x, y musicaccounts.Account) int { return x.CreatedAt.Compare(y.CreatedAt) })
	def := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.Default })
	if def < 0 && len(list) > 0 {
		def = 0
	}
	for i := range list {
		list[i].Default = i == def
	}
	return list
}

// SetDefault — account id becomes the default account.
func (a *Accounts) SetDefault(id string) error {
	return a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 {
			return nil, errNoAccount
		}
		for j := range list {
			list[j].Default = j == i
		}
		return list, nil
	})
}

// SetPerson — account id is linked to person personID ("" — to nobody). If the person already had
// another account, an error: unlink it first, so as not to lose it silently.
func (a *Accounts) SetPerson(id, personID string) error {
	return a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 {
			return nil, errNoAccount
		}
		if personID != "" {
			if j := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.PersonID == personID }); j >= 0 && j != i {
				return nil, fmt.Errorf("у этого человека уже есть аккаунт Spotify «%s»", list[j].Label())
			}
		}
		list[i].PersonID = personID
		list[i].UpdatedAt = a.now()
		return list, nil
	})
}

// Delete — unlinks an account. The default goes to the oldest of the remaining ones.
func (a *Accounts) Delete(id string) error {
	return a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 {
			return nil, errNoAccount
		}
		return slices.Delete(list, i, i+1), nil
	})
}

// setProfile — the Spotify name and id of an account, learned after linking (a migrated token).
func (a *Accounts) setProfile(id string, p spotify.Profile) error {
	return a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 {
			return nil, errNoAccount
		}
		if p.ID != "" && slices.ContainsFunc(list, func(x musicaccounts.Account) bool { return x.ID != id && x.SpotifyUserID == p.ID }) {
			return nil, fmt.Errorf("Spotify account %s is linked twice", p.ID)
		}
		list[i].SpotifyUserID, list[i].DisplayName = p.ID, p.DisplayName
		return list, nil
	})
}

// ensureDeviceName — the account's personal device name; an account without a name (migrated) gets
// one assigned and remembered: the device is paired from the phone under it.
func (a *Accounts) ensureDeviceName(id string) (string, error) {
	if acc, ok := a.Get(id); ok && acc.DeviceName != "" {
		return acc.DeviceName, nil
	}
	var name string
	err := a.update(func(list []musicaccounts.Account) ([]musicaccounts.Account, error) {
		i := slices.IndexFunc(list, func(x musicaccounts.Account) bool { return x.ID == id })
		if i < 0 {
			return nil, errNoAccount
		}
		if list[i].DeviceName == "" {
			list[i].DeviceName = uniqueDeviceName(list, list[i].Label())
		}
		name = list[i].DeviceName
		return list, nil
	})
	return name, err
}

// uniqueDeviceName — «Cheshire · Тася», on a clash «Cheshire · Тася 2».
func uniqueDeviceName(list []musicaccounts.Account, label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "Spotify"
	}
	taken := func(n string) bool {
		return slices.ContainsFunc(list, func(x musicaccounts.Account) bool { return strings.EqualFold(x.DeviceName, n) })
	}
	name := devicePrefix + label
	for n := 2; taken(name); n++ {
		name = devicePrefix + label + " " + strconv.Itoa(n)
	}
	return name
}

var (
	errNoAccount     = errors.New("нет такого аккаунта Spotify") // Russian: the UI shows it verbatim
	errStaleRotation = errors.New("the Spotify account changed while the token was refreshing")
)

func newAccountID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// fillProfiles — learns the names of accounts that have none (a migrated token): the UI shows whose
// account it is, and a bundle tells accounts apart by Spotify id. An error waits until the next start.
func (a *Accounts) fillProfiles(ctx context.Context, log func(msg string, args ...any)) {
	for _, acc := range a.List() {
		if acc.SpotifyUserID != "" || acc.RefreshToken == "" {
			continue
		}
		api := a.API(acc.ID)
		if api == nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, controlTimeout)
		p, err := api.Me(cctx)
		cancel()
		if err == nil && p.ID != "" {
			err = a.setProfile(acc.ID, p)
		}
		if err != nil {
			log("spotify: account profile unknown", "account", acc.ID, "err", err)
		}
	}
}
