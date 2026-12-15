package storage

import (
	"context"
	"fmt"
)

// Pin every query to a single complete English catalog. An empty catalog is
// meaningful, and failed retries must not replace the last complete snapshot.
const dashboardCatalog = `PRAGMA query_only=ON;
WITH attempts AS (
    SELECT account_id, run_id, observed_at, observation_day, status
    FROM sync_runs JOIN run_languages USING (account_id, run_id)
    WHERE language = 'en'
), latest AS (
    SELECT * FROM attempts WHERE status = 'complete'
    ORDER BY observed_at DESC, run_id DESC, account_id DESC LIMIT 1
), current_courses AS (
    SELECT account_id, run_id, course_id, title, visibility, level, remote_date, first_seen_at
    FROM latest JOIN course_observations USING (account_id, run_id)
                JOIN courses USING (account_id, course_id)
    WHERE language = 'en'
), current_lessons AS (
    SELECT l.course_id, l.lesson_id, l.title, l.visibility, l.remote_date, l.views
    FROM current_courses JOIN lesson_observations l USING (account_id, run_id, course_id)
)`

// DashboardOverview reports independent course and lesson counts. A null
// total means at least one counter is missing or there are no lessons.
func (db *Store) DashboardOverview(ctx context.Context) (string, error) {
	return db.run(ctx, dashboardCatalog+`,
last_attempt AS (
    SELECT * FROM attempts WHERE account_id = coalesce((SELECT account_id FROM latest), account_id)
    ORDER BY observed_at DESC, run_id DESC, account_id DESC LIMIT 1
)
SELECT json_object(
    'observed_at', (SELECT observed_at FROM latest),
    'observation_day', (SELECT observation_day FROM latest),
    'last_sync_at', (SELECT observed_at FROM last_attempt),
    'last_sync_status', (SELECT status FROM last_attempt),
    'courses', (SELECT count(*) FROM current_courses),
    'shared_courses', (SELECT count(*) FROM current_courses WHERE visibility = 'shared'),
    'private_courses', (SELECT count(*) FROM current_courses WHERE visibility = 'private'),
    'lessons', count(*),
    'shared_lessons', count(*) FILTER (WHERE visibility = 'shared'),
    'views', CASE WHEN count(*) = count(views) THEN sum(views) END
) FROM current_lessons;`)
}

const dashboardSummaries = dashboardCatalog + `,
lesson_totals AS (
    SELECT course_id, count(*) AS lessons, CASE WHEN count(*) = count(views) THEN sum(views) END AS views
    FROM current_lessons GROUP BY course_id
), summaries AS (
    SELECT course_id, title, visibility, lessons IS NULL AS empty_course, json_object(
        'id', course_id, 'title', title, 'visibility', visibility, 'level', level,
        'remote_date', remote_date, 'first_seen_at', first_seen_at,
        'lessons', coalesce(lessons, 0), 'views', views
    ) AS course
    FROM current_courses LEFT JOIN lesson_totals USING (course_id)
)`

// DashboardCourses filters course titles and IDs, returning a stable page and total.
func (db *Store) DashboardCourses(ctx context.Context, query, visibility string, page, pageSize int) (string, error) {
	if page < 1 || page > 1000000 || pageSize < 1 || pageSize > 100 {
		return "", fmt.Errorf("invalid dashboard pagination")
	}
	filter := "1"
	switch visibility {
	case "":
	case "private", "shared":
		filter = "visibility = '" + visibility + "'"
	case "unknown":
		filter = "visibility IS NULL"
	case "other":
		filter = "visibility NOT IN ('private', 'shared')"
	default:
		return "", fmt.Errorf("invalid dashboard visibility")
	}
	// Encode user-provided search text as a literal blob for the SQLite CLI.
	return db.run(ctx, dashboardSummaries+fmt.Sprintf(`,
matches AS (
    SELECT * FROM summaries WHERE %s AND (
        instr(lower(title), lower(CAST(X'%x' AS TEXT))) > 0 OR CAST(course_id AS TEXT) = CAST(X'%x' AS TEXT)
    )
), page AS (
    SELECT course FROM matches ORDER BY empty_course, title COLLATE NOCASE, course_id LIMIT %d OFFSET %d
)
SELECT json_object(
    'page', %d, 'page_size', %d, 'total', (SELECT count(*) FROM matches),
    'courses', json_group_array(json(course))
) FROM page;`, filter, query, query, pageSize, (page-1)*pageSize, page, pageSize))
}

// DashboardCourse returns an empty string if the course is missing. Catalog
// observation dates are not upload attempts, which are currently unavailable.
func (db *Store) DashboardCourse(ctx context.Context, id int64) (string, error) {
	return db.run(ctx, dashboardSummaries+fmt.Sprintf(`,
details AS (
    SELECT * FROM current_lessons WHERE course_id = %d ORDER BY lesson_id
)
SELECT json_object(
    'course', json(course), 'upload_history', NULL,
    'lessons', (SELECT json_group_array(json_object(
        'id', lesson_id, 'title', title, 'visibility', visibility,
        'remote_date', remote_date, 'views', views
    )) FROM details)
) FROM summaries WHERE course_id = %d;`, id, id))
}
