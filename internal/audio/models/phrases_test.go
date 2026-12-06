package models

import (
	"os"
	"path/filepath"
	"testing"
)

// The map of a contextual model uses the same words.txt format: the same word under different
// numbers (two sequences of one word) is allowed.
func TestReadContextWords(t *testing.T) {
	dir := t.TempDir()
	text := "# синтетический пример\nвключи 1\nдальше 2\nдальше 3\nтише 4\n"
	if err := os.WriteFile(filepath.Join(dir, ContextWordsFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadCommandWords(dir)
	if len(got) != 4 || got[1] != "включи" || got[2] != "дальше" || got[3] != "дальше" || got[4] != "тише" {
		t.Fatalf("words = %v", got)
	}
}

func TestReadCommandWords(t *testing.T) {
	dir := t.TempDir()
	if ReadCommandWords(dir) != nil {
		t.Fatal("without words.txt: nil")
	}
	text := "SIL 0\nдальше 1\nназад 2\nмусор\nстоп x\n\nгромче 10\n"
	if err := os.WriteFile(filepath.Join(dir, "words.txt"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ReadCommandWords(dir)
	if len(got) != 3 || got[1] != "дальше" || got[2] != "назад" || got[10] != "громче" {
		t.Fatalf("words = %v", got)
	}
}
