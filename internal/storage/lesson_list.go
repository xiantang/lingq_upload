package storage

import (
	"context"
	"fmt"
)

// ValidateLessons checks the filters for the owned lesson list. Its "other"
// category includes unknown visibility to match the dashboard totals.
func (f LibraryFilters) ValidateLessons() error {
	if f.Visibility == "unknown" || f.Source != "" || f.Outcome != "" || f.From != "" || f.To != "" {
		return fmt.Errorf("unsupported lesson filter")
	}
	return f.Validate()
}

// DashboardLessons returns a page of owned lessons, their course names and the
// overview from a single complete English catalog. Visibility is per lesson.
func (db *Store) DashboardLessons(ctx context.Context, f LibraryFilters) (string, error) {
	return db.dashboardLessons(ctx, f, false)
}

// MissingAudioLessons lists private lessons in private courses with a known
// zero duration. Generation still requires checking the current LingQ audio.
func (db *Store) MissingAudioLessons(ctx context.Context, f LibraryFilters) (string, error) {
	return db.dashboardLessons(ctx, f, true)
}

func (db *Store) dashboardLessons(ctx context.Context, f LibraryFilters, missingOnly bool) (string, error) {
	if err := f.ValidateLessons(); err != nil {
		return "", err
	}
	where := "1"
	switch f.Visibility {
	case "private", "shared":
		where = "l.visibility = '" + f.Visibility + "'"
	case "other":
		where = "(l.visibility IS NULL OR l.visibility NOT IN ('private', 'shared'))"
	}
	const missing = "(l.visibility = 'private' AND c.visibility = 'private' AND l.duration_seconds = 0)"
	if missingOnly {
		where += " AND " + missing
	}
	if f.Query != "" {
		// Keep arbitrary search text out of SQLite shell syntax.
		query := fmt.Sprintf("CAST(X'%x' AS TEXT)", f.Query)
		where += fmt.Sprintf(` AND (
            instr(lower(l.title), lower(%[1]s)) > 0 OR instr(lower(c.title), lower(%[1]s)) > 0
            OR CAST(l.lesson_id AS TEXT) = %[1]s OR CAST(l.course_id AS TEXT) = %[1]s
        )`, query)
	}
	return db.run(ctx, dashboardSync+fmt.Sprintf(`,
matches AS (
    SELECT l.*, c.title AS course_title, coalesce(`+missing+`, 0) AS missing_audio
    FROM current_lessons l JOIN current_courses c USING (course_id)
    WHERE %s
), page AS (
    SELECT * FROM matches
    ORDER BY course_title COLLATE NOCASE, course_id, chapter_position IS NULL, chapter_position, lesson_id
    LIMIT %d OFFSET %d
)
SELECT json_object(
    'overview', (`+overviewQuery+`),
    'page', %d, 'page_size', %d, 'total', (SELECT count(*) FROM matches),
    'lesson_rows', json_group_array(json_set(`+lessonJSON+`,
        '$.course_title', course_title, '$.missing_audio', missing_audio))
) FROM page;`, where, f.PageSize, (f.Page-1)*f.PageSize, f.Page, f.PageSize))
}
