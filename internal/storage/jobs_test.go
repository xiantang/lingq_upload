package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func jobAt(t *testing.T, db *Store, job, instant string) JobStatus {
	t.Helper()
	now, err := time.Parse(time.RFC3339, instant)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := db.Jobs(context.Background(), now)
	if err != nil || len(jobs) != 7 {
		t.Fatalf("jobs: %v, %v", jobs, err)
	}
	for _, j := range jobs {
		if j.Job == job {
			return j
		}
	}
	t.Fatalf("missing job %q", job)
	return JobStatus{}
}

func TestJobsRestartTimeoutAndHistory(t *testing.T) {
	db := openTestStore(t)
	const today = "2026-01-01T23:00:00Z" // 07:00 on the second in Singapore.
	if j := jobAt(t, db, "snapshot", today); j.Enabled || j.Missed || j.Stale || j.Result != "unknown" ||
		j.NextRun != "" || j.LastRun != "" || j.DurationSeconds != nil {
		t.Fatalf("unconfigured: %+v", j)
	}
	checkSQL(t, db, `INSERT INTO job_schedules (job,hour,minute,timezone,configured_at) VALUES
		('snapshot',6,0,'Asia/Singapore',unixepoch('2026-01-01')),
		('points',6,0,'Asia/Singapore',unixepoch('2026-01-01 22:30:00'));`, "")
	if j := jobAt(t, db, "snapshot", today); !j.Enabled || !j.Missed || !j.Stale || j.LastRun != "" ||
		j.NextRun != "2026-01-03T06:00:00+08:00" || j.Timezone != "Asia/Singapore" {
		t.Fatalf("missed: %+v", j)
	}
	if j := jobAt(t, db, "points", today); j.Missed || j.Stale {
		t.Fatalf("installed after the last scheduled time: %+v", j)
	}

	checkSQL(t, db, `INSERT INTO job_runs(job,started_at) VALUES ('snapshot',unixepoch('2026-01-01 22:00:05'));`, "")
	reader, err := OpenReadOnly(context.Background(), db.path)
	if err != nil {
		t.Fatal(err)
	}
	if j := jobAt(t, reader, "snapshot", today); j.Result != "running" || j.Missed ||
		j.DurationSeconds == nil || *j.DurationSeconds != 3595 || j.FinishedAt != "" {
		t.Fatalf("running: %+v", j)
	}
	j := jobAt(t, reader, "snapshot", "2026-01-02T00:00:05Z")
	if j.Result != "failed" || j.ErrorCode != "timeout" || j.FinishedAt != "" || !j.Stale {
		t.Fatalf("timeout: %+v", j)
	}
	checkSQL(t, db, "SELECT result FROM job_runs;", "running")
	checkSQL(t, db, `UPDATE job_runs SET finished_at=started_at+7205,result='failed',error_code='interrupted';`, "")
	if j := jobAt(t, reader, "snapshot", "2026-01-02T00:05:00Z"); j.ErrorCode != "interrupted" ||
		j.DurationSeconds == nil || *j.DurationSeconds != 7205 {
		t.Fatalf("stopped by restart: %+v", j)
	}

	checkSQL(t, db, `INSERT INTO job_runs(job,started_at,finished_at,result,error_code) VALUES
        ('snapshot',unixepoch('2026-01-02 00:06:00'),unixepoch('2026-01-02 00:06:00'),'success',NULL),
        ('snapshot',unixepoch('2026-01-02 00:06:00'),unixepoch('2026-01-02 00:06:05'),'failed','sync');`, "")
	j = jobAt(t, reader, "snapshot", "2026-01-02T00:12:00Z")
	if j.Result != "failed" || j.ErrorCode != "sync" || j.LastSuccess != "2026-01-02T08:06:00+08:00" ||
		j.FinishedAt != "2026-01-02T08:06:05+08:00" || !j.Stale || j.InputAt != "" || j.Missed {
		t.Fatalf("expected prior success and missing catalog input: %+v", j)
	}
	checkSQL(t, db, "UPDATE job_schedules SET enabled=0;", "")
	if j := jobAt(t, reader, "snapshot", "2026-01-10T00:00:00Z"); j.NextRun != "" || j.Missed || j.Stale || j.LastRun == "" {
		t.Fatalf("disabled history: %+v", j)
	}
}

