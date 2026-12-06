// pubkey.go: the public key that verifies updates. It is not in the source: everyone who
// builds cheshired trusts only their own key, not somebody else's from the public tree.
// The key is embedded at build time:
//
//	-ldflags "-X github.com/alice-and-cheshire/cheshire/internal/station/update.publicKeyHex=<hex>"
//
// make device takes it from UPDATE_PUBKEY, and without it derives it from out/update-private.key
// (make update-keygen). The private half lives outside the repository (out/ is in .gitignore;
// keep a backup). Changing the key means reinstalling every speaker with the new binary:
// a speaker built with one key will not install a bundle signed with another.
package update

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
)

// publicKeyHex is the 64 hex characters of the ed25519 key, set with -ldflags -X. Empty means updates
// are not configured: the speaker works but installs no bundle.
var publicKeyHex string

// PublicKey is the key from publicKeyHex; the signature in UpdateAvailable is made over the 32 bytes
// of the bundle's sha256 (first version, proto: "ed25519 over sha256") or over
// SignedMessage(version, sha256) (second version, signature.go). nil means the key is not set or did not
// parse: then ErrNoPublicKey.
var PublicKey = parsePub(publicKeyHex)

// ErrNoPublicKey: the binary was built without a verification key (or with a broken one): self-update is not
// configured, and no signature is accepted.
var ErrNoPublicKey = errors.New("update: no verification key embedded at build time (make device UPDATE_PUBKEY=…), self-update is off")

// parsePub returns nil instead of panicking: a mistake in -ldflags must not crash the speaker at start;
// it is enough that updates are not installed and the log says so.
func parsePub(hexKey string) ed25519.PublicKey {
	raw, err := hex.DecodeString(hexKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(raw)
}

// Configured reports whether the binary has an update verification key.
func Configured() bool { return len(PublicKey) == ed25519.PublicKeySize }
