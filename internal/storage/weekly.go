package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"lingq_upload/internal/discovery"
)

// WeeklyInput holds both catalog cutoffs and failures from one SQLite read.
type WeeklyInput struct {
	Previous, Current []discovery.Entry
	Failures          []JobFailure
	UpstreamFailed    bool
}

// JobFailure contains only fixed scheduler codes and a Unix timestamp.
type JobFailure struct {
	Job, Code string
	Finished  int64
}

// WeeklyInputs selects the latest observed version at each cutoff, using
// Discoveries' window preference. Later enrichments cannot alter a past view.
func (db *Store) WeeklyInputs(ctx context.Context, start, end time.Time) (WeeklyInput, error) {
	if !start.Before(end) {
		return WeeklyInput{}, errors.New("invalid weekly report window")
	}
	const stamp = "2006-01-02T15:04:05.000000000Z"
	const query = `WITH cutoffs(period, cutoff) AS (VALUES ('previous','%s'),('current','%s')),
chosen AS (
    SELECT period, snapshot_id, row_number() OVER (
        PARTITION BY period, candidate_id ORDER BY retrieved_at DESC, window_key DESC, enriched_at DESC
    ) AS preference
    FROM cutoffs JOIN discovery_history ON retrieved_at <= cutoff AND enriched_at <= cutoff
)
SELECT json_object('period', period, 'entry', json(entry)) FROM chosen
JOIN discovery_history USING(snapshot_id) WHERE preference=1
UNION ALL
SELECT json_object('period','failure','job',job,'code',error_code,'finished',finished_at)
FROM job_runs WHERE result='failed' AND finished_at > %d AND finished_at <= %d
UNION ALL
SELECT json_object('period','upstream')
FROM (SELECT 'discovery' AS job UNION ALL SELECT 'audio' UNION ALL SELECT 'ranking') AS stage
WHERE (SELECT result FROM job_runs WHERE job=stage.job AND finished_at <= %d
       ORDER BY finished_at DESC, id DESC LIMIT 1)='failed';`
	raw, err := db.run(ctx, fmt.Sprintf(query, start.UTC().Format(stamp), end.UTC().Format(stamp), start.Unix(), end.Unix(), end.Unix()))
	if err != nil {
		return WeeklyInput{}, fmt.Errorf("read weekly report: %w", err)
	}
	var out WeeklyInput
	if raw == "" {
		return out, nil
	}
	for _, line := range strings.Split(raw, "\n") {
		var record struct {
			Period string
			Entry  discovery.Entry
			JobFailure
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return WeeklyInput{}, errors.New("invalid weekly observation")
		}
		switch record.Period {
		case "upstream":
			out.UpstreamFailed = true
			continue
		case "failure":
			out.Failures = append(out.Failures, record.JobFailure)
			continue
		}
		if record.Entry.Validate() != nil {
			return WeeklyInput{}, errors.New("invalid weekly discovery metadata")
		}
		if record.Period == "previous" {
			out.Previous = append(out.Previous, record.Entry)
		} else {
			out.Current = append(out.Current, record.Entry)
		}
	}
	return out, nil
}
