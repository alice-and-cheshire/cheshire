package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity", "token")
	if tok, err := Load(path); tok != "" || err != nil {
		t.Fatalf("no file: %q %v", tok, err)
	}
	for _, tok := range []string{"first-token-0123456789", "second-token-abcdef"} {
		if err := Save(path, " "+tok+"\n"); err != nil {
			t.Fatal(err)
		}
		if got, err := Load(path); got != tok || err != nil {
			t.Fatalf("read %q %v", got, err)
		}
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("permissions: %v %v", st, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
	if err := Save(path, "  \n"); err == nil {
		t.Fatal("empty token written")
	}
	if got, _ := Load(path); got != "second-token-abcdef" {
		t.Fatalf("empty token overwrote the previous one: %q", got)
	}
	// A file that cannot be read (a directory in its place) is an error, not "no token".
	if _, err := Load(filepath.Dir(path)); err == nil {
		t.Fatal("directory read as a token")
	}
}
