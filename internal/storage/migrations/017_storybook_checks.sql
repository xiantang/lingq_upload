-- Expand the URL allowlist while keeping every search and its original timestamp.
CREATE TABLE graded_catalog_checks_new (
    source_url TEXT NOT NULL CHECK (
        instr(source_url, char(0)) = 0 AND (
            source_url GLOB 'https://storybookscanada.ca/stories/en/[0-9][0-9][0-9][0-9]/'
            OR (
                source_url GLOB 'https://english-e-reader.net/book/[a-z0-9]*' AND
                length(source_url) <= length('https://english-e-reader.net/book/') + 255 AND
                substr(source_url, length('https://english-e-reader.net/book/') + 1) NOT GLOB '*[^a-z0-9-]*' AND
                substr(source_url, -1) != '-'
            )
        )
    ),
    title TEXT NOT NULL CHECK (length(trim(title)) > 0 AND instr(title, char(0)) = 0 AND instr(title, '://') = 0),
    checked_at TEXT NOT NULL CHECK (
        instr(checked_at, char(0)) = 0 AND
        strftime('%Y-%m-%dT%H:%M:%S', substr(checked_at, 1, 19), '+0 seconds') IS substr(checked_at, 1, 19) AND
        substr(checked_at, 20) GLOB '.[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    result TEXT NOT NULL CHECK (result IN ('match', 'no_match', 'incomplete')),
    public_course_id INTEGER CHECK (public_course_id > 0),
    public_lesson_id INTEGER CHECK (public_lesson_id > 0),
    CHECK ((result = 'match') = (public_course_id IS NOT NULL OR public_lesson_id IS NOT NULL)),
    PRIMARY KEY (source_url, title)
) STRICT;

INSERT INTO graded_catalog_checks_new
SELECT source_url, title, checked_at, result, public_course_id, public_lesson_id
FROM graded_catalog_checks;

DROP TABLE graded_catalog_checks;
ALTER TABLE graded_catalog_checks_new RENAME TO graded_catalog_checks;
