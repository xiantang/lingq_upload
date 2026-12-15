package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// TrendReport ranks the currently shared English lessons and their courses.
// CoveredDays counts adjacent pairs of complete Singapore calendar days.
type TrendReport struct {
	Days                int        `json:"days"`
	AsOf                string     `json:"as_of"`
	Start               string     `json:"start"`
	PreviousStart       string     `json:"previous_start"`
	CoveredDays         int        `json:"covered_days"`
	PreviousCoveredDays int        `json:"previous_covered_days"`
	Courses             []TrendRow `json:"courses"`
	Lessons             []TrendRow `json:"lessons"`
}

// TrendRow holds one lesson or course. RemoteDate, Level and Tags belong to
// the parent course. Nil numeric fields mean the metric cannot be measured.
type TrendRow struct {
	ID                  int64    `json:"id"`
	CourseID            int64    `json:"course_id"`
	Title               string   `json:"title"`
	CourseTitle         string   `json:"course_title"`
	Level               string   `json:"level"`
	RemoteDate          string   `json:"remote_date"`
	Tags                []string `json:"tags"`
	LessonCount         int      `json:"lesson_count"`
	CoveredLessons      int      `json:"covered_lessons"`
	CoveredDays         int      `json:"covered_days"`
	PreviousCoveredDays int      `json:"previous_covered_days"`
	ActiveDays          int      `json:"active_days"`
	Views               *int64   `json:"views"`
	PreviousViews       *int64   `json:"previous_views"`
	LifetimeViews       *int64   `json:"lifetime_views"`
	GrowthPct           *float64 `json:"growth_pct"`
	ViewsPerActiveDay   *float64 `json:"views_per_active_day"`
	ViewsPerAudioHour   *float64 `json:"views_per_audio_hour"`
	Status              string   `json:"status"`
}

// The keys are day offsets from the latest snapshot. Retaining a key with a
// null value distinguishes a shared lesson with no counter from a missing one.
type trendInput struct {
	ID, CourseID                          int64
	Title, CourseTitle, Level, RemoteDate string
	Tags                                  []string
	Seconds                               int64
	History                               map[int]*int64
}

// Read both comparison windows in one snapshot. Historical lessons that have
// disappeared are needed to detect changes to a course's shared lesson set.
const trendDays = dashboardCatalog + `,
ranked AS (
    SELECT a.account_id, a.run_id,
           CAST(julianday(l.observation_day) - julianday(a.observation_day) AS INTEGER) AS age,
           row_number() OVER (
               PARTITION BY a.observation_day ORDER BY a.observed_at DESC, a.run_id DESC
           ) AS rn
    FROM attempts a JOIN latest l USING (account_id)
    WHERE a.status='complete' AND a.observation_day >= date(l.observation_day, '-%d days')
), days AS (
    SELECT account_id, run_id, age FROM ranked WHERE rn=1
)`

const trendQuery = trendDays + `, history AS (
    SELECT course_id, lesson_id, json_group_object(age, views) AS counters
    FROM days JOIN lesson_observations USING (account_id, run_id)
    WHERE visibility='shared'
    GROUP BY course_id, lesson_id
)
SELECT json_object(
    'AsOf', (SELECT observation_day FROM latest),
    'Ages', (SELECT json_group_array(age) FROM days),
    'Rows', (SELECT json_group_array(json_object(
        'ID', h.lesson_id, 'CourseID', c.course_id, 'CourseTitle', c.title,
        'Level', c.level, 'RemoteDate', c.remote_date, 'Tags', json(o.tags),
        'Title', l.title, 'Seconds', l.duration_seconds, 'History', json(h.counters)
    )) FROM history h JOIN current_courses c USING (course_id)
    JOIN course_observations o USING (account_id, run_id, course_id)
    LEFT JOIN lesson_observations l USING (account_id, run_id, course_id, lesson_id))
);`

