package musicaccounts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The old single token is read as the default account while there is no accounts.json; after
// the set is written, only the set.
func TestFileAccounts(t *testing.T) {
	dir := t.TempDir()
	f := FileAccounts{Dir: dir}
	if list, err := f.LoadAccounts(); err != nil || list != nil {
		t.Fatalf("empty directory: %v %v", list, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(`{"refresh_token":"r0","updated_at":"2026-01-02T03:04:05Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	list, err := f.LoadAccounts()
	if err != nil || len(list) != 1 || list[0] != (Account{ID: LegacyAccountID, Default: true, RefreshToken: "r0", CreatedAt: at, UpdatedAt: at}) {
		t.Fatalf("from tokens.json: %+v %v", list, err)
	}
	saved := []Account{{ID: "a1", DisplayName: "Тася", RefreshToken: "r1", CreatedAt: at, UpdatedAt: at}}
	if err := f.SaveAccounts(saved); err != nil {
		t.Fatal(err)
	}
	if list, err := f.LoadAccounts(); err != nil || len(list) != 1 || list[0] != saved[0] {
		t.Fatalf("after writing: %+v %v", list, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "accounts.json"), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LoadAccounts(); err == nil {
		t.Fatal("broken accounts.json accepted")
	}
}

// A token without refresh_token is not linked; a broken file is an error with its name.
func TestFileTokens(t *testing.T) {
	dir := t.TempDir()
	for body, want := range map[string]string{`{"refresh_token":""}`: "", `{"refresh_token":"r"}`: "r"} {
		if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		tok, err := FileTokens{Dir: dir}.LoadTokens()
		if err != nil || (want == "") != (tok == nil) || tok != nil && tok.RefreshToken != want {
			t.Fatalf("%s: %+v %v", body, tok, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(`nope`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (FileTokens{Dir: dir}).LoadTokens(); err == nil {
		t.Fatal("broken tokens.json accepted")
	}
}

func TestLabel(t *testing.T) {
	for a, want := range map[Account]string{
		{ID: "x", DisplayName: "Тася", SpotifyUserID: "tasya"}: "Тася",
		{ID: "x", SpotifyUserID: "tasya"}:                      "tasya",
		{ID: "x", Default: true}:                               "аккаунт по умолчанию",
		{ID: "x"}:                                              "аккаунт x",
	} {
		if got := a.Label(); got != want {
			t.Errorf("%+v: %q, expected %q", a, got, want)
		}
	}
}
