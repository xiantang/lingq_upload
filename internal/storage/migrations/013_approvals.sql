-- A candidate can be reviewed before this account has an imported catalog.
-- Keep the exact JSON text so the reviewer can recheck its SHA-256 digest.
CREATE TABLE approvals (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    account_id INTEGER NOT NULL CHECK (account_id > 0),
    candidate_id TEXT NOT NULL CHECK (length(trim(candidate_id)) > 0),
    revision TEXT NOT NULL CHECK (length(revision) = 64 AND revision NOT GLOB '*[^0-9a-f]*'),
    decision TEXT NOT NULL CHECK (decision IN ('approve', 'revoke')),
    reviewer TEXT NOT NULL CHECK (length(trim(reviewer)) > 0),
    reason TEXT NOT NULL CHECK (length(trim(reason)) > 0),
    recorded_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    snapshot TEXT NOT NULL CHECK (json_valid(snapshot) AND json_type(snapshot) = 'object')
) STRICT;

CREATE INDEX approvals_by_candidate ON approvals(account_id,candidate_id,id DESC);

CREATE TRIGGER approvals_no_update BEFORE UPDATE ON approvals
BEGIN
    SELECT raise(ABORT, 'approval history is append-only');
END;

CREATE TRIGGER approvals_no_delete BEFORE DELETE ON approvals
BEGIN
    SELECT raise(ABORT, 'approval history is append-only');
END;

-- INSERT OR REPLACE can bypass a DELETE trigger when recursive triggers are off.
CREATE TRIGGER approvals_no_replace BEFORE INSERT ON approvals
WHEN EXISTS (SELECT 1 FROM approvals WHERE id=NEW.id)
BEGIN
    SELECT raise(ABORT, 'approval history is append-only');
END;
