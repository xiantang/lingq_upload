package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// RevenueWindow reports observed English lesson views for one Singapore
// calendar month. Views is nil unless every day of the month, including the
// delta from the last day of the previous month, has a complete catalog on
// both endpoints with an unchanged set of shared lessons and known,
// non-decreasing counters. CoveredDays counts the days meeting that rule.
type RevenueWindow struct {
	Month       string `json:"month"`
	Views       *int64 `json:"views"`
	CoveredDays int    `json:"covered_days"`
	Days        int    `json:"days"`
}

// Use the last complete English catalog of each day, as Daily and Trending
// do. Days with no shared lessons are kept so an empty catalog stays measurable.
const revenueWindowQuery = `WITH ranked AS (
    SELECT r.run_id, r.observation_day,
           row_number() OVER (
               PARTITION BY r.observation_day ORDER BY r.observed_at DESC, r.run_id DESC
           ) AS rn
    FROM sync_runs r JOIN run_languages s USING (account_id, run_id)
    WHERE r.account_id = (SELECT account_id FROM selected) AND r.status = 'complete' AND s.language = 'en'
), days AS (
    SELECT run_id, observation_day FROM ranked WHERE rn = 1
), shared AS (
    SELECT d.observation_day, json_group_object(l.lesson_id,l.views) AS counts
    FROM days d
    JOIN lesson_observations l ON l.account_id = (SELECT account_id FROM selected) AND l.run_id = d.run_id
    JOIN courses c ON c.account_id = l.account_id AND c.course_id = l.course_id
    WHERE c.language = 'en' AND l.visibility = 'shared'
    GROUP BY d.observation_day
)
SELECT json_group_array(json_object(
    'Day', d.observation_day,
    'Views', json(coalesce(s.counts, '{}'))
)) FROM days d LEFT JOIN shared s USING(observation_day)`

type windowDay struct {
	Day   string
	Views map[string]*int64
}

// RevenueWindows returns month-aligned observed views from the first to the
// latest month with a complete English catalog, oldest first. It never
// estimates missing days, so a partial month reports nil Views.
func (db *Store) RevenueWindows(ctx context.Context, accountID int64) ([]RevenueWindow, error) {
	windows := []RevenueWindow{}
	if accountID <= 0 {
		return windows, fmt.Errorf("revenue windows require a positive account ID")
	}
	raw, err := db.run(ctx, fmt.Sprintf("WITH selected AS (SELECT %d AS account_id) SELECT (", accountID)+revenueWindowQuery+");")
	if err != nil {
		return windows, fmt.Errorf("read view snapshots: %w", err)
	}
	var input []windowDay
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			return windows, fmt.Errorf("decode view snapshots: %w", err)
		}
	}
	return revenueWindows(input)
}

func revenueWindows(input []windowDay) ([]RevenueWindow, error) {
	windows := []RevenueWindow{}
	snapshots := make(map[string]map[string]*int64, len(input))
	var first, last time.Time
	for _, d := range input {
		day, err := time.Parse(time.DateOnly, d.Day)
		if err != nil {
			return windows, fmt.Errorf("invalid observation day: %w", err)
		}
		snapshots[d.Day] = d.Views
		if first.IsZero() || day.Before(first) {
			first = day
		}
		if day.After(last) {
			last = day
		}
	}
	if first.IsZero() {
		return windows, nil
	}
	month := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, time.UTC)
	for !month.After(last) {
		next := month.AddDate(0, 1, 0)
		w := RevenueWindow{Month: month.Format("2006-01"), Days: int(next.Sub(month).Hours() / 24)}
		var total int64
		for day := month; day.Before(next); day = day.AddDate(0, 0, 1) {
			delta, ok := dayDelta(snapshots[day.AddDate(0, 0, -1).Format(time.DateOnly)],
				snapshots[day.Format(time.DateOnly)])
			if ok && delta <= math.MaxInt64-total {
				w.CoveredDays++
				total += delta
			}
		}
		if w.CoveredDays == w.Days {
			w.Views = &total
		}
		windows = append(windows, w)
		month = next
	}
	return windows, nil
}

// dayDelta requires both snapshots, the same shared lessons in each, and a
// known counter that did not decrease. A reset cannot be distinguished from a
// correction, so it leaves the day uncovered rather than guessing.
func dayDelta(before, now map[string]*int64) (int64, bool) {
	if before == nil || now == nil || len(before) != len(now) {
		return 0, false
	}
	var delta int64
	for id, v := range now {
		b, shared := before[id]
		if !shared || v == nil || b == nil || *v < *b {
			return 0, false
		}
		change := *v - *b
		if change > math.MaxInt64-delta {
			return 0, false
		}
		delta += change
	}
	return delta, true
}
