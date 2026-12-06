-- Schema v3: the turn log (internal/turnlog, docs/ui-api.md). The body is the turnlog.Turn JSON as
-- is (also the body of the turn's OTLP record); the columns next to it are what the UI searches and
-- sorts by. at is in Unix NANOseconds, not milliseconds like the rest of the schema's times: the
-- turn list cursor is the last row's at in full precision, compared strictly. search is the text
-- and the answer in lower case (Go strings.ToLower): SQLite's LOWER does not lower Cyrillic.
-- Private turns are stored already without text («[личное]», "[private]"), as in the log.
-- Retention is CHESHIRE_TURN_RETENTION.

CREATE TABLE turns (
    id         TEXT PRIMARY KEY,
    at         BIGINT NOT NULL,
    device_id  TEXT NOT NULL DEFAULT '',
    station    TEXT NOT NULL DEFAULT '',
    route      TEXT NOT NULL DEFAULT '',
    outcome    TEXT NOT NULL DEFAULT '',
    speaker_id TEXT NOT NULL DEFAULT '',
    speaker    TEXT NOT NULL DEFAULT '',
    private    INTEGER NOT NULL DEFAULT 0,
    search     TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL
);
CREATE INDEX turns_at ON turns (at);
CREATE INDEX turns_device_at ON turns (device_id, at);
CREATE INDEX turns_route_at ON turns (route, at);
CREATE INDEX turns_speaker_at ON turns (speaker_id, at);
