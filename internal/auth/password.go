package auth

// password.go: passwords. argon2id (m=19 MiB, t=2, p=1, the OWASP recommendation), a 16-byte salt,
// a PHC format string: $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>. The parameters are read from
// the string, so they can be raised later and old hashes keep verifying.

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	argonMemory  = 19 * 1024 // KiB
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
	argonSaltLen = 16

	// MinPasswordLen: a shorter password is not accepted.
	MinPasswordLen = 8
	// maxPasswordLen: anything longer is not a password but an attempt to hog the CPU.
	maxPasswordLen = 1024
)

// ErrWeakPassword: the password is shorter than MinPasswordLen. Shown verbatim in the web UI, so
// it is Russian ("password shorter than %d characters"), like "пароль слишком длинный" ("password
// too long") below.
var ErrWeakPassword = fmt.Errorf("пароль короче %d знаков", MinPasswordLen)

// CheckPasswordPolicy reports whether the password can be saved.
func CheckPasswordPolicy(pw string) error {
	switch n := utf8.RuneCountInString(pw); {
	case n < MinPasswordLen:
		return ErrWeakPassword
	case len(pw) > maxPasswordLen:
		return errors.New("пароль слишком длинный")
	}
	return nil
}

// HashPassword returns the argon2id hash of the password in PHC format.
func HashPassword(pw string) (string, error) {
	if len(pw) > maxPasswordLen {
		return "", errors.New("пароль слишком длинный")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// dummyHash is the hash a non-existent user's password is compared with: the answer to a wrong
// name takes as long as the answer to a wrong password.
var dummyHash = func() string {
	h, err := HashPassword("cheshire-dummy-password")
	if err != nil {
		panic(err)
	}
	return h
}()

// CheckPassword reports whether the password matches the hash. An empty or foreign hash format is false.
func CheckPassword(hash, pw string) bool {
	if len(pw) > maxPasswordLen {
		return false
	}
	parts := strings.Split(hash, "$")
	// "", "argon2id", "v=19", "m=…,t=…,p=…", salt, hash
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 || m > 1<<20 || t > 16 {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err1 := b64.DecodeString(parts[4])
	want, err2 := b64.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 || len(want) > 128 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
