package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
)

// ChapterReport covers courses with at least one currently shared English lesson.
type ChapterReport struct {
	Days        int             `json:"days"`
	AsOf        string          `json:"as_of"`
	Start       string          `json:"start"`
	CoveredDays int             `json:"covered_days"`
	Courses     []ChapterCourse `json:"courses"`
}

// ChapterCourse compares chapter traffic. Ratio expresses last views divided by first views.
type ChapterCourse struct {
	ID       int64        `json:"id"`
	Title    string       `json:"title"`
	Chapters []ChapterRow `json:"chapters"`
	Ratio    *float64     `json:"ratio"`
	Warnings []string     `json:"warnings"`
}

// ChapterRow retains the observed position and counter independently. Either can be unknown.
type ChapterRow struct {
	ID         int64  `json:"id"`
	Position   *int64 `json:"position"`
	Title      string `json:"title"`
	Visibility string `json:"visibility"`
	Views      *int64 `json:"views"`
}

type chapterInput struct {
	ChapterRow
	CourseID                   int64
	CourseTitle                string
	Unknown, Changed, Unshared int
	History                    map[int]*int64
}

// Keep disappeared and private lessons in the history. Filtering them out
// could silently turn an interior lesson into the first or last chapter.
const chapterQuery = trendDays + `,
history AS (
    SELECT course_id, lesson_id,
           max(title) FILTER (WHERE age=0) AS title,
           max(visibility) FILTER (WHERE age=0) AS visibility,
           max(chapter_position) FILTER (WHERE age=0) AS position,
           count(chapter_position) < count(*) AS unknown,
           count(DISTINCT chapter_position) > 1 AS changed,
           max(visibility IS NOT 'shared') AS unshared,
           json_group_object(age, views) AS counters
    FROM days JOIN lesson_observations USING (account_id, run_id)
    WHERE course_id IN (SELECT course_id FROM current_lessons WHERE visibility='shared')
    GROUP BY course_id, lesson_id
)
SELECT json_object(
    'AsOf', (SELECT observation_day FROM latest),
    'Start', (SELECT date(observation_day, '+1 day', '-%[1]d days') FROM latest WHERE %[1]d > 0),
    'CoveredDays', (SELECT count(*) FROM days d JOIN days b ON b.age=d.age+1),
    'Samples', (SELECT count(*) FROM days),
    'Rows', (SELECT json_group_array(json_object(
        'ID', h.lesson_id, 'CourseID', h.course_id, 'CourseTitle', c.title,
        'Title', h.title, 'Visibility', h.visibility, 'Position', h.position,
        'Unknown', h.unknown, 'Changed', h.changed, 'Unshared', h.unshared,
        'History', json(h.counters)
    )) FROM history h JOIN current_courses c USING (course_id))
);`

// Chapters reports per-lesson deltas for a common window, or cumulative
// counters at the latest complete snapshot when days is zero.
func (db *Store) Chapters(ctx context.Context, days int) (ChapterReport, error) {
	r := ChapterReport{Days: days, Courses: []ChapterCourse{}}
	switch days {
	case 0, 1, 7, 30, 90:
	default:
		return r, fmt.Errorf("unsupported chapter window %d", days)
	}
	raw, err := db.run(ctx, fmt.Sprintf(chapterQuery, days))
	if err != nil {
		return r, fmt.Errorf("read chapter snapshots: %w", err)
	}
	var input struct {
		AsOf, Start          string
		CoveredDays, Samples int
		Rows                 []chapterInput
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return r, fmt.Errorf("decode chapter snapshots: %w", err)
	}
	r.AsOf, r.Start, r.CoveredDays = input.AsOf, input.Start, input.CoveredDays
	byCourse := make(map[int64][]chapterInput)
	for _, row := range input.Rows {
		byCourse[row.CourseID] = append(byCourse[row.CourseID], row)
	}
	for _, rows := range byCourse {
		r.Courses = append(r.Courses, chapterSummary(rows, days, input.Samples))
	}
	sort.Slice(r.Courses, func(i, j int) bool {
		a, b := r.Courses[i], r.Courses[j]
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
	return r, nil
}

func chapterSummary(rows []chapterInput, days, samples int) ChapterCourse {
	c := ChapterCourse{ID: rows[0].CourseID, Title: rows[0].CourseTitle, Warnings: []string{}}
	positions := make(map[int64]bool)
	var missing, unknown, changed, private, incomplete bool
	for _, row := range rows {
		missing = missing || len(row.History) != samples
		latest, current := row.History[0]
		if !current {
			continue
		}
		unknown = unknown || row.Unknown != 0
		changed = changed || row.Changed != 0
		if p := row.Position; p != nil {
			unknown = unknown || positions[*p]
			missing = missing || *p < 1 || *p > int64(len(rows))
			positions[*p] = true
		}
		if row.Unshared != 0 {
			private = true
		} else {
			row.Views = latest
			if days > 0 {
				row.Views, _, _ = trendPeriod([]trendInput{{History: row.History}}, 0, days)
			}
			incomplete = incomplete || row.Views == nil
		}
		c.Chapters = append(c.Chapters, row.ChapterRow)
	}
	// IDs only break ties for display. Missing or duplicate positions prevent ratios.
	sort.Slice(c.Chapters, func(i, j int) bool {
		a, b := c.Chapters[i], c.Chapters[j]
		if (a.Position == nil) != (b.Position == nil) {
			return a.Position != nil
		}
		if a.Position != nil && *a.Position != *b.Position {
			return *a.Position < *b.Position
		}
		return a.ID < b.ID
	})
	n := len(c.Chapters)
	if n < 2 {
		c.Warnings = append(c.Warnings, "single_lesson")
	}
	if unknown {
		c.Warnings = append(c.Warnings, "order_unknown")
	}
	if changed {
		c.Warnings = append(c.Warnings, "order_changed")
	}
	if missing {
		c.Warnings = append(c.Warnings, "missing_chapters")
	}
	if private {
		c.Warnings = append(c.Warnings, "not_shared")
	}
	if incomplete {
		c.Warnings = append(c.Warnings, "incomplete_window")
	}
	if len(c.Warnings) > 0 {
		return c
	}
	first, last := *c.Chapters[0].Views, *c.Chapters[n-1].Views
	if first == 0 {
		c.Warnings = append(c.Warnings, "zero_first")
		return c
	}
	if first < 20 {
		c.Warnings = append(c.Warnings, "low_sample")
	}
	ratio := float64(last) / float64(first)
	c.Ratio = &ratio
	if last > first {
		c.Warnings = append(c.Warnings, "above_one")
	}
	return c
}
