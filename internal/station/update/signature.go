// signature.go: what is signed. The first protocol version signed only the 32 bytes
// of the bundle's sha256: the version in UpdateAvailable was not protected, and whoever replaced
// the manifest (MinIO, the hub) could pass an old signed bundle off as a new version: the speaker
// would record a wrong number, and the hub would stop offering the real update.
//
// The second version signs the version together with the hash (SignedMessage). The signature field and
// its length (64 bytes) do not change, so the hub forwards the manifest as before. Transition:
//  1. this version of cheshired accepts both signatures;
//  2. once all speakers run it, manifests are signed with -bind-version (cmd/update-key);
//  3. a speaker that once installed a bundle with a second-version signature remembers that
//     (.sig-v2 in BinDir) and no longer accepts the old signature: it can no longer be rolled back to a
//     first-version manifest.
package update

import (
	"crypto/ed25519"
	"errors"
	"os"
)

// signatureDomain is the prefix of the second-version message. The first-version message is exactly
// 32 bytes, the second is longer: a signature of one never passes for a signature of the other.
const signatureDomain = "cheshire-update-v2\x00"

// boundMarker means the speaker has already installed a bundle with a second-version signature.
const boundMarker = ".sig-v2"

// SignedMessage is what the second version signs: domain, version, zero byte, sha256.
func SignedMessage(version string, sum []byte) []byte {
	msg := make([]byte, 0, len(signatureDomain)+len(version)+1+len(sum))
	msg = append(msg, signatureDomain...)
	msg = append(msg, version...)
	msg = append(msg, 0)
	return append(msg, sum...)
}

// verifySignature: bound means a second-version signature (the version is protected). A first-version
// signature is accepted until the speaker has seen a second-version one.
func (u *Updater) verifySignature(version string, sum, sig []byte) (bound bool, err error) {
	if !Configured() {
		// ed25519.Verify panics on a key of the wrong length.
		return false, ErrNoPublicKey
	}
	if ed25519.Verify(PublicKey, SignedMessage(version, sum), sig) {
		return true, nil
	}
	if ed25519.Verify(PublicKey, sum, sig) {
		if u.boundSeen() {
			return false, ErrBadSignature
		}
		return false, nil
	}
	return false, ErrBadSignature
}

func (u *Updater) boundSeen() bool {
	_, err := os.Stat(u.path(boundMarker))
	return err == nil
}

func (u *Updater) markBound() error {
	err := os.WriteFile(u.path(boundMarker), nil, 0o644)
	if errors.Is(err, os.ErrNotExist) {
		return nil // no directory yet: no bundle was ever installed
	}
	return err
}
