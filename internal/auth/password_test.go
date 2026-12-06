package auth

import (
	"strings"
	"testing"
)

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatal(h, err)
	}
	if !CheckPassword(h, "correct horse") || CheckPassword(h, "correct horsE") || CheckPassword(h, "") {
		t.Fatal("password check")
	}
	h2, _ := HashPassword("correct horse")
	if h == h2 {
		t.Fatal("salt is not random")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=999999999,t=2,p=1$c2FsdA$aGFzaA"} {
		if CheckPassword(bad, "x") {
			t.Fatalf("hash %q accepted", bad)
		}
	}
	if err := CheckPasswordPolicy("short"); err == nil {
		t.Fatal("short password")
	}
	if err := CheckPasswordPolicy("long enough"); err != nil {
		t.Fatal(err)
	}
}

func TestTokens(t *testing.T) {
	a, b := NewAPIToken(), NewAPIToken()
	if !strings.HasPrefix(a, APITokenPrefix) || len(a) != len(APITokenPrefix)+43 || a == b {
		t.Fatal(a, b)
	}
	if HashToken(a) == HashToken(b) || len(HashToken(a)) != 64 {
		t.Fatal("hash")
	}
	if bearer("Bearer  chs_x ") != "chs_x" || bearer("Basic x") != "" || bearer("") != "" {
		t.Fatal("bearer")
	}
}
