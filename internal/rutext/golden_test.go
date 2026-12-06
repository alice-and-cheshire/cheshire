package rutext

// golden_test.go runs Normalize and SplitSentences over the string literals of the tests of packages where
// text is spoken aloud, captured before this code moved from internal/speech to internal/rutext
// (docs/architecture-review/plan.md, step 2): the move changes no answer. Changing the text
// rules changes this file too, deliberately:
//
//	go test ./internal/rutext -run TestGolden -update
//
// A line of the file is one case; no normalize means equal to in, no sentences means one sentence, in without
// surrounding spaces (an empty in, none).

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/alice-and-cheshire/cheshire/internal/golden"
)

// goldenDirs are where the inputs come from (relative to the module root).
var goldenDirs = []string{"internal/rutext", "internal/speech", "internal/agent",
	"internal/hub", "internal/providers", "tools/speech-eval"}

type goldenCase struct {
	In        string   `json:"in"`
	Normalize string   `json:"normalize,omitempty"`
	Sentences []string `json:"sentences,omitempty"`
}

// goldenOf is a case as written in the file: what matches the default is omitted.
func goldenOf(in string) goldenCase {
	c := goldenCase{In: in}
	if n := Normalize(in); n != in {
		c.Normalize = n
	}
	trivial := []string{strings.TrimSpace(in)}
	if trivial[0] == "" {
		trivial = nil
	}
	if s := SplitSentences(in); !slices.Equal(s, trivial) {
		c.Sentences = s
	}
	return c
}

func TestGolden(t *testing.T) {
	path := filepath.Join("testdata", "golden.jsonl")
	if golden.Update() {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		for _, in := range testLiterals(t, filepath.Join("..", "..")) {
			if err := enc.Encode(goldenOf(in)); err != nil {
				t.Fatal(err)
			}
		}
		golden.Write(t, path, b.Bytes())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range bytes.Lines(b) {
		var want goldenCase
		if err := json.Unmarshal(line, &want); err != nil {
			t.Fatalf("%s:%d: %v", path, n+1, err)
		}
		n++
		if got := goldenOf(want.In); got.Normalize != want.Normalize || !slices.Equal(got.Sentences, want.Sentences) {
			t.Errorf("%q:\n got %+v\nwant %+v", want.In, got, want)
		}
	}
	if n < 1000 {
		t.Fatalf("%s has only %d cases", path, n)
	}
}

// testLiterals are the string literals of *_test.go in goldenDirs that contain Cyrillic, deduplicated, sorted.
func testLiterals(t *testing.T, root string) []string {
	seen := map[string]bool{}
	for _, dir := range goldenDirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err == nil && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 400 &&
					strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0 {
					seen[s] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
