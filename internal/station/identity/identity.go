// Package identity is the station token on its disk. The owner puts it there (chctl provision), or
// the hub issues it: on pairing from the UI and on rotation the token arrives over the session stream, and cheshired
// writes it here so the next start logs in with it. The write is atomic and reaches the disk
// (internal/fsx): the speaker gets unplugged, and a file with half a token or an empty file would mean
// a speaker without a hub until it is paired again.
package identity

import (
	"errors"
	"os"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

// DefaultTokenPath is the token file on the speaker (S98cheshire passes the same path in -token-file).
const DefaultTokenPath = "/data/cheshire/identity/token"

// Load reads the token from the file, trimmed of spaces and newlines. No file means an empty token and
// no error: the station is not paired yet.
func Load(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Save writes the token to the file (0600) completely or not at all, with a trailing newline, as people write it by hand.
func Save(path, token string) error {
	if strings.TrimSpace(token) == "" {
		return errors.New("identity: empty token")
	}
	return fsx.WriteFileAtomic(path, []byte(strings.TrimSpace(token)+"\n"))
}
