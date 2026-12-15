ALTER TABLE sync_runs ADD COLUMN expected_balance_hundredths INTEGER;
ALTER TABLE lesson_observations ADD COLUMN duration_seconds INTEGER CHECK(duration_seconds >= 0);
ALTER TABLE course_observations ADD COLUMN tags TEXT CHECK(json_valid(tags) OR tags IS NULL);
