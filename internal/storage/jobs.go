package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// JobStatus describes an installation's latest scheduled task. Timestamps
// are RFC3339 in the configured timezone. Missing times are empty strings.
type JobStatus struct {
	Job, Frequency, Timezone                  string
	LastRun, FinishedAt, LastSuccess, NextRun string
	Result, ErrorCode, InputAt                string
	DurationSeconds                           *int64
	Enabled, Missed, Stale                    bool
}

type jobRecord struct {
	Job, Timezone, Result, ErrorCode  string
	CompletedMonth                    string
	Hour, Minute, Enabled             int
	ConfiguredAt                      int64
	Started, Finished, Success, Input *int64
}

// Installation-wide monitoring stores no account details. Use the selected
// catalog's account for input freshness. Manual imports can refresh the
// inputs but never stand in for an actual scheduler invocation.
const jobQuery = dashboardCatalog + `,
jobs(job) AS (
    VALUES ('snapshot'),('points'),('monthly'),('discovery'),('audio'),('ranking'),('weekly')
), inputs AS (
    SELECT 'snapshot' AS job, unixepoch(observed_at) AS observed FROM latest
    UNION ALL
    SELECT 'points', unixepoch(max(s.observed_at))
    FROM sync_runs s JOIN latest l USING(account_id)
    WHERE s.status = 'complete' AND (s.expected_balance_hundredths IS NOT NULL OR EXISTS (
        SELECT 1 FROM point_transactions t WHERE t.account_id=s.account_id AND t.run_id=s.run_id
    ))
)
SELECT json_group_array(json_object(
    'job', j.job, 'timezone', coalesce(s.timezone,'Local'),
    'hour', s.hour, 'minute', s.minute, 'enabled', s.enabled, 'configuredAt', s.configured_at,
    'completedMonth', s.completed_month, 'started', r.started_at, 'finished', r.finished_at,
    'result', coalesce(r.result,'unknown'),
    'errorCode', r.error_code, 'input', i.observed,
    'success', (SELECT max(finished_at) FROM job_runs WHERE job=j.job AND result='success')
))
FROM jobs j LEFT JOIN job_schedules s USING(job)
            LEFT JOIN inputs i USING(job)
            LEFT JOIN job_runs r ON r.id = (
                SELECT id FROM job_runs WHERE job=j.job ORDER BY started_at DESC,id DESC LIMIT 1
            );`

// Jobs returns schedules and their latest runs in one read-only database
// snapshot. Disabled jobs retain history without generating alerts.
func (db *Store) Jobs(ctx context.Context, now time.Time) ([]JobStatus, error) {
	raw, err := db.run(ctx, jobQuery)
	if err != nil {
		return nil, fmt.Errorf("read job status: %w", err)
	}
	var records []jobRecord
	if err := json.Unmarshal([]byte(raw), &records); err != nil {
		return nil, fmt.Errorf("decode job status: %w", err)
	}
	fresh := make(map[string]*int64)
	for _, r := range records {
		// Scheduler results are installation-wide. Even a recent success
		// may have fetched a different language or account.
		if r.Job == "snapshot" || r.Job == "points" {
			fresh[r.Job] = r.Input
		} else {
			fresh[r.Job] = r.Success
		}
	}
	statuses := make([]JobStatus, 0, len(records))
	for _, r := range records {
		input := fresh[r.Job]
		switch r.Job {
		case "monthly":
			input = fresh["points"]
		case "audio":
			input = fresh["discovery"]
		case "ranking":
			input = fresh["audio"]
			if d := fresh["discovery"]; d == nil || (input != nil && *d < *input) {
				input = d
			}
		case "weekly":
			input = fresh["ranking"]
		}
		statuses = append(statuses, r.status(now, input))
	}
	return statuses, nil
}

