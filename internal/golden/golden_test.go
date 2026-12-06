package golden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeT catches Fatalf without failing the real test.
type fakeT struct {
	testing.TB
	failed string
}

func (f *fakeT) Helper()      {}
func (f *fakeT) Name() string { return "TestX" }
func (f *fakeT) Fatalf(format string, args ...any) {
	f.failed = format
	panic(f)
}
func (f *fakeT) Fatal(args ...any) { f.Fatalf("fatal") }

func check(path string, got []byte) (failed string) {
	f := &fakeT{}
	defer func() {
		if r := recover(); r != nil && r != any(f) {
			panic(r)
		}
		failed = f.failed
	}()
	Check(f, path, got)
	return ""
}

func TestCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "x.golden")
	if failed := check(path, []byte("a\n")); !strings.Contains(failed, "will create") {
		t.Fatalf("no snapshot: %q", failed)
	}
	*update = true
	if failed := check(path, []byte("a\nb\n")); failed != "" {
		t.Fatalf("-update: %q", failed)
	}
	*update = false
	if b, _ := os.ReadFile(path); string(b) != "a\nb\n" {
		t.Fatalf("rewritten %q", b)
	}
	if failed := check(path, []byte("a\nb\n")); failed != "" {
		t.Fatalf("match: %q", failed)
	}
	if failed := check(path, []byte("a\nc\n")); !strings.Contains(failed, "differs") {
		t.Fatalf("mismatch: %q", failed)
	}
	if Update() {
		t.Fatal("Update without the flag")
	}
	if d := Diff("a\nb", "a\nc"); !strings.Contains(d, `"b"`) || !strings.Contains(d, `"c"`) || strings.Contains(d, `"a"`) == false {
		t.Fatalf("diff:\n%s", d)
	}
}
