package models

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ReadCommandWords turns words.txt of the command model («дальше 1\nназад 2…») into
// phrase ID → word. The spotter's PhraseID returns the ID, the map turns it into
// the route word of the local remote. No file gives nil: degrade to a plain
// stop word.
func ReadCommandWords(dir string) map[int]string {
	b, err := os.ReadFile(filepath.Join(dir, "words.txt"))
	if err != nil {
		return nil
	}
	return ParseCommandWords(string(b))
}

// ParseCommandWords parses the contents of words.txt; the service SIL entry is skipped.
func ParseCommandWords(text string) map[int]string {
	out := map[int]string{}
	for _, ln := range strings.Split(text, "\n") {
		f := strings.Fields(ln)
		if len(f) != 2 || f[0] == "SIL" {
			continue
		}
		if id, err := strconv.Atoi(f[1]); err == nil {
			out[id] = f[0]
		}
	}
	return out
}

// CommandContexts are the contextual phoneme models from arc/wake_words in the order
// they are attached: audiod picks one based on what is playing now.
var CommandContexts = []string{"general", "music", "video", "navi", "stop"}

// ContextWordsFile maps phrase_id → word for a contextual model, in the model directory
// next to its flags.txt. The stock phoneme models have no words.txt: phrase_id is the number
// of the sequence in flags.txt (1-based), and the station owner writes down which word has which number
// from their own flags.txt (docs/alice-models.md, "Contextual
// commands"). The format is the same as words.txt of the command model («дальше 2»), so it is
// read by ReadCommandWords too. Without the file the contextual model is not attached.
const ContextWordsFile = "words.txt"
