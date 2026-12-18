-- A public search may precede the sitemap import. A title change requires
-- a separate check. Keep only numeric LingQ references, never search payloads.
CREATE TABLE graded_catalog_checks (
    source_url TEXT NOT NULL CHECK (
        instr(source_url, char(0)) = 0 AND
        source_url GLOB 'https://english-e-reader.net/book/[a-z0-9]*' AND
        length(source_url) <= length('https://english-e-reader.net/book/') + 255 AND
        substr(source_url, length('https://english-e-reader.net/book/') + 1) NOT GLOB '*[^a-z0-9-]*' AND
        substr(source_url, -1) != '-'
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
