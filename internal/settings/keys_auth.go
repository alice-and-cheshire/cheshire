package settings

// keys_auth.go: login to the hub UI (docs/architecture.md §4.6, §4.7). The login mode, the first
// administrator and the emergency password login come only from the environment (Bootstrap): they
// cannot be switched off or replaced from the UI itself. OIDC is configured in the UI too.

func init() {
	Register(
		Key{Name: "CHESHIRE_AUTH", Group: GroupAuth, Bootstrap: true, Type: TypeEnum, Default: "required",
			Options: []string{"required", "off"},
			Doc:     "Web UI login: required, or off for a trusted network (everyone who reaches the port is an admin)."},
		Key{Name: "CHESHIRE_ADMIN_USER", Group: GroupAuth, Bootstrap: true,
			Doc: "First admin created at start when there are no users yet (only while password login is on)."},
		Key{Name: "CHESHIRE_ADMIN_PASSWORD", Group: GroupAuth, Bootstrap: true, Secret: true,
			Doc: "Password of the first admin (at least 8 characters)."},
		Key{Name: "CHESHIRE_PASSWORD_LOGIN", Group: GroupAuth, Bootstrap: true, Type: TypeBool, Default: "false",
			Doc: "Break-glass: keep password login (and the first-run setup token) on while OIDC is configured; without OIDC password login is always on."},
		Key{Name: "CHESHIRE_TRUSTED_PROXIES", Group: GroupAuth, Bootstrap: true,
			Doc: "Comma-separated addresses or CIDRs of reverse proxies whose X-Forwarded-For is trusted for the login attempt limit; empty trusts none."},
		Key{Name: "CHESHIRE_PUBLIC_URL", Group: GroupAuth, Type: TypeURL,
			Doc: "Public base URL of the hub; the OIDC redirect URI is this plus /auth/oidc/callback, the Spotify one plus /spotify/callback."},
		Key{Name: "OIDC_ISSUER", Group: GroupAuth, Type: TypeURL,
			Doc: "OpenID Connect issuer URL (discovery); empty turns OIDC login off."},
		Key{Name: "OIDC_CLIENT_ID", Group: GroupAuth, Doc: "OIDC client id of the hub."},
		Key{Name: "OIDC_CLIENT_SECRET", Group: GroupAuth, Secret: true, Doc: "OIDC client secret of the hub."},
		Key{Name: "OIDC_SCOPES", Group: GroupAuth, Default: "openid profile email",
			Doc: "Space-separated scopes requested at login."},
		Key{Name: "OIDC_ROLES_CLAIM", Group: GroupAuth,
			Doc: "Dot path of the roles list in the ID or access token, e.g. realm_access.roles for Keycloak."},
		Key{Name: "OIDC_ADMIN_ROLE", Group: GroupAuth, Doc: "Provider role that makes a user an admin of the hub."},
		Key{Name: "OIDC_MEMBER_ROLE", Group: GroupAuth, Doc: "Provider role that makes a user a member of the hub."},
	)
}
