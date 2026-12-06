package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// signedBundle is a bundle and a key; the test makes the signature.
func signedBundle(t *testing.T) (url string, sum []byte, priv ed25519.PrivateKey) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "cheshired", Mode: 0o755, Size: 1})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	_ = gz.Close()
	data := buf.Bytes()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	old := PublicKey
	PublicKey = pub
	t.Cleanup(func() { PublicKey = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	t.Cleanup(srv.Close)
	s := sha256.Sum256(data)
	return srv.URL, s[:], priv
}

func TestBoundSignatureAccepted(t *testing.T) {
	url, sum, priv := signedBundle(t)
	u := newTestUpdater(t, nil)
	if err := u.Apply(context.Background(), "v9", url, sum, ed25519.Sign(priv, SignedMessage("v9", sum))); err != nil {
		t.Fatal(err)
	}
	if !u.boundSeen() {
		t.Fatal("second-version marker not written")
	}
}

// A second-version signature is bound to the version: a different number is refused.
func TestBoundSignatureRejectsOtherVersion(t *testing.T) {
	url, sum, priv := signedBundle(t)
	u := newTestUpdater(t, nil)
	sig := ed25519.Sign(priv, SignedMessage("v1", sum))
	if err := u.Apply(context.Background(), "v9", url, sum, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("version replaced, yet accepted: %v", err)
	}
}

// Transition: the old signature is accepted until the speaker has installed a second-version bundle.
func TestLegacySignatureUntilBoundSeen(t *testing.T) {
	url, sum, priv := signedBundle(t)
	u := newTestUpdater(t, nil)
	if err := u.Apply(context.Background(), "v8", url, sum, ed25519.Sign(priv, sum)); err != nil {
		t.Fatalf("old signature during the transition: %v", err)
	}
	if u.boundSeen() {
		t.Fatal("old signature set the marker")
	}
	if err := u.Apply(context.Background(), "v9", url, sum, ed25519.Sign(priv, SignedMessage("v9", sum))); err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(context.Background(), "v10", url, sum, ed25519.Sign(priv, sum)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("old signature accepted after the second version: %v", err)
	}
}

func TestSignedMessageIsDomainSeparated(t *testing.T) {
	sum := make([]byte, 32)
	msg := SignedMessage("v1", sum)
	if len(msg) == len(sum) || !bytes.HasPrefix(msg, []byte(signatureDomain)) {
		t.Fatalf("message %q", msg)
	}
	if bytes.Equal(SignedMessage("v1", sum), SignedMessage("v12", sum[:31])) {
		t.Fatal("version and hash concatenate ambiguously")
	}
}

// A binary without an embedded key installs nothing and does not panic.
func TestNoPublicKeyRejectsEverything(t *testing.T) {
	url, sum, priv := signedBundle(t)
	PublicKey = nil
	u := newTestUpdater(t, nil)
	if err := u.Apply(context.Background(), "v9", url, sum, ed25519.Sign(priv, SignedMessage("v9", sum))); !errors.Is(err, ErrNoPublicKey) {
		t.Fatalf("accepted without a key: %v", err)
	}
	if parsePub("") != nil || parsePub("zz") != nil || parsePub("00") != nil {
		t.Fatal("broken key parsed")
	}
}

// A key embedded with -ldflags -X (make device) parses. Without one the test is skipped:
// go test -ldflags "-X github.com/alice-and-cheshire/cheshire/internal/station/update.publicKeyHex=<hex>" ./internal/station/update
func TestBuildTimeKey(t *testing.T) {
	if publicKeyHex == "" {
		t.Skip("no key embedded")
	}
	if !Configured() {
		t.Fatalf("key %q embedded, but it did not parse", publicKeyHex)
	}
}
