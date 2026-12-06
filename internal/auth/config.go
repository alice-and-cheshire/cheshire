package auth

// config.go: login settings from the hub settings (docs/architecture.md §4.7): the mode, the
// break-glass password and trusted proxies come only from the environment (settings.Bootstrap),
// OIDC from the environment over the database (it is edited in the UI too). The same as
// hass.ConfigFrom and agent.ConfigFrom: main only passes the source.

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/netx"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// CheckMode checks that CHESHIRE_AUTH is understood: required or off. main calls it before opening the database.
func CheckMode(mode string) error {
	if mode != ModeRequired && mode != ModeOff {
		return fmt.Errorf("CHESHIRE_AUTH=%q: want required or off", mode)
	}
	return nil
}

// ConfigFrom returns the login Config; an error names the key.
func ConfigFrom(boot settings.Bootstrap, src settings.Source, log *slog.Logger) (Config, error) {
	if err := CheckMode(boot.Auth); err != nil {
		return Config{}, err
	}
	password, err := settings.Bool(settings.Map{"CHESHIRE_PASSWORD_LOGIN": boot.PasswordLogin}, "CHESHIRE_PASSWORD_LOGIN", false)
	if err != nil {
		return Config{}, err
	}
	proxies, err := netx.ParseTrustedProxies(boot.TrustedProxies)
	if err != nil {
		return Config{}, err
	}
	oidc, err := OIDCFrom(src)
	if err != nil {
		return Config{}, err
	}
	return Config{Mode: boot.Auth, OIDC: oidc, PasswordLogin: password, TrustedProxies: proxies, Log: log}, nil
}

// OIDCFrom returns login through a provider if OIDC_ISSUER is set; nil if not.
func OIDCFrom(src settings.Source) (*OIDCConfig, error) {
	issuer := settings.String(src, "OIDC_ISSUER", "")
	if issuer == "" {
		return nil, nil
	}
	cfg := &OIDCConfig{
		Issuer:       issuer,
		ClientID:     settings.String(src, "OIDC_CLIENT_ID", ""),
		ClientSecret: settings.Raw(src, "OIDC_CLIENT_SECRET"),
		Scopes:       strings.Fields(settings.String(src, "OIDC_SCOPES", "openid profile email")),
		RolesClaim:   settings.String(src, "OIDC_ROLES_CLAIM", ""),
		AdminRole:    settings.String(src, "OIDC_ADMIN_ROLE", ""),
		MemberRole:   settings.String(src, "OIDC_MEMBER_ROLE", ""),
	}
	public := strings.TrimRight(settings.String(src, "CHESHIRE_PUBLIC_URL", ""), "/")
	var errs []error
	if cfg.ClientID == "" {
		errs = append(errs, errors.New("OIDC_CLIENT_ID: required when OIDC_ISSUER is set"))
	}
	if public == "" {
		errs = append(errs, errors.New("CHESHIRE_PUBLIC_URL: required when OIDC_ISSUER is set (redirect URI base)"))
	}
	if cfg.AdminRole == "" && cfg.MemberRole == "" || cfg.RolesClaim == "" {
		errs = append(errs, errors.New("OIDC_ROLES_CLAIM and OIDC_ADMIN_ROLE or OIDC_MEMBER_ROLE: required when OIDC_ISSUER is set"))
	}
	cfg.RedirectURL = public + "/auth/oidc/callback"
	return cfg, errors.Join(errs...)
}
