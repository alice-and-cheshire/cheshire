-- Schema v5: problem reports (docs/operations.md, "Problem reports"). A report is what a person
-- complained about by voice or an admin from a turn page, built into a GitHub issue. Only the
-- scrubbed text is kept: complaint, title and body have passed internal/redact, never the raw
-- words. status: draft (waits for an admin), sent, failed (delivery failed, can be retried),
-- discarded. station is the station's name for the admin's list; source is voice | ui; turn_id is
-- the turn the report was made from, if any.

CREATE TABLE reports (
    id          TEXT PRIMARY KEY,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL,
    station     TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL DEFAULT '',
    turn_id     TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL,
    complaint   TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    body        TEXT NOT NULL DEFAULT '',
    issue_url   TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX reports_created ON reports (created_at);
