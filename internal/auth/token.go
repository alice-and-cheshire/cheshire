package auth

// token.go: random login values: session cookies, API tokens, the first start's setup token. Only
// the sha256 goes into the database: a leaked database does not let anyone in.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// APITokenPrefix starts the hub's API tokens: a config shows what the string is, and secret
// scanners can tell it apart.
const APITokenPrefix = "chs_"

// randomToken returns 32 random bytes in base64url without padding.
func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// NewAPIToken returns a new "chs_…" token.
func NewAPIToken() string { return APITokenPrefix + randomToken() }

// HashToken returns the sha256 of the value, hex: this is how tokens and sessions are stored.
func HashToken(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// BearerToken returns the value of an Authorization: Bearer … header; "" when absent.
func BearerToken(header string) string { return bearer(header) }

// bearer returns the value of an Authorization: Bearer … header; "" when absent.
func bearer(header string) string {
	scheme, value, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(value)
}

// newID returns a record id: 16 hex.
func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
