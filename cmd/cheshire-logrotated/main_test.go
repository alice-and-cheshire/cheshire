package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeMB writes a file of n lines (n × 10 bytes) and returns its actual size.
func writeMB(t *testing.T, path string, lines int) int64 {
	t.Helper()
	var b strings.Builder
	for i := 0; i < lines; i++ {
		b.WriteString("1234567890")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	return st.Size()
}

func TestRotatorPass(t *testing.T) {
	dir := t.TempDir()
	rot := rotator{dir: dir, max: 100, log: nil}

	small := filepath.Join(dir, "wifid.log")
	big := filepath.Join(dir, "cheshired.log")
	writeMB(t, small, 3)      // 30 bytes, below the threshold
	sz := writeMB(t, big, 40) // 400 bytes, above
	if sz <= 100 {
		t.Fatalf("broken test: %d bytes", sz)
	}

	n, err := rot.pass()
	if err != nil || n != 1 {
		t.Fatalf("pass = %d, err %v; want 1 rotation", n, err)
	}
	// The original is emptied, the copy is in .log.1 (not tmp).
	if st, _ := os.Stat(big); st.Size() != 0 {
		t.Fatalf("original not emptied: %d", st.Size())
	}
	if _, err := os.Stat(big + ".1"); err != nil {
		t.Fatalf("no .log.1: %v", err)
	}
	if _, err := os.Stat(big + ".1.tmp"); !os.IsNotExist(err) {
		t.Fatalf("tmp left behind: %v", err)
	}
	// The small one is untouched; a second pass rotates nothing.
	if st, _ := os.Stat(small); st.Size() != 30 {
		t.Fatalf("small file touched: %d", st.Size())
	}
	if n, _ := rot.pass(); n != 0 {
		t.Fatalf("second pass rotated %d", n)
	}
}

// A file far above the threshold (failures between ticks): .1 holds the TAIL, not the beginning.
func TestRotateKeepsTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")
	var b strings.Builder
	for i := 0; i < 30; i++ { // 300 bytes, threshold 100
		b.WriteString("1234567890")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotate(path, 100); err != nil {
		t.Fatal(err)
	}
	d, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if len(d) != 100 {
		t.Fatalf(".1 has %d bytes, want a tail of 100", len(d))
	}
	if string(d) != strings.Repeat("1234567890", 10) {
		t.Fatalf(".1 is not the tail: %q", d[:20])
	}
	if st, _ := os.Stat(path); st.Size() != 0 {
		t.Fatalf("original not emptied")
	}
}

// The Midi keeps logs only in /data/quasar/logs: a missing directory is neither an error nor log spam.
func TestRotatorMissingDir(t *testing.T) {
	rot := rotator{dir: filepath.Join(t.TempDir(), "missing"), max: 100}
	if n, err := rot.pass(); n != 0 || err != nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
