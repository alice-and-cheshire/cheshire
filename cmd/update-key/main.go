// update-key manages the station update keys: generating an ed25519 pair and signing
// a station bundle. The private key lives outside the repository (out/),
// the public one is built into cheshired (internal/station/update/pubkey.go,
// make device UPDATE_PUBKEY=…; without it the Makefile gets it through pub).
//
//	go run ./cmd/update-key keygen out/update-private.key
//	go run ./cmd/update-key pub out/update-private.key
//	go run ./cmd/update-key sign [-bind-version] out/update-private.key bundle.tar.gz VERSION > manifest.json
//
// -bind-version signs the version together with the hash (update.SignedMessage). Turn it on
// only when every station runs a cheshired that understands it: old ones reject such a signature.
// A station that has installed a bundle with such a signature no longer accepts the old kind.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/station/update"
)

func main() {
	if len(os.Args) < 3 {
		usage()
	}
	switch os.Args[1] {
	case "keygen":
		keygen(os.Args[2])
	case "pub":
		pub(os.Args[2])
	case "sign":
		args := os.Args[2:]
		bind := false
		if len(args) > 0 && args[0] == "-bind-version" {
			bind, args = true, args[1:]
		}
		if len(args) < 3 {
			usage()
		}
		sign(args[0], args[1], args[2], bind)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: update-key keygen <private.key> | update-key pub <private.key> | update-key sign [-bind-version] <private.key> <file> <version>")
	os.Exit(2)
}

func keygen(path string) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, priv, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("private key: %s (outside git, keep it safe)\npublic key (make device derives it from the private key itself; or UPDATE_PUBKEY=…): %s\n",
		path, hex.EncodeToString(pub))
}

// pub prints the hex public key of a private key: make device builds it in.
func pub(keyPath string) {
	key, err := readPrivate(keyPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(publicHex(key))
}

// publicHex is the public half of an ed25519 key in hex.
func publicHex(key ed25519.PrivateKey) string {
	return hex.EncodeToString(key.Public().(ed25519.PublicKey))
}

// readPrivate reads the private ed25519 key from a keygen file.
func readPrivate(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%s: not a private ed25519 key", path)
	}
	return ed25519.PrivateKey(raw), nil
}

// sign prints the bundle's manifest.json: version, sha256 and signature: ed25519 over
// the 32 bytes of sha256 (the first protocol version) or, with bind, over the version and sha256.
func sign(keyPath, file, version string, bind bool) {
	key, err := readPrivate(keyPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	m := manifest(key, data, version, bind)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(m)
}

// manifest holds the manifest.json fields; the hub reads version, sha256 and signature (64 bytes).
func manifest(key ed25519.PrivateKey, data []byte, version string, bind bool) map[string]string {
	sum := sha256.Sum256(data)
	msg := sum[:]
	if bind {
		msg = update.SignedMessage(version, sum[:])
	}
	return map[string]string{
		"version":   version,
		"sha256":    hex.EncodeToString(sum[:]),
		"signature": hex.EncodeToString(ed25519.Sign(key, msg)),
	}
}
