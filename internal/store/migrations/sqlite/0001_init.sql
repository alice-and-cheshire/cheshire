-- Schema v1 (docs/architecture.md §4.2). Times are BIGINT, Unix milliseconds; flags are INTEGER
-- 0/1; JSON and lists are TEXT; voice prints are BLOB (float32 little-endian). The same number and
-- the same tables are in migrations/postgres.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at BIGINT NOT NULL,
    updated_by TEXT NOT NULL DEFAULT ''
);

CREATE TABLE people (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    child        INTEGER NOT NULL DEFAULT 0,
    last_seen_at BIGINT,
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL
);

CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    password_hash TEXT,
    person_id     TEXT REFERENCES people (id) ON DELETE SET NULL,
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);

CREATE TABLE user_identities (
    issuer     TEXT NOT NULL,
    subject    TEXT NOT NULL,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email      TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    PRIMARY KEY (issuer, subject)
);
CREATE INDEX user_identities_user ON user_identities (user_id);

CREATE TABLE sessions (
    id_hash      TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   BIGINT NOT NULL,
    expires_at   BIGINT NOT NULL,
    last_seen_at BIGINT NOT NULL,
    user_agent   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    created_at   BIGINT NOT NULL,
    last_used_at BIGINT,
    expires_at   BIGINT
);
CREATE INDEX api_tokens_user ON api_tokens (user_id);

CREATE TABLE voiceprints (
    person_id  TEXT PRIMARY KEY REFERENCES people (id) ON DELETE CASCADE,
    model      TEXT NOT NULL DEFAULT '',
    samples    INTEGER NOT NULL,
    embedding  BLOB NOT NULL,
    updated_at BIGINT NOT NULL
);

-- A fact id ("f3") is unique only within one person: the model names it.
CREATE TABLE memory_facts (
    person_id  TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    id         TEXT NOT NULL,
    text       TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (person_id, id)
);

CREATE TABLE schedule_owners (
    device_id   TEXT NOT NULL,
    schedule_id TEXT NOT NULL,
    person_id   TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    kind        TEXT NOT NULL DEFAULT '',
    deadline    BIGINT NOT NULL,
    set_at      BIGINT NOT NULL,
    PRIMARY KEY (device_id, schedule_id)
);
CREATE INDEX schedule_owners_person ON schedule_owners (person_id);

CREATE TABLE stations (
    device_id  TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    room       TEXT NOT NULL DEFAULT '',
    token_hash TEXT NOT NULL,
    position   INTEGER NOT NULL,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE credentials (
    name       TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at BIGINT NOT NULL
);

CREATE TABLE mcp_servers (
    id         TEXT PRIMARY KEY,
    body       TEXT NOT NULL,
    position   INTEGER NOT NULL,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL
);
