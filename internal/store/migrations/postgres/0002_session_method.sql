-- Schema v2: how a browser session was opened. An OIDC session has an absolute limit
-- (auth.OIDCSessionMax): the provider's roles are checked only at login, and a role removed there
-- must close access. Existing rows get '' (treated as password: a sliding expiry).
ALTER TABLE sessions ADD COLUMN method TEXT NOT NULL DEFAULT '';
