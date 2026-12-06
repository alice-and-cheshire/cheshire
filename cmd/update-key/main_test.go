package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/station/update"
)

func TestManifestSignatures(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte("bundle")
	sum := sha256.Sum256(data)
	for _, bind := range []bool{false, true} {
		m := manifest(priv, data, "v3", bind)
		sig, err := hex.DecodeString(m["signature"])
		if err != nil || len(sig) != ed25519.SignatureSize {
			t.Fatalf("signature %q: the hub accepts only 64 bytes", m["signature"])
		}
		msg := sum[:]
		if bind {
			msg = update.SignedMessage("v3", sum[:])
		}
		if !ed25519.Verify(pub, msg, sig) || m["sha256"] != hex.EncodeToString(sum[:]) || m["version"] != "v3" {
			t.Fatalf("bind=%v: %v", bind, m)
		}
	}
}

// pub prints what make device builds in: the public half of the same key.
func TestPublicHex(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if publicHex(priv) != hex.EncodeToString(pub) {
		t.Fatal("wrong public key")
	}
	path := t.TempDir() + "/k"
	if err := os.WriteFile(path, priv, 0o600); err != nil {
		t.Fatal(err)
	}
	if k, err := readPrivate(path); err != nil || !k.Equal(priv) {
		t.Fatalf("readPrivate: %v", err)
	}
	if err := os.WriteFile(path, pub, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivate(path); err == nil {
		t.Fatal("a public key accepted as a private one")
	}
}
