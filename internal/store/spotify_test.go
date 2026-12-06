package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The whole set: tokens are encrypted, the person and "default" move between accounts in one write,
// deleting a person removes the link, the schema refuses a second "default".
func TestSpotifyAccounts(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		for _, id := range []string{"p1", "p2"} {
			if err := s.SavePerson(ctx, Person{ID: id, Name: id}, nil); err != nil {
				t.Fatal(err)
			}
		}
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		list := []SpotifyAccount{
			{ID: "a", SpotifyUserID: "u-a", DisplayName: "Тася", DeviceName: "Cheshire · Тася", PersonID: "p1", Default: true, RefreshToken: "tok-a", CreatedAt: at},
			{ID: "b", SpotifyUserID: "u-b", PersonID: "p2", RefreshToken: "tok-b", CreatedAt: at.Add(time.Second)},
		}
		if err := s.ReplaceSpotifyAccounts(ctx, list); err != nil {
			t.Fatal(err)
		}
		var raw string
		_ = s.queryRow(ctx, `SELECT refresh_token FROM spotify_accounts WHERE id = 'a'`).Scan(&raw)
		if strings.Contains(raw, "tok-a") || !IsSealed(raw) {
			t.Fatal("token stored in plain text")
		}
		got, err := s.SpotifyAccounts(ctx)
		if err != nil || len(got) != 2 || got[0].ID != "a" || !got[0].Default || got[0].RefreshToken != "tok-a" ||
			got[0].DeviceName != "Cheshire · Тася" || got[1].PersonID != "p2" || got[1].Default {
			t.Fatalf("%+v %v", got, err)
		}

		// Person p1 and "default" move to b, a is left without a person.
		list[0].PersonID, list[0].Default = "", false
		list[1].PersonID, list[1].Default = "p1", true
		if err := s.ReplaceSpotifyAccounts(ctx, list); err != nil {
			t.Fatal(err)
		}
		got, _ = s.SpotifyAccounts(ctx)
		if got[0].PersonID != "" || got[0].Default || got[1].PersonID != "p1" || !got[1].Default {
			t.Fatalf("move: %+v", got)
		}
		if err := s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{
			{ID: "a", Default: true, RefreshToken: "x"}, {ID: "b", Default: true, RefreshToken: "y"},
		}); err == nil {
			t.Fatal("two default accounts accepted")
		}
		if err := s.DeletePerson(ctx, "p1"); err != nil {
			t.Fatal(err)
		}
		got, _ = s.SpotifyAccounts(ctx)
		if got[1].PersonID != "" || got[1].RefreshToken != "tok-b" {
			t.Fatalf("after deleting the person: %+v", got)
		}
		// Deletion: what is not in the set is not in the database either.
		if err := s.ReplaceSpotifyAccounts(ctx, got[1:]); err != nil {
			t.Fatal(err)
		}
		if got, _ = s.SpotifyAccounts(ctx); len(got) != 1 || got[0].ID != "b" {
			t.Fatalf("deletion: %+v", got)
		}
	})
}

// A live hub with one token in credentials: after the update the token is the default account, the
// same one, and it left credentials (otherwise deleting all accounts would bring it back at the next start).
func TestSpotifyCredentialAdopted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cheshire.db")
	ctx := context.Background()
	s, err := Open(ctx, "sqlite://"+path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	if err := s.PutCredential(ctx, CredentialSpotifyRefresh, "live-token", at); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s, err = Open(ctx, "sqlite://"+path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	got, err := s.SpotifyAccounts(ctx)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	a := got[0]
	if a.ID != LegacySpotifyAccountID || !a.Default || a.RefreshToken != "live-token" || !a.UpdatedAt.Equal(at) || a.PersonID != "" {
		t.Fatalf("moved wrongly: %+v", a)
	}
	if _, _, ok, _ := s.Credential(ctx, CredentialSpotifyRefresh); ok {
		t.Fatal("old token stayed in credentials")
	}
	// Opening again touches nothing: the accounts already exist.
	if adopted, err := s.adoptSpotifyCredential(ctx); adopted || err != nil {
		t.Fatal(adopted, err)
	}
}

// A token under another key is not moved: it stays where BrokenCredentials will see it.
func TestSpotifyCredentialWrongKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cheshire.db")
	ctx := context.Background()
	s, err := Open(ctx, "sqlite://"+path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutCredential(ctx, CredentialSpotifyRefresh, "tok", time.Time{}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	s, err = Open(ctx, "sqlite://"+path, []byte("ffffffffffffffffffffffffffffffff"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if got, _ := s.SpotifyAccounts(ctx); len(got) != 0 {
		t.Fatalf("undecrypted token moved: %+v", got)
	}
	if broken, _ := s.BrokenCredentials(ctx); len(broken) != 1 {
		t.Fatal(broken)
	}
}

// Importing the old tokens.json writes the legacy account, not credentials: the move from
// credentials happens only when the database opens, and the import runs after that.
func TestImportLegacySpotify(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		if err := s.ImportLegacySpotify(ctx, "t1", time.Time{}); err != nil {
			t.Fatal(err)
		}
		if err := s.ImportLegacySpotify(ctx, "t2", time.Time{}); err != nil {
			t.Fatal(err)
		}
		got, _ := s.SpotifyAccounts(ctx)
		if len(got) != 1 || got[0].ID != LegacySpotifyAccountID || !got[0].Default || got[0].RefreshToken != "t2" {
			t.Fatalf("%+v", got)
		}
	})
}

// Branches of ReplaceSpotifyAccounts that TestSpotifyAccounts does not touch: an account without an
// id, a known account without a token (fields are updated, the token in the database stays), a new
// one without a token (an error with the id and a rollback of the whole set).
func TestReplaceSpotifyAccountsEdges(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		if err := s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{ID: "a", RefreshToken: "tok-a", CreatedAt: at},
			{ID: "b", RefreshToken: "tok-b", CreatedAt: at.Add(time.Second)}}); err != nil {
			t.Fatal(err)
		}
		err := s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{ID: "a", RefreshToken: "x"}, {RefreshToken: "y"}})
		if err == nil || err.Error() != "store: spotify account without id" {
			t.Fatalf("without an id: %v", err)
		}
		err = s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{ID: "a", Default: true}, {ID: "c", DisplayName: "new"}})
		if err == nil || err.Error() != "store: spotify account c: no refresh token" {
			t.Fatalf("new one without a token: %v", err)
		}
		if got, _ := s.SpotifyAccounts(ctx); len(got) != 2 || got[0].Default || got[1].ID != "b" {
			t.Fatalf("rollback: %+v", got)
		}
		upd := at.Add(time.Hour)
		if err := s.ReplaceSpotifyAccounts(ctx, []SpotifyAccount{{ID: "a", SpotifyUserID: "u", DisplayName: "Тася",
			DeviceName: "dev", Default: true, CreatedAt: at.Add(time.Minute), UpdatedAt: upd}}); err != nil {
			t.Fatal(err)
		}
		got, err := s.SpotifyAccounts(ctx)
		if err != nil || len(got) != 1 {
			t.Fatalf("%+v %v", got, err)
		}
		a := got[0]
		if a.ID != "a" || a.RefreshToken != "tok-a" || a.SpotifyUserID != "u" || a.DisplayName != "Тася" ||
			a.DeviceName != "dev" || !a.Default || !a.CreatedAt.Equal(at) || !a.UpdatedAt.Equal(upd) {
			t.Fatalf("known one without a token: %+v", a)
		}
	})
}
