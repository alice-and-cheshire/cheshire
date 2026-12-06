package music

import (
	"errors"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
)

// A new refresh token Spotify gave on a refresh is written into the account, and the client stays
// the same (audit: before, it was silently lost). An account linked again in the meantime is not
// overwritten by the old client's late token.
func TestAccountsKeepRotatedRefreshToken(t *testing.T) {
	store := &memAccounts{list: []musicaccounts.Account{{ID: "a", RefreshToken: "t1"}}}
	var rotate func(string)
	made := 0
	acc, err := NewAccounts(store, func(tok string, rotated func(string)) WebAPI {
		made++
		rotate = rotated
		return &fakeAPI{}
	})
	if err != nil {
		t.Fatal(err)
	}
	first := acc.API("a")
	rotate("t2")
	if a, _ := acc.Get("a"); a.RefreshToken != "t2" || store.list[0].RefreshToken != "t2" {
		t.Fatalf("the new token was not written: %+v / %+v", a, store.list)
	}
	if acc.API("a") != first || made != 1 {
		t.Fatal("the client was recreated after its own new token")
	}
	rotate("t3") // the same client's second refresh already goes from t2
	if a, _ := acc.Get("a"); a.RefreshToken != "t3" {
		t.Fatalf("second new token: %+v", a)
	}

	// Linked again: the account has its own token, a late answer to the old client does not touch it.
	if err := acc.update(func(l []musicaccounts.Account) ([]musicaccounts.Account, error) {
		l[0].RefreshToken = "relinked"
		return l, nil
	}); err != nil {
		t.Fatal(err)
	}
	rotate("late")
	if a, _ := acc.Get("a"); a.RefreshToken != "relinked" {
		t.Fatalf("the old client overwrote the new link: %+v", a)
	}

	// A store failure: the token in memory does not change, the next new token is written again.
	acc.API("a")
	store.fail = errors.New("disk full")
	rotate("r1")
	if a, _ := acc.Get("a"); a.RefreshToken != "relinked" {
		t.Fatalf("on a store failure: %+v", a)
	}
	store.fail = nil
	rotate("r2")
	if a, _ := acc.Get("a"); a.RefreshToken != "r2" {
		t.Fatalf("after the failure: %+v", a)
	}
}
