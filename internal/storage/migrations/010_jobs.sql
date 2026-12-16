-- A single private database holds one installation's scheduler state.
-- All instants are Unix seconds. Schedules are local calendar times.
CREATE TABLE job_schedules (
    job TEXT PRIMARY KEY CHECK(job IN ('snapshot','points','monthly','discovery','audio','ranking','weekly')),
    hour INTEGER NOT NULL CHECK(hour BETWEEN 0 AND 23),
    minute INTEGER NOT NULL CHECK(minute BETWEEN 0 AND 59),
    timezone TEXT NOT NULL DEFAULT 'Local' CHECK(length(timezone) BETWEEN 1 AND 64),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0,1)),
    configured_at INTEGER NOT NULL DEFAULT (unixepoch()),
    -- A preexisting report suppresses duplicate exports without claiming a run.
    completed_month TEXT CHECK(completed_month IS NULL OR
        (job='monthly' AND completed_month GLOB '[0-9][0-9][0-9][0-9]-[0-1][0-9]'))
) STRICT;

-- No request or response text, filesystem paths or command lines are stored.
-- Retain history independently of schedule removal or reinstallation.
CREATE TABLE job_runs (
    id INTEGER PRIMARY KEY,
    job TEXT NOT NULL CHECK(job IN ('snapshot','points','monthly','discovery','audio','ranking','weekly')),
    started_at INTEGER NOT NULL DEFAULT (unixepoch()),
    finished_at INTEGER CHECK(finished_at >= started_at),
    result TEXT NOT NULL DEFAULT 'running' CHECK(result IN ('running','success','failed')),
    error_code TEXT CHECK(error_code IN ('sync','points','report','timeout','interrupted','configuration','unavailable','internal')),
    CHECK((result = 'running') = (finished_at IS NULL)),
    CHECK((result = 'failed') = (error_code IS NOT NULL))
) STRICT;

CREATE INDEX job_runs_by_start ON job_runs(job,started_at DESC,id DESC);
CREATE INDEX job_runs_by_success ON job_runs(job,finished_at DESC) WHERE result='success';
