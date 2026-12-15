CREATE TABLE run_languages (
    account_id INTEGER NOT NULL,
    run_id TEXT NOT NULL,
    language TEXT NOT NULL CHECK (length(language) > 0),
    PRIMARY KEY (account_id, run_id, language),
    FOREIGN KEY (account_id, run_id) REFERENCES sync_runs
) STRICT;

-- Older imports have no explicit scope. Only observed courses establish one.
INSERT INTO run_languages (account_id, run_id, language)
SELECT DISTINCT account_id, run_id, language
FROM course_observations JOIN courses USING (account_id, course_id);

-- The catalog scope and every historical observation rely on a stable language.
CREATE TRIGGER check_course_language BEFORE INSERT ON courses
WHEN EXISTS (
    SELECT 1 FROM courses WHERE account_id = NEW.account_id
    AND course_id = NEW.course_id AND language != NEW.language
)
BEGIN
    SELECT RAISE(ABORT, 'conflicting course language');
END;
