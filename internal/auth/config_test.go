package auth_test

import (
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

func TestOIDCFrom(t *testing.T) {
	if cfg, err := auth.OIDCFrom(settings.Map{}); cfg != nil || err != nil {
		t.Fatal(cfg, err)
	}
	if _, err := auth.OIDCFrom(settings.Map{"OIDC_ISSUER": "https://idp.example.lan/realms/home"}); err == nil ||
		!strings.Contains(err.Error(), "OIDC_CLIENT_ID") || !strings.Contains(err.Error(), "CHESHIRE_PUBLIC_URL") {
		t.Fatal(err)
	}
	cfg, err := auth.OIDCFrom(settings.Map{"OIDC_ISSUER": "https://idp.example.lan/realms/home", "OIDC_CLIENT_ID": "cheshire",
		"CHESHIRE_PUBLIC_URL": "https://hub.example.lan/", "OIDC_ROLES_CLAIM": "realm_access.roles", "OIDC_ADMIN_ROLE": "cheshire-admin"})
	if err != nil || cfg.RedirectURL != "https://hub.example.lan/auth/oidc/callback" || len(cfg.Scopes) != 3 {
		t.Fatal(cfg, err)
	}
}

// Mode, break-glass password, proxies and OIDC: the error names the key.
func TestConfigFrom(t *testing.T) {
	oidc := settings.Map{"OIDC_ISSUER": "https://idp.example.lan/realms/home", "OIDC_CLIENT_ID": "cheshire",
		"CHESHIRE_PUBLIC_URL": "https://hub.example.lan", "OIDC_ROLES_CLAIM": "realm_access.roles", "OIDC_ADMIN_ROLE": "cheshire-admin"}
	cfg, err := auth.ConfigFrom(settings.Bootstrap{Auth: "required", PasswordLogin: "true", TrustedProxies: "192.0.2.7"}, oidc, nil)
	if err != nil || !cfg.PasswordLogin || cfg.OIDC == nil || len(cfg.TrustedProxies) != 1 || cfg.Mode != auth.ModeRequired {
		t.Fatalf("%+v %v", cfg, err)
	}
	if cfg, err := auth.ConfigFrom(settings.Bootstrap{Auth: "off"}, settings.Map{}, nil); err != nil || cfg.PasswordLogin || cfg.OIDC != nil {
		t.Fatalf("%+v %v", cfg, err)
	}
	for key, boot := range map[string]settings.Bootstrap{
		"CHESHIRE_AUTH":            {Auth: "maybe"},
		"CHESHIRE_PASSWORD_LOGIN":  {Auth: "required", PasswordLogin: "sometimes"},
		"CHESHIRE_TRUSTED_PROXIES": {Auth: "required", TrustedProxies: "proxy.example.lan"},
	} {
		if _, err := auth.ConfigFrom(boot, settings.Map{}, nil); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", key, err)
		}
	}
	if _, err := auth.ConfigFrom(settings.Bootstrap{Auth: "required"}, settings.Map{"OIDC_ISSUER": "https://idp.example.lan"}, nil); err == nil {
		t.Error("incomplete OIDC")
	}
}
