// Package golden holds snapshots for tests: the output is compared with a file in testdata, and
// the -update flag rewrites the file. One flag and one message for the whole module instead of a
// copy in every package (telemetry, UI API, MCP servers, RNN-T); a mismatch prints a line diff,
// not the whole output. Imported by tests only.
package golden

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

var update = flag.Bool("update", false, "rewrite testdata golden files instead of comparing")

// Update reports whether -update is set, for tests that compare on their own (with a tolerance, per case).
func Update() bool { return *update }

// Write stores a snapshot at path (creating the directory).
func Write(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Check compares got with the snapshot at path; with -update it rewrites the snapshot first. A
// mismatch is a Fatal with a line diff (− snapshot, + now).
func Check(t testing.TB, path string, got []byte) {
	t.Helper()
	if *update {
		Write(t, path, got)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("snapshot %s: %v (go test -run %s -update will create it)", path, err, t.Name())
	}
	if string(want) == string(got) {
		return
	}
	t.Fatalf("output differs from snapshot %s (if intended: go test -run %s -update, then check git diff):\n%s",
		path, t.Name(), Diff(string(want), string(got)))
}

// Diff is the line difference want → got.
func Diff(want, got string) string {
	return cmp.Diff(strings.Split(want, "\n"), strings.Split(got, "\n"))
}
