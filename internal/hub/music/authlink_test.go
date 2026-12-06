package music

import (
	"errors"
	"net/http"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/musicaccounts"
	"github.com/alice-and-cheshire/cheshire/internal/spotify"
)

// TestAuthLinkRules — link refusals that the callback shows as the error text: none of them changes
// the set of accounts.
func TestAuthLinkRules(t *testing.T) {
	a, _, _ := newTestAuth(t, http.StatusOK)
	prof := func(id string) spotify.Profile { return spotify.Profile{ID: id, DisplayName: "Spotify " + id} }
	mustLink := func(req linkRequest, id string) musicaccounts.Account {
		t.Helper()
		acc, err := a.link(req, prof(id), "refresh-"+id)
		if err != nil {
			t.Fatal(err)
		}
		return acc
	}
	mustRefuse := func(req linkRequest, p spotify.Profile, want string) {
		t.Helper()
		before := len(a.Accounts().List())
		_, err := a.link(req, p, "refresh")
		if err == nil || err.Error() != want {
			t.Fatalf("link(%+v, %q): %v, want %q", req, p.ID, err, want)
		}
		if n := len(a.Accounts().List()); n != before {
			t.Fatalf("a refusal changed the set: %d → %d", before, n)
		}
	}

	mustLink(linkRequest{PersonID: "p-tasya"}, "tasya")
	mustLink(linkRequest{Admin: true}, "shared")

	mustRefuse(linkRequest{Admin: true}, spotify.Profile{}, "Spotify не назвал аккаунт")
	if _, err := a.link(linkRequest{AccountID: "nope", Admin: true}, prof("x"), "r"); !errors.Is(err, errNoAccount) {
		t.Fatalf("unknown account: %v", err)
	}
	mustRefuse(linkRequest{AccountID: musicaccounts.LegacyAccountID, Admin: true}, prof("tasya"),
		"аккаунт Spotify tasya уже привязан как «Spotify tasya»")
	mustRefuse(linkRequest{PersonID: "p-fedya"}, prof("shared"),
		"аккаунт Spotify shared уже привязан в хабе: его переназначает администратор")
	mustRefuse(linkRequest{PersonID: "p-tasya"}, prof("tasya2"),
		"у этого человека уже есть аккаунт Spotify «Spotify tasya»: сначала отвяжите его")

	// An admin assigns a person to an account without a person.
	if acc := mustLink(linkRequest{Admin: true, PersonID: "p-fedya"}, "shared"); acc.PersonID != "p-fedya" || acc.RefreshToken != "refresh-shared" {
		t.Fatalf("assignment: %+v", acc)
	}
	mustRefuse(linkRequest{Admin: true, PersonID: "p-tasya"}, prof("shared"),
		"аккаунт Spotify shared уже привязан к другому человеку")
	if n := len(a.Accounts().List()); n != 3 {
		t.Fatalf("%d accounts", n)
	}
}
