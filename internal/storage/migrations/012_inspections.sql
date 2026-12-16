-- Optional inspection records for private uploads. No directories outside the
-- selected media root, file contents or remote URLs belong in these tables.
CREATE TABLE upload_materials (
    account_id INTEGER NOT NULL,
    attempt_id TEXT NOT NULL,
    position INTEGER NOT NULL CHECK(position >= 0),
    kind TEXT NOT NULL CHECK(kind IN ('epub','cover','audio','text')),
    filename TEXT,
    relative_path TEXT,
    sha256 TEXT NOT NULL CHECK(length(sha256) = 64 AND sha256 NOT GLOB '*[^a-f0-9]*'),
    CHECK ((kind IN ('epub','cover')) = (position = 0)),
    PRIMARY KEY(account_id,attempt_id,position,kind),
    FOREIGN KEY(account_id,attempt_id) REFERENCES upload_attempts(account_id,attempt_id)
) STRICT;

-- A position can be prepared without a confirmed remote lesson. A timestamp
-- request being accepted by LingQ does not prove generation completed.
CREATE TABLE upload_chapters (
    account_id INTEGER NOT NULL,
    attempt_id TEXT NOT NULL,
    position INTEGER NOT NULL CHECK(position > 0),
    heading TEXT,
    lesson_id INTEGER CHECK(lesson_id > 0),
    alignment TEXT NOT NULL DEFAULT 'unknown' CHECK(alignment IN ('ordered','matched','review','unknown')),
    audio_state TEXT NOT NULL DEFAULT 'unknown' CHECK(audio_state IN ('pending','confirmed','uncertain','unknown')),
    timestamp_state TEXT NOT NULL DEFAULT 'unknown' CHECK(timestamp_state IN ('pending','requested','failed','uncertain','unknown','generated')),
    PRIMARY KEY(account_id,attempt_id,position),
    UNIQUE(account_id,attempt_id,lesson_id),
    FOREIGN KEY(account_id,attempt_id) REFERENCES upload_attempts(account_id,attempt_id)
) STRICT;
