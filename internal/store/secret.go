package store

// secret.go: secrets in the database (docs/architecture.md §4.4): AES-256-GCM from the standard
// library, the value is "enc:v1:" + base64(nonce ‖ ciphertext). The key is CHESHIRE_SECRET_KEY
// (base64 of 32 bytes) or the file CHESHIRE_DATA_DIR/secret.key, which the hub creates itself (0600).
//
// The ciphertext is bound to its location (AAD "settings/HASS_TOKEN", "credentials/…"): a value
// moved to another database row does not decrypt. A value that does not decrypt (the key was lost
// or changed) reads as "not set": the environment still works, and the hub names such keys in the
// log once, without values.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	secretPrefix = "enc:v1:"
	// KeyFile is the name of the key file in the data directory.
	KeyFile = "secret.key"
)

// ErrUndecryptable: the value is encrypted with another key or corrupted.
var ErrUndecryptable = errors.New("store: secret does not decrypt with this key")

// SecretBox encrypts secrets with the hub key.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox requires a key of exactly 32 bytes.
func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("store: secret key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// Seal encrypts plain for the location where.
func (b *SecretBox) Seal(where, plain string) (string, error) {
	if b == nil {
		return "", errors.New("store: no secret key: cannot store a secret")
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := b.aead.Seal(nonce, nonce, []byte(plain), []byte(where))
	return secretPrefix + base64.StdEncoding.EncodeToString(out), nil
}

// Open decrypts the value of the location where.
func (b *SecretBox) Open(where, sealed string) (string, error) {
	raw, ok := strings.CutPrefix(sealed, secretPrefix)
	if !ok || b == nil {
		return "", ErrUndecryptable
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(data) < b.aead.NonceSize() {
		return "", ErrUndecryptable
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, data[:n], data[n:], []byte(where))
	if err != nil {
		return "", ErrUndecryptable
	}
	return string(plain), nil
}

// IsSealed reports whether the value looks encrypted.
func IsSealed(v string) bool { return strings.HasPrefix(v, secretPrefix) }

// LoadKey returns the secret key: CHESHIRE_SECRET_KEY (envKey) or the file dataDir/secret.key,
// created if missing. With Postgres the file will not do (the data directory there may not survive
// a restart, and all secrets would be lost silently), so without envKey it is an error. created
// says the file was created now.
func LoadKey(envKey, dataDir string, d Dialect) (key []byte, created bool, err error) {
	if envKey = strings.TrimSpace(envKey); envKey != "" {
		key, err := decodeKey(envKey)
		if err != nil {
			return nil, false, fmt.Errorf("CHESHIRE_SECRET_KEY: %w", err)
		}
		return key, false, nil
	}
	if d == Postgres {
		return nil, false, errors.New("CHESHIRE_SECRET_KEY is required with a Postgres database " +
			"(generate one with: openssl rand -base64 32)")
	}
	path := filepath.Join(dataDir, KeyFile)
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		key, err := decodeKey(strings.TrimSpace(string(data)))
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		return key, false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return nil, false, fmt.Errorf("secret key: %w", err)
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, false, fmt.Errorf("secret key: %w", err)
	}
	// O_EXCL: two processes do not overwrite each other's key.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("secret key: %w", err)
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, false, fmt.Errorf("secret key: %w", err)
	}
	return key, true, nil
}

// decodeKey decodes base64 (standard or URL alphabet, with or without padding) of exactly 32 bytes.
func decodeKey(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(s); err == nil {
			if len(key) != 32 {
				return nil, fmt.Errorf("want base64 of 32 bytes, got %d bytes", len(key))
			}
			return key, nil
		}
	}
	return nil, errors.New("not base64")
}

// seal and open handle the secret of location where with the storage key.
func (c *Conn) seal(where, plain string) (string, error) { return c.box.Seal(where, plain) }

func (c *Conn) open(where, sealed string) (string, error) { return c.box.Open(where, sealed) }
