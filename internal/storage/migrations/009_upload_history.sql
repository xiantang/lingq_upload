ALTER TABLE course_observations ADD COLUMN author TEXT;
ALTER TABLE course_observations ADD COLUMN source TEXT;

-- Keep title inferences separate from actual catalog fields so recorded
-- upload metadata can take precedence over a legacy naming convention.
-- Only infer an author when exactly two components precede the provider suffix.
CREATE VIEW library_metadata AS
WITH inputs AS (
    SELECT account_id, run_id, course_id, nullif(trim(author), '') AS author,
           nullif(trim(source), '') AS source,
           lower(replace(trim(title), '’', '''')) AS name,
           CASE WHEN trim(title) LIKE '% - English-e-reader'
                THEN substr(trim(title), 1, length(trim(title))-length(' - English-e-reader'))
           END AS book
    FROM course_observations
)
SELECT account_id, run_id, course_id, author, source,
       CASE WHEN instr(book,' - ') > 1 AND instr(substr(book,instr(book,' - ')+3),' - ')=0
            THEN nullif(trim(substr(book,instr(book,' - ')+3)),'') END AS inferred_author,
       CASE
           WHEN name LIKE '%english-e-reader%' THEN 'English-e-reader'
           WHEN name LIKE 'luke''s english podcast%' THEN 'Luke''s English Podcast'
           WHEN name LIKE 'reallife english%' THEN 'RealLife English'
           WHEN name LIKE 'english like a native%' THEN 'English Like A Native'
       END AS inferred_source
FROM inputs;

-- Remote IDs may not exist yet, including on timeouts after a remote write.
-- No FK to catalog records: an attempt can precede the first snapshot.
CREATE TABLE upload_attempts (
    account_id INTEGER NOT NULL CHECK (account_id > 0),
    attempt_id TEXT NOT NULL CHECK (length(trim(attempt_id)) > 0),
    language TEXT NOT NULL CHECK (length(trim(language)) > 0),
    course_id INTEGER CHECK (course_id > 0),
    title TEXT NOT NULL,
    author TEXT,
    source TEXT,
    visibility TEXT NOT NULL CHECK (visibility IN ('private','shared','pending','external','unknown')),
    started_at TEXT NOT NULL CHECK (julianday(started_at) IS NOT NULL),
    finished_at TEXT CHECK (finished_at IS NULL OR julianday(finished_at) IS NOT NULL),
    outcome TEXT NOT NULL CHECK (outcome IN ('running','succeeded','failed','uncertain')),
    lesson_ids TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(lesson_ids) AND json_type(lesson_ids)='array'),
    error_code TEXT CHECK (error_code IN ('rejected','validation','transport','remote','invalid_response','interrupted','internal')),
    PRIMARY KEY (account_id,attempt_id),
    CHECK ((outcome='running') = (finished_at IS NULL)),
    CHECK (outcome!='succeeded' OR course_id IS NOT NULL)
) STRICT;

CREATE INDEX uploads_by_course ON upload_attempts(account_id,language,course_id,started_at DESC,attempt_id DESC);
CREATE INDEX uploads_by_time ON upload_attempts(account_id,language,started_at DESC,attempt_id DESC);
