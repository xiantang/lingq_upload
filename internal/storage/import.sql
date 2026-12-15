-- A retry is a no-op only if its original payload is unchanged.
CREATE TEMP TABLE batch AS
SELECT * FROM incoming AS i
WHERE NOT EXISTS (
    SELECT 1 FROM sync_runs AS r
    WHERE r.account_id = i.account_id AND r.run_id = i.run_id
      AND r.payload_hash = i.payload_hash
);

INSERT INTO sync_runs (account_id, run_id, observed_at, observation_day, status, payload_hash, expected_balance_hundredths)
SELECT account_id, run_id, observed_at, observation_day, status, payload_hash,
       payload ->> 'ExpectedBalanceHundredths' FROM batch;

INSERT INTO run_languages (account_id, run_id, language)
SELECT account_id, run_id, payload ->> 'CatalogLanguage'
FROM batch WHERE payload ->> 'CatalogLanguage' IS NOT NULL
UNION
SELECT account_id, run_id, value ->> 'Language'
FROM batch, json_each(payload, '$.Courses') WHERE status = 'complete';

-- Only complete runs contribute data. An incomplete run still leaves an audit record.
DELETE FROM batch WHERE status != 'complete';

INSERT INTO courses (account_id, course_id, language, first_seen_at)
SELECT account_id, value ->> 'ID', value ->> 'Language', observed_at
FROM batch, json_each(payload, '$.Courses') WHERE true
ON CONFLICT(account_id, course_id) DO UPDATE SET
    first_seen_at = min(first_seen_at, excluded.first_seen_at);

INSERT INTO course_observations (account_id, run_id, course_id, title, visibility, level, remote_date, tags, author, source)
SELECT account_id, run_id, value ->> 'ID', value ->> 'Title',
       nullif(value ->> 'Visibility', ''), nullif(value ->> 'Level', ''),
       nullif(value ->> 'RemoteDate', ''), value -> 'Tags',
       nullif(value ->> 'Author', ''), nullif(value ->> 'Source', '')
FROM batch, json_each(payload, '$.Courses');

INSERT INTO lessons (account_id, lesson_id, first_seen_at)
SELECT account_id, value ->> 'ID', observed_at
FROM batch, json_each(payload, '$.Lessons') WHERE true
ON CONFLICT(account_id, lesson_id) DO UPDATE SET
    first_seen_at = min(first_seen_at, excluded.first_seen_at);

INSERT INTO lesson_observations (account_id, run_id, course_id, lesson_id, title, visibility, views, remote_date, duration_seconds, chapter_position)
SELECT account_id, run_id, value ->> 'CourseID', value ->> 'ID',
       value ->> 'Title', nullif(value ->> 'Visibility', ''),
       value ->> 'Views', nullif(value ->> 'RemoteDate', ''), value ->> 'DurationSeconds', value ->> 'ChapterPosition'
FROM batch, json_each(payload, '$.Lessons');

INSERT INTO point_transactions (account_id, transaction_id, run_id, occurred_at, kind, amount_hundredths)
SELECT account_id, value ->> 'ID', run_id, value ->> 'OccurredAt',
       value ->> 'Kind', value ->> 'AmountHundredths'
FROM batch, json_each(payload, '$.Transactions') WHERE true
ON CONFLICT(account_id, transaction_id) DO NOTHING;
