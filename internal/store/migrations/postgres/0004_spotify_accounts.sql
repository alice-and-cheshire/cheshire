-- Schema v4: Spotify accounts (docs/spotify.md, "Several accounts"). An account is linked to a
-- person or to nobody; exactly one is the default (an unknown voice and a person without an
-- account of their own play on it). refresh_token is encrypted with the hub key, AAD
-- "spotify_accounts/<id>". The former single token (credentials['spotify.refresh_token']) is moved
-- into the "legacy" account by the hub itself when it opens the database (store.Open, spotify.go):
-- SQL cannot re-encrypt the value for its new location. device_name is the name of the account's
-- personal Spotify Connect device ("Cheshire · …"), set at the first link and never changed after:
-- the device is paired from the phone under it.

CREATE TABLE spotify_accounts (
    id              TEXT PRIMARY KEY,
    spotify_user_id TEXT NOT NULL DEFAULT '',
    display_name    TEXT NOT NULL DEFAULT '',
    device_name     TEXT NOT NULL DEFAULT '',
    person_id       TEXT REFERENCES people (id) ON DELETE SET NULL,
    is_default      INTEGER NOT NULL DEFAULT 0,
    refresh_token   TEXT NOT NULL,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
-- A person has at most one account; NULLs (nobody) do not conflict with each other.
CREATE UNIQUE INDEX spotify_accounts_person ON spotify_accounts (person_id);
-- At most one default account (at least one is the code's job).
CREATE UNIQUE INDEX spotify_accounts_default ON spotify_accounts (is_default) WHERE is_default = 1;
-- One Spotify account, one record; '' means not known yet (a migrated token before the first /me).
CREATE UNIQUE INDEX spotify_accounts_user ON spotify_accounts (spotify_user_id) WHERE spotify_user_id <> '';
