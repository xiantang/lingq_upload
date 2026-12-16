-- Only the latest review per asset survives in earlier registers. A missing
-- timestamp means it predates history tracking. Keep its stated review date.
CREATE TABLE rights_history (
    event_id INTEGER PRIMARY KEY,
    account_id INTEGER NOT NULL,
    course_id INTEGER NOT NULL,
    asset TEXT NOT NULL,
    review TEXT NOT NULL CHECK (json_valid(review) AND json_type(review) = 'object'),
    recorded_at TEXT,
    FOREIGN KEY (account_id, course_id) REFERENCES courses
) STRICT;

CREATE INDEX rights_history_by_course ON rights_history(account_id, course_id, event_id DESC);

INSERT INTO rights_history(account_id, course_id, asset, review)
SELECT account_id, course_id, asset, review FROM rights_reviews
ORDER BY account_id, course_id, asset;

-- Run in the same transaction as the guarded register import. Exact replays
-- keep their original recorded time, including when a batch is retried.
CREATE TRIGGER rights_history_created AFTER INSERT ON rights_reviews
BEGIN
    INSERT INTO rights_history(account_id, course_id, asset, review, recorded_at)
    VALUES (NEW.account_id, NEW.course_id, NEW.asset, NEW.review, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER rights_history_changed AFTER UPDATE OF review ON rights_reviews
WHEN OLD.review <> NEW.review
BEGIN
    INSERT INTO rights_history(account_id, course_id, asset, review, recorded_at)
    VALUES (NEW.account_id, NEW.course_id, NEW.asset, NEW.review, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER rights_history_no_update BEFORE UPDATE ON rights_history
BEGIN
    SELECT raise(ABORT, 'rights history is append-only');
END;

CREATE TRIGGER rights_history_no_delete BEFORE DELETE ON rights_history
BEGIN
    SELECT raise(ABORT, 'rights history is append-only');
END;