func (r jobRecord) status(now time.Time, input *int64) JobStatus {
	status := JobStatus{
		Job: r.Job, Frequency: "daily", Timezone: r.Timezone, Enabled: r.Enabled == 1,
		Result: r.Result, ErrorCode: r.ErrorCode,
	}
	if r.Job == "weekly" || r.Job == "monthly" {
		status.Frequency = r.Job
	}
	zone, err := time.LoadLocation(r.Timezone)
	if err != nil || r.Timezone == "" {
		// Never expose an unrecognized timezone value or a raw loader error.
		status.Timezone, status.ErrorCode = "", "configuration"
		return status
	}
	now = now.In(zone)
	if r.Timezone == "Local" {
		status.Timezone = "Local UTC" + now.Format("-07:00")
	}
	format := func(second *int64) string {
		if second == nil {
			return ""
		}
		return time.Unix(*second, 0).In(zone).Format(time.RFC3339)
	}
	status.LastRun, status.FinishedAt = format(r.Started), format(r.Finished)
	status.LastSuccess, status.InputAt = format(r.Success), format(input)
	if r.Started != nil {
		end := now.Unix()
		if r.Finished != nil {
			end = *r.Finished
		}
		elapsed := max(int64(0), end-*r.Started)
		status.DurationSeconds = &elapsed
		// A lost worker cannot record its own termination. Flag a missing
		// acknowledgement without inventing a finish time or updating a row.
		if r.Finished == nil && elapsed >= 2*60*60 {
			status.Result, status.ErrorCode = "failed", "timeout"
		}
	}
	if !status.Enabled {
		return status
	}
	due, next := r.slots(now)
	status.NextRun = next.Format(time.RFC3339)
	status.Missed = !r.exported(due) && due.Unix() >= r.ConfiguredAt && !now.Before(due.Add(time.Hour)) &&
		(r.Started == nil || *r.Started < due.Unix())
	// Allow the first scheduled run to populate a new installation.
	status.Stale = input == nil && (status.Missed || status.Result == "failed" || status.Result == "success")
	if input != nil {
		status.Stale = now.Sub(time.Unix(*input, 0)) > 36*time.Hour
	}
	return status
}

var reportZone = time.FixedZone("SGT", 8*3600)

// An earlier manual run on the fifth may have already saved this month's report.
func (r jobRecord) exported(due time.Time) bool {
	if r.Job != "monthly" {
		return false
	}
	month := due.In(reportZone).Format("2006-01")
	return r.CompletedMonth == month || (r.Success != nil &&
		time.Unix(*r.Success, 0).In(reportZone).Format("2006-01") == month)
}

// slots uses wall-clock dates so a DST transition does not shift tomorrow's
// run. Saturday reviews use the local calendar. The monthly export happens
// on the first daily run on or after the fifth in Singapore.
func (r jobRecord) slots(now time.Time) (due, next time.Time) {
	year, month, day := now.Date()
	slot := time.Date(year, month, day, r.Hour, r.Minute, 0, 0, now.Location())
	if slot.After(now) {
		slot = slot.AddDate(0, 0, -1)
	}
	switch r.Job {
	case "weekly":
		due = slot.AddDate(0, 0, -int((slot.Weekday()+7-time.Saturday)%7))
		return due, due.AddDate(0, 0, 7)
	case "monthly":
		y, m, _ := now.In(reportZone).Date()
		fifth := func(month time.Month) time.Time {
			first := time.Date(y, month, 5, 0, 0, 0, 0, reportZone)
			year, month, day := first.In(now.Location()).Date()
			run := time.Date(year, month, day, r.Hour, r.Minute, 0, 0, now.Location())
			if run.Before(first) {
				run = run.AddDate(0, 0, 1)
			}
			return run
		}
		due = fifth(m)
		if due.After(now) {
			if r.exported(due) {
				return fifth(m - 1), fifth(m + 1)
			}
			return fifth(m - 1), due
		}
		// The daily runner catches up on missed or failed exports, but only
		// during the same Singapore calendar month.
		retry := slot.AddDate(0, 0, 1)
		if !r.exported(due) && retry.In(reportZone).Month() == m {
			return due, retry
		}
		return due, fifth(m + 1)
	default:
		return slot, slot.AddDate(0, 0, 1)
	}
}