// Trending reports complete view deltas over 1, 7, 30 or 90 days. A zero-day
// request selects the latest cumulative counters instead of an interval.
func (db *Store) Trending(ctx context.Context, days int) (TrendReport, error) {
	report := TrendReport{Days: days, Courses: []TrendRow{}, Lessons: []TrendRow{}}
	switch days {
	case 0, 1, 7, 30, 90:
	default:
		return report, fmt.Errorf("unsupported trend window %d", days)
	}
	raw, err := db.run(ctx, fmt.Sprintf(trendQuery, 2*days))
	if err != nil {
		return report, fmt.Errorf("read trend snapshots: %w", err)
	}
	var input struct {
		AsOf string
		Ages []int
		Rows []trendInput
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return report, fmt.Errorf("decode trend snapshots: %w", err)
	}
	if input.AsOf == "" {
		return report, nil
	}
	report.AsOf = input.AsOf
	if days > 0 {
		end, err := time.Parse(time.DateOnly, input.AsOf)
		if err != nil {
			return report, fmt.Errorf("invalid observation day: %w", err)
		}
		report.Start = end.AddDate(0, 0, 1-days).Format(time.DateOnly)
		report.PreviousStart = end.AddDate(0, 0, 1-2*days).Format(time.DateOnly)
		present := make(map[int]bool)
		for _, age := range input.Ages {
			present[age] = true
		}
		for i := 0; i < 2*days; i++ {
			if present[i] && present[i+1] {
				if i < days {
					report.CoveredDays++
				} else {
					report.PreviousCoveredDays++
				}
			}
		}
	}

	byCourse := make(map[int64][]trendInput)
	for _, row := range input.Rows {
		byCourse[row.CourseID] = append(byCourse[row.CourseID], row)
	}
	for _, rows := range byCourse {
		course := trendSummary(rows, days)
		if course.LessonCount == 0 {
			continue
		}
		for _, row := range rows {
			if _, shared := row.History[0]; !shared {
				continue
			}
			lesson := trendSummary([]trendInput{row}, days)
			lesson.ID, lesson.Title = row.ID, row.Title
			if lesson.Views != nil {
				lesson.CoveredLessons = 1
				course.CoveredLessons++
			}
			report.Lessons = append(report.Lessons, lesson)
		}
		report.Courses = append(report.Courses, course)
	}
	sortTrends(report.Courses)
	sortTrends(report.Lessons)
	return report, nil
}

// trendPeriod requires an unchanged set of shared lessons and a known monotonic
// counter for every lesson at both endpoints of each calendar interval.
func trendPeriod(rows []trendInput, start, days int) (views *int64, covered, active int) {
	var total int64
day:
	for age := start; age < start+days; age++ {
		var delta int64
		for _, row := range rows {
			_, current := row.History[0]
			now, shared := row.History[age]
			before, wasShared := row.History[age+1]
			if !current && !shared && !wasShared {
				continue
			}
			if !current || now == nil || before == nil || *now < *before {
				continue day
			}
			delta += *now - *before
		}
		covered++
		total += delta
		if delta > 0 {
			active++
		}
	}
	if covered == days && days > 0 {
		views = &total
	}
	return
}

func trendSummary(rows []trendInput, days int) TrendRow {
	c := rows[0]
	r := TrendRow{ID: c.CourseID, CourseID: c.CourseID, Title: c.CourseTitle,
		CourseTitle: c.CourseTitle, Level: c.Level, RemoteDate: c.RemoteDate, Tags: c.Tags, Status: "unavailable"}
	var lifetime, seconds int64
	knownViews, knownDuration := true, true
	for _, row := range rows {
		v, shared := row.History[0]
		if !shared {
			continue
		}
		r.LessonCount++
		if v == nil {
			knownViews = false
		} else {
			lifetime += *v
		}
		knownDuration = knownDuration && row.Seconds > 0
		seconds += row.Seconds
	}
	if knownViews {
		r.LifetimeViews = &lifetime
	}
	r.Views, r.CoveredDays, r.ActiveDays = trendPeriod(rows, 0, days)
	r.PreviousViews, r.PreviousCoveredDays, _ = trendPeriod(rows, days, days)
	if days == 0 {
		r.Views = r.LifetimeViews
	}
	if r.Views == nil {
		return r
	}
	n := *r.Views
	if knownDuration && seconds > 0 {
		rate := float64(n) * 3600 / float64(seconds)
		r.ViewsPerAudioHour = &rate
	}
	if r.ActiveDays > 0 {
		rate := float64(n) / float64(r.ActiveDays)
		r.ViewsPerActiveDay = &rate
	}
	if r.PreviousViews != nil && *r.PreviousViews > 0 {
		growth := 100 * float64(n-*r.PreviousViews) / float64(*r.PreviousViews)
		r.GrowthPct = &growth
	}
	switch {
	case days == 0:
		r.Status = "lifetime"
	case n == 0:
		r.Status = "inactive"
	case r.PreviousViews == nil:
		r.Status = "active"
	case n > *r.PreviousViews:
		r.Status = "rising"
	case n < *r.PreviousViews:
		r.Status = "declining"
	default:
		r.Status = "steady"
	}
	return r
}

// Zero measured views outrank an unavailable count. Break ties using
// lifetime totals, then stable IDs, never the order returned by SQLite.
func sortTrends(rows []TrendRow) {
	value := func(v *int64) int64 {
		if v == nil {
			return -1
		}
		return *v
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if value(a.Views) != value(b.Views) {
			return value(a.Views) > value(b.Views)
		}
		if value(a.LifetimeViews) != value(b.LifetimeViews) {
			return value(a.LifetimeViews) > value(b.LifetimeViews)
		}
		return a.ID < b.ID
	})
}
