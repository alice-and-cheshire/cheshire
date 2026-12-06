package auth_test

import (
	"context"
	"net/netip"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
)

// Refusals of token login and password change: a foreign prefix, an unknown token, a wrong current
// password, a weak new one; with login off a token is not needed; the service settings show outside.
func TestRefusals(t *testing.T) {
	st := storetest.SQLite(t)
	ctx := context.Background()
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	e := newEnv(t, st, auth.Config{Mode: auth.ModeRequired, TrustedProxies: proxies})
	if e.svc.Mode() != auth.ModeRequired || len(e.svc.TrustedProxies()) != 1 {
		t.Fatal(e.svc.Mode(), e.svc.TrustedProxies())
	}
	if err := e.svc.Bootstrap(ctx, "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", "Bearer x", "not-a-token", auth.APITokenPrefix + "unknown"} {
		if _, err := e.svc.TokenUser(ctx, tok); err == nil {
			t.Fatalf("token %q lets in", tok)
		}
	}
	if auth.BearerToken("Bearer  chs_x ") != "chs_x" || auth.BearerToken("Basic x") != "" {
		t.Fatal("BearerToken")
	}
	adm := e.login("admin", "correct horse")
	if w := e.do("POST", "/ui/api/auth/password", `{"current":"wrong one","new":"brand new pass"}`, adm); w.Code != 403 {
		t.Fatalf("wrong current password: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/auth/password", `{"current":"correct horse","new":"short"}`, adm); w.Code != 400 {
		t.Fatalf("weak password: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/auth/tokens/create", `{"name":"","days":0}`, adm); w.Code != 400 {
		t.Fatalf("token without a name: %d", w.Code)
	}
	if w := e.do("POST", "/ui/api/auth/tokens/delete", `{"id":"nope"}`, adm); w.Code == 200 {
		t.Fatalf("deleting someone else's token: %d", w.Code)
	}

	open := newEnv(t, st, auth.Config{Mode: auth.ModeOff})
	if u, err := open.svc.TokenUser(ctx, ""); err != nil || !u.Open || u.Role != auth.RoleAdmin {
		t.Fatal(u, err)
	}
	if w := open.do("POST", "/ui/api/auth/password", `{"current":"","new":"brand new pass"}`, nil); w.Code != 409 {
		t.Fatalf("password while login is off: %d", w.Code)
	}
}
