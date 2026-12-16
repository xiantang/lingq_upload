-- Identity is independent of spelling, ranking and mutable provider metadata.
-- Descriptive data lives with the observation that supplied it.
CREATE TABLE discovery_works (
    work_id TEXT PRIMARY KEY,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL CHECK (last_seen_at >= first_seen_at)
) STRICT;

CREATE TABLE discovery_editions (
    edition_id TEXT PRIMARY KEY,
    work_id TEXT NOT NULL REFERENCES discovery_works,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL CHECK (last_seen_at >= first_seen_at),
    UNIQUE (work_id, edition_id)
) STRICT;

CREATE TABLE discovery_recordings (
    recording_id TEXT PRIMARY KEY,
    work_id TEXT NOT NULL REFERENCES discovery_works,
    first_seen_at TEXT NOT NULL,
    last_seen_at TEXT NOT NULL CHECK (last_seen_at >= first_seen_at),
    UNIQUE (work_id, recording_id)
) STRICT;

-- One immutable snapshot captures exactly the evidence available at retrieval.
-- Never fill missing permissions from a different recording or older snapshot.
CREATE TABLE discovery_history (
    snapshot_id INTEGER PRIMARY KEY CHECK (snapshot_id > 0),
    candidate_id TEXT NOT NULL,
    retrieved_at TEXT NOT NULL,
    enriched_at TEXT NOT NULL DEFAULT '' CHECK (enriched_at = '' OR enriched_at >= retrieved_at),
    entry TEXT NOT NULL CHECK (json_valid(entry) AND entry ->> '$.metadata.candidate.id' IS candidate_id),
    -- A saved Top 100 page carries several windows with one retrieval time.
    window_key INTEGER GENERATED ALWAYS AS (coalesce(entry ->> '$.window_days', 0)) STORED NOT NULL,
    source TEXT GENERATED ALWAYS AS (entry ->> '$.source') STORED NOT NULL,
    work_id TEXT GENERATED ALWAYS AS (entry ->> '$.work_id') STORED NOT NULL,
    edition_id TEXT GENERATED ALWAYS AS (entry ->> '$.edition_id') STORED,
    recording_id TEXT GENERATED ALWAYS AS (entry ->> '$.recording_id') STORED,
    UNIQUE (candidate_id, retrieved_at, window_key, enriched_at),
    CHECK (edition_id IS NOT NULL OR recording_id IS NOT NULL),
    FOREIGN KEY (work_id, edition_id) REFERENCES discovery_editions(work_id, edition_id),
    FOREIGN KEY (work_id, recording_id) REFERENCES discovery_recordings(work_id, recording_id)
) STRICT;

CREATE INDEX discovery_by_source ON discovery_history(source, candidate_id, retrieved_at);

-- Insert parents in the same statement as the observation. A preexisting
-- edition or recording cannot silently move to a new work (composite FK).
CREATE TRIGGER discovery_identify AFTER INSERT ON discovery_history
BEGIN
    INSERT INTO discovery_works VALUES (NEW.work_id, NEW.retrieved_at, NEW.retrieved_at)
    ON CONFLICT (work_id) DO UPDATE SET
        first_seen_at = min(first_seen_at, excluded.first_seen_at),
        last_seen_at = max(last_seen_at, excluded.last_seen_at);

    INSERT INTO discovery_editions
    SELECT NEW.edition_id, NEW.work_id, NEW.retrieved_at, NEW.retrieved_at WHERE NEW.edition_id IS NOT NULL
    ON CONFLICT (edition_id) DO UPDATE SET
        first_seen_at = min(first_seen_at, excluded.first_seen_at),
        last_seen_at = max(last_seen_at, excluded.last_seen_at);

    INSERT INTO discovery_recordings
    SELECT NEW.recording_id, NEW.work_id, NEW.retrieved_at, NEW.retrieved_at WHERE NEW.recording_id IS NOT NULL
    ON CONFLICT (recording_id) DO UPDATE SET
        first_seen_at = min(first_seen_at, excluded.first_seen_at),
        last_seen_at = max(last_seen_at, excluded.last_seen_at);
END;

CREATE TRIGGER discovery_guard BEFORE INSERT ON discovery_history
BEGIN
    -- Identical retries do not refresh timestamps. A conflicting replay
    -- fails even with INSERT OR REPLACE or with duplicates inside a batch.
    SELECT CASE WHEN entry = NEW.entry THEN raise(IGNORE)
                ELSE raise(ABORT, 'conflicting discovery snapshot') END
    FROM discovery_history WHERE candidate_id = NEW.candidate_id AND retrieved_at = NEW.retrieved_at
        AND window_key = NEW.window_key AND enriched_at = NEW.enriched_at;
    -- Later catalog lookups may enrich a saved chart but cannot rewrite
    -- its measurements. Use IS NOT to distinguish missing counts from zero.
    SELECT raise(ABORT, 'discovery measurement conflict') FROM discovery_history
    WHERE candidate_id = NEW.candidate_id AND retrieved_at = NEW.retrieved_at AND window_key = NEW.window_key
      AND (entry ->> '$.rank' IS NOT NEW.entry ->> '$.rank'
        OR entry ->> '$.downloads' IS NOT NEW.entry ->> '$.downloads'
        OR entry -> '$.metadata.candidate.popularity' IS NOT NEW.entry -> '$.metadata.candidate.popularity');
    SELECT raise(ABORT, 'discovery history is append-only') FROM discovery_history
    WHERE snapshot_id = NEW.snapshot_id;
    SELECT raise(ABORT, 'candidate identity conflict') FROM discovery_history
    WHERE candidate_id = NEW.candidate_id AND
          (source <> NEW.source OR work_id <> NEW.work_id OR
           edition_id IS NOT NEW.edition_id OR recording_id IS NOT NEW.recording_id);
END;

CREATE TRIGGER discovery_no_update BEFORE UPDATE ON discovery_history
BEGIN
    SELECT raise(ABORT, 'discovery history is append-only');
END;

CREATE TRIGGER discovery_no_delete BEFORE DELETE ON discovery_history
BEGIN
    SELECT raise(ABORT, 'discovery history is append-only');
END;

-- Views expose the original observations without duplicating or merging them.
CREATE VIEW discovery_metrics AS
SELECT h.snapshot_id, h.candidate_id, h.retrieved_at, m.value ->> '$.source' AS source,
       m.value ->> '$.metric' AS metric, m.value ->> '$.observed_on' AS observed_on,
       m.value ->> '$.window_days' AS window_days, m.value ->> '$.value' AS value
FROM discovery_history h, json_each(h.entry, '$.metadata.candidate.popularity') m
WHERE h.enriched_at = (SELECT max(enriched_at) FROM discovery_history
    WHERE candidate_id = h.candidate_id AND retrieved_at = h.retrieved_at AND window_key = h.window_key);

CREATE VIEW discovery_rights AS
SELECT h.snapshot_id, h.candidate_id, h.retrieved_at, a.value ->> '$.kind' AS kind, a.value AS asset
FROM discovery_history h, json_each(h.entry, '$.metadata.candidate.assets') a;