func TestJobsSuccessDoesNotRefreshUnrelatedInputs(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	// A newer catalog and ledger belong to a different account and language.
	other := sample()
	other.AccountID++
	other.Courses[0].Language = "fr"
	other.ObservedAt = other.ObservedAt.Add(48 * time.Hour)
	if err := db.Import(ctx, other); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO job_schedules(job,hour,minute,timezone,configured_at) VALUES
        ('snapshot',16,0,'UTC',0),('points',16,0,'UTC',0),('monthly',16,0,'UTC',0);
        INSERT INTO job_runs(job,started_at,finished_at,result)
        SELECT job,unixepoch('2026-01-03 16:00'),unixepoch('2026-01-03 16:01'),'success'
        FROM job_schedules WHERE job IN ('snapshot','points');`, "")
	for _, job := range []string{"snapshot", "points", "monthly"} {
		j := jobAt(t, db, job, "2026-01-03T16:02:00Z")
		if !j.Stale || j.InputAt != "2026-01-01T16:00:00Z" {
			t.Errorf("unrelated success masked stale input: %+v", j)
		}
		if job != "monthly" && (j.Result != "success" || j.LastSuccess != "2026-01-03T16:01:00Z") {
			t.Errorf("missing scheduler result: %+v", j)
		}
	}
}

func TestJobsInputAgeAndCalendar(t *testing.T) {
	db := openTestStore(t)
	if err := db.Import(context.Background(), sample()); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO job_schedules(job,hour,minute,timezone,configured_at) VALUES
        ('snapshot',6,0,'Asia/Singapore',0),('monthly',6,0,'Asia/Singapore',0),
        ('weekly',9,5,'Asia/Singapore',0),('ranking',7,0,'UTC',0);
        INSERT INTO job_runs(job,started_at,finished_at,result) VALUES
        ('ranking',unixepoch('2026-01-02 07:00:00'),unixepoch('2026-01-02 07:01:00'),'success'),
        ('audio',unixepoch('2026-01-02 06:00:00'),unixepoch('2026-01-02 06:10:00'),'success'),
        ('discovery',unixepoch('2025-12-24 06:00:00'),unixepoch('2025-12-24 06:10:00'),'success');`, "")
	const now = "2026-01-02T08:00:00Z"
	if j := jobAt(t, db, "snapshot", now); j.Stale || !j.Missed || j.LastRun != "" ||
		j.InputAt != "2026-01-02T00:00:00+08:00" {
		t.Fatalf("manual import mistaken for a job run: %+v", j)
	}
	if j := jobAt(t, db, "monthly", now); j.Stale || j.InputAt == "" || j.NextRun != "2026-01-05T06:00:00+08:00" {
		t.Fatalf("monthly: %+v", j)
	}
	if j := jobAt(t, db, "ranking", now); !j.Stale || j.Missed {
		t.Fatalf("stale upstream despite recent ranking: %+v", j)
	}
	if j := jobAt(t, db, "weekly", now); j.Frequency != "weekly" || j.NextRun != "2026-01-03T09:05:00+08:00" {
		t.Fatalf("Saturday: %+v", j)
	}
	const fifth = "2026-01-05T00:00:00Z"
	if j := jobAt(t, db, "monthly", fifth); !j.Stale || !j.Missed || j.NextRun != "2026-01-06T06:00:00+08:00" {
		t.Fatalf("monthly catch-up: %+v", j)
	}
	checkSQL(t, db, "UPDATE job_schedules SET completed_month='2026-01' WHERE job='monthly';", "")
	if j := jobAt(t, db, "monthly", fifth); j.Missed || j.LastRun != "" || j.Result != "unknown" ||
		j.NextRun != "2026-02-05T06:00:00+08:00" {
		t.Fatalf("existing archive: %+v", j)
	}
}

func TestJobsRedactionAndInvalidRecords(t *testing.T) {
	db := openTestStore(t)
	for _, sql := range []string{
		"INSERT INTO job_runs(job) VALUES ('private-marker')",
		"INSERT INTO job_runs(job,finished_at,result,error_code) VALUES ('snapshot',unixepoch(),'failed','private-marker')",
		"INSERT INTO job_runs(job,finished_at,result) VALUES ('points',unixepoch()-10,'success')",
		"INSERT INTO job_runs(job,result) VALUES ('snapshot','success')",
	} {
		if _, err := db.run(context.Background(), sql); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("invalid record or unsanitized error: %v", err)
		}
	}
	checkSQL(t, db, "INSERT INTO job_schedules(job,hour,minute,timezone) VALUES ('snapshot',6,0,'private-marker');", "")
	j := jobAt(t, db, "snapshot", "2026-02-01T00:00:00Z")
	if j.Timezone != "" || j.ErrorCode != "configuration" || j.NextRun != "" {
		t.Fatalf("unknown zone exposed: %+v", j)
	}
}

func TestJobsSchedulerTimezone(t *testing.T) {
	db := openTestStore(t)
	checkSQL(t, db, `INSERT INTO job_schedules(job,hour,minute,timezone,configured_at) VALUES
        ('monthly',19,30,'America/New_York',0),
        ('snapshot',6,0,'America/New_York',0);`, "")
	// The fourth in New York can already be the fifth in Singapore.
	j := jobAt(t, db, "monthly", "2026-03-04T20:00:00Z")
	if j.NextRun != "2026-03-04T19:30:00-05:00" {
		t.Fatalf("wrong first eligible local launch: %+v", j)
	}
	checkSQL(t, db, `INSERT INTO job_runs(job,started_at,finished_at,result)
        VALUES ('monthly',unixepoch('2026-03-05 00:30'),unixepoch('2026-03-05 00:32'),'success');`, "")
	j = jobAt(t, db, "monthly", "2026-03-05T04:00:00Z")
	if j.NextRun != "2026-04-04T19:30:00-04:00" || j.Missed || !j.Stale {
		t.Fatalf("monthly report should await next month and flag missing points: %+v", j)
	}
	j = jobAt(t, db, "snapshot", "2026-03-07T14:00:00Z")
	if j.NextRun != "2026-03-08T06:00:00-04:00" {
		t.Fatalf("calendar time drifted over spring transition: %+v", j)
	}
}
