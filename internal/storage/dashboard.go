package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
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
    SELECT account_id, run_id, course_id, title, visibility, level, remote_date,
           first_seen_at, observed_at AS last_sync_at
    FROM latest JOIN course_observations USING (account_id, run_id)
                JOIN courses USING (account_id, course_id)
    WHERE language = 'en'
), current_lessons AS (
    SELECT l.course_id, l.lesson_id, l.title, l.visibility, l.remote_date, l.views,
           l.chapter_position, l.duration_seconds, last_sync_at
    FROM current_courses JOIN lesson_observations l USING (account_id, run_id, course_id)
)`

const dashboardSync = dashboardCatalog + `,
last_attempt AS (
    SELECT * FROM attempts WHERE account_id = coalesce((SELECT account_id FROM latest), account_id)
    ORDER BY observed_at DESC, run_id DESC, account_id DESC LIMIT 1
)`

const syncFields = `
    'observed_at', (SELECT observed_at FROM latest),
    'observation_day', (SELECT observation_day FROM latest),
    'last_sync_at', (SELECT observed_at FROM last_attempt),
    'last_sync_status', (SELECT status FROM last_attempt)`

// DashboardSync returns only catalog run IDs, dates and status. The most recent
// attempt may be newer than the complete snapshot supplying the dashboard.
func (db *Store) DashboardSync(ctx context.Context) (string, error) {
	return db.run(ctx, dashboardSync+`
SELECT json_object(
    'run_id', (SELECT run_id FROM latest),
    'last_sync_id', (SELECT run_id FROM last_attempt),`+syncFields+`
);`)
}

const overviewQuery = `
SELECT json_object(` + syncFields + `,
    'courses', (SELECT count(*) FROM current_courses),
    'shared_courses', (SELECT count(*) FROM current_courses WHERE visibility = 'shared'),
    'private_courses', (SELECT count(*) FROM current_courses WHERE visibility = 'private'),
    'lessons', count(*),
    'shared_lessons', count(*) FILTER (WHERE visibility = 'shared'),
    'views', CASE WHEN count(*) = count(views) THEN sum(views) END
) FROM current_lessons`

// DashboardOverview reports independent course and lesson counts. A null
// total means at least one counter is missing or there are no lessons.
func (db *Store) DashboardOverview(ctx context.Context) (string, error) {
	return db.run(ctx, dashboardSync+overviewQuery+";")
}

// Before the first English catalog, show uploads only if the database identifies
// a single account. Keep attempts without a remote course or any synced lessons.
const dashboardLibrary = dashboardSync + `,
lesson_totals AS (
    SELECT course_id, count(*) AS lessons, json_group_array(lesson_id) AS lesson_ids,
           CASE WHEN count(*) = count(views) THEN sum(views) END AS views
    FROM current_lessons GROUP BY course_id
), local_uploads AS (
    SELECT u.attempt_id, u.course_id, u.title, u.visibility, u.started_at, u.finished_at,
           u.outcome, u.error_code, u.lesson_ids,
           nullif(trim(u.author), '') AS author, nullif(trim(u.source), '') AS source,
           -- UTC timestamps can have fractional seconds. Strip Z when sorting
           -- and truncate before date() can round across Singapore midnight.
           rtrim(u.started_at, 'Z') AS start_time,
           date(substr(u.started_at, 1, 19), '+8 hours') AS filter_day
    FROM upload_attempts u
    WHERE u.language = 'en' AND u.account_id = coalesce(
        (SELECT account_id FROM latest),
        (SELECT CASE WHEN count(*) = 1 THEN min(account_id) END FROM (
            SELECT account_id FROM sync_runs UNION SELECT account_id FROM upload_attempts
        ))
    )
), ranked_uploads AS (
    -- Resolve each optional field independently. A retry can lack metadata
    -- even when an earlier attempt recorded it.
    SELECT course_id, outcome,
           first_value(author) OVER (course ORDER BY author IS NULL, start_time DESC, attempt_id DESC) AS author,
           first_value(source) OVER (course ORDER BY source IS NULL, start_time DESC, attempt_id DESC) AS source,
           count(*) OVER course AS attempt_count,
           first_value(CASE WHEN outcome = 'succeeded' THEN finished_at END) OVER (
               course ORDER BY outcome = 'succeeded' DESC, rtrim(finished_at, 'Z') DESC
           ) AS uploaded_at,
           row_number() OVER (course ORDER BY start_time DESC, attempt_id DESC) AS rank
    FROM local_uploads WHERE course_id IS NOT NULL
    WINDOW course AS (PARTITION BY course_id)
), summaries AS (
    SELECT c.course_id, c.title, c.visibility, c.level, c.remote_date, c.first_seen_at,
           coalesce(l.lessons, 0) AS lessons, l.lesson_ids, l.views, c.last_sync_at, date(c.remote_date) AS filter_day,
           coalesce(m.author, u.author, m.inferred_author) AS author,
           coalesce(m.source, u.source, m.inferred_source) AS source,
           u.outcome, u.uploaded_at, coalesce(u.attempt_count, 0) AS attempt_count
    FROM current_courses c JOIN library_metadata m USING (account_id, run_id, course_id)
                           LEFT JOIN lesson_totals l USING (course_id)
                           LEFT JOIN ranked_uploads u ON u.course_id = c.course_id AND u.rank = 1
), uploads AS (
    SELECT u.attempt_id, u.course_id, u.title, u.visibility, u.started_at, u.finished_at,
           u.start_time, u.filter_day, u.outcome, u.error_code, c.last_sync_at, c.lessons,
           coalesce(u.author, c.author) AS author, coalesce(u.source, c.source) AS source,
           (SELECT json_group_array(value) FROM json_each(u.lesson_ids)
            WHERE type = 'integer' AND typeof(value) = 'integer' AND value > 0) AS lesson_ids
    FROM local_uploads u LEFT JOIN summaries c USING (course_id)
)`

const courseJSON = `json_object(
    'id', course_id, 'title', title, 'visibility', visibility, 'level', level,
    'remote_date', remote_date, 'first_seen_at', first_seen_at, 'lessons', lessons, 'views', views,
    'author', author, 'source', source, 'last_sync_at', last_sync_at,
    'attempt_count', attempt_count, 'outcome', outcome, 'uploaded_at', uploaded_at
)`

const uploadJSON = `json_object(
    'attempt_id', attempt_id, 'course_id', course_id, 'title', title, 'author', author,
    'source', source, 'visibility', visibility, 'started_at', started_at, 'finished_at', finished_at,
    'outcome', outcome, 'lesson_ids', json(lesson_ids), 'error_code', error_code,
    'last_sync_at', last_sync_at, 'lessons', lessons
)`

const lessonJSON = `json_object(
    'id', lesson_id, 'course_id', course_id, 'title', title, 'visibility', visibility,
    'remote_date', remote_date, 'views', views, 'chapter_position', chapter_position,
    'duration_seconds', duration_seconds, 'last_sync_at', last_sync_at
)`

// LibraryFilters selects a one-based page. Dates are inclusive LingQ course
// dates for Library and Singapore calendar days of attempt starts for Uploads.
type LibraryFilters struct {
	Query, Visibility, From, To, Source, Outcome string
	Page, PageSize                               int
}

// Filtered reports whether the request narrows the list beyond pagination.
func (f LibraryFilters) Filtered() bool {
	return f.Query != "" || f.Visibility != "" || f.From != "" || f.To != "" ||
		f.Source != "" || f.Outcome != ""
}

// Validate checks the same constraints for HTTP and direct storage callers.
func (f LibraryFilters) Validate() error {
	if f.Page < 1 || f.Page > 1000000 || f.PageSize < 1 || f.PageSize > 100 {
		return fmt.Errorf("invalid dashboard pagination")
	}
	for _, value := range []string{f.Query, f.Source} {
		if len(value) > 512 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return fmt.Errorf("invalid dashboard search text")
		}
	}
	switch f.Visibility {
	case "", "private", "shared", "unknown", "other":
	default:
		return fmt.Errorf("invalid dashboard visibility")
	}
	switch f.Outcome {
	case "", "running", "succeeded", "failed", "uncertain", "unknown":
	default:
		return fmt.Errorf("invalid upload outcome")
	}
	for _, day := range []string{f.From, f.To} {
		if day != "" {
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return fmt.Errorf("invalid dashboard date")
			}
		}
	}
	if f.To != "" && f.From > f.To {
		return fmt.Errorf("invalid dashboard date range")
	}
	return nil
}

// Encode free text as hex to keep SQLite shell commands and SQL syntax inert.
func (f LibraryFilters) where() string {
	literal := func(value string) string { return fmt.Sprintf("CAST(X'%x' AS TEXT)", value) }
	var terms []string
	if f.Query != "" {
		terms = append(terms, fmt.Sprintf(`(
            instr(lower(title), lower(%[1]s)) > 0 OR instr(lower(author), lower(%[1]s)) > 0
            OR CAST(course_id AS TEXT) = %[1]s
            OR EXISTS (SELECT 1 FROM json_each(lesson_ids) WHERE CAST(value AS TEXT) = %[1]s)
        )`, literal(f.Query)))
	}
	switch f.Visibility {
	case "other":
		terms = append(terms, "visibility NOT IN ('private', 'shared', 'unknown')")
	case "unknown":
		terms = append(terms, "(visibility IS NULL OR visibility = 'unknown')")
	case "private", "shared":
		terms = append(terms, "visibility = "+literal(f.Visibility))
	}
	for _, field := range []struct{ name, value string }{{"source", f.Source}, {"outcome", f.Outcome}} {
		switch field.value {
		case "":
		case "unknown":
			terms = append(terms, field.name+" IS NULL")
		default:
			terms = append(terms, field.name+" = "+literal(field.value))
		}
	}
	if f.From != "" {
		terms = append(terms, "filter_day >= "+literal(f.From))
	}
	if f.To != "" {
		terms = append(terms, "filter_day <= "+literal(f.To))
	}
	if len(terms) == 0 {
		return "1"
	}
	return strings.Join(terms, " AND ")
}

type libraryList struct {
	table, order, key, object, extra string
}

const courseOrder = "lessons = 0, title COLLATE NOCASE, course_id"

func (db *Store) libraryPage(ctx context.Context, f LibraryFilters, list libraryList) (string, error) {
	if err := f.Validate(); err != nil {
		return "", err
	}
	return db.run(ctx, dashboardLibrary+fmt.Sprintf(`,
sources AS (
    SELECT DISTINCT source FROM %s WHERE source IS NOT NULL ORDER BY source COLLATE NOCASE, source
), matches AS (
    SELECT * FROM %s WHERE %s
), page AS (
    SELECT * FROM matches ORDER BY %s LIMIT %d OFFSET %d
)
SELECT json_object(
    'page', %d, 'page_size', %d, 'total', (SELECT count(*) FROM matches),
    'sources', (SELECT json_group_array(source) FROM sources),
    'overview', (`+overviewQuery+`),
    %s'%s', json_group_array(%s)
) FROM page;`, list.table, list.table, f.where(), list.order, f.PageSize, (f.Page-1)*f.PageSize,
		f.Page, f.PageSize, list.extra, list.key, list.object))
}

// Library lists current courses, attaching the latest local outcome and the
// time of the most recent successful upload independently.
func (db *Store) Library(ctx context.Context, f LibraryFilters) (string, error) {
	return db.libraryPage(ctx, f, libraryList{
		table: "summaries", order: courseOrder,
		key: "courses", object: courseJSON,
	})
}

// DashboardCourses filters course titles and IDs, returning a stable page and total.
func (db *Store) DashboardCourses(ctx context.Context, query, visibility string, page, pageSize int) (string, error) {
	return db.Library(ctx, LibraryFilters{Query: query, Visibility: visibility, Page: page, PageSize: pageSize})
}

// Uploads lists recorded attempts, including failures without a remote ID.
func (db *Store) Uploads(ctx context.Context, f LibraryFilters) (string, error) {
	// Read the empty-state preview, overview and page in one snapshot so a
	// concurrent catalog import cannot switch accounts between them.
	preview := "'preview', json_array(), "
	if f.Page == 1 && !f.Filtered() {
		preview = `'preview', (SELECT json_group_array(` + courseJSON + `) FROM (
            SELECT * FROM summaries WHERE NOT EXISTS (SELECT 1 FROM local_uploads)
            ORDER BY ` + courseOrder + ` LIMIT 5
        )), `
	}
	return db.libraryPage(ctx, f, libraryList{
		table: "uploads", order: "start_time DESC, attempt_id DESC",
		key: "uploads", object: uploadJSON, extra: preview,
	})
}

// DashboardCourse returns the course, its owned lessons and recorded attempts.
// An empty string means the course is absent from the complete catalog.
func (db *Store) DashboardCourse(ctx context.Context, id int64) (string, error) {
	return db.courseDetail(ctx, id, "")
}

// CourseInspection adds the private local upload references to the HTML
// view only. The JSON API uses DashboardCourse and never selects paths.
func (db *Store) CourseInspection(ctx context.Context, id int64) (string, error) {
	return db.courseDetail(ctx, id, `
    'materials', (SELECT json_group_array(json_object(
        'attempt', m.attempt_id, 'kind', m.kind, 'position', m.position,
        'filename', m.filename, 'relative', m.relative_path))
        FROM upload_materials m JOIN latest USING(account_id)
        JOIN history h USING(attempt_id) WHERE m.kind <> 'text'),
    'pairings', (SELECT json_group_array(json_object(
        'attempt', attempt_id, 'position', position, 'heading', heading, 'lesson', lesson_id,
        'alignment', alignment, 'audio', audio_state, 'timestamp', timestamp_state))
        FROM (SELECT c.* FROM upload_chapters c JOIN latest USING(account_id)
              JOIN history h USING(attempt_id)
              ORDER BY h.start_time DESC, c.attempt_id DESC, c.position)),`)
}

func (db *Store) courseDetail(ctx context.Context, id int64, inspection string) (string, error) {
	return db.run(ctx, dashboardLibrary+fmt.Sprintf(`,
details AS (
    SELECT * FROM current_lessons WHERE course_id = %[1]d
    ORDER BY chapter_position IS NULL, chapter_position, lesson_id
), history AS (
    SELECT * FROM uploads WHERE course_id = %[1]d ORDER BY start_time DESC, attempt_id DESC
)
SELECT json_object(%[2]s
    'course', `+courseJSON+`,
    'upload_history', (SELECT CASE WHEN count(*) > 0 THEN json_group_array(`+uploadJSON+`) END FROM history),
    'lessons', (SELECT json_group_array(`+lessonJSON+`) FROM details)
) FROM summaries WHERE course_id = %[1]d;`, id, inspection))
}

// DashboardLesson returns one owned lesson or an empty string if absent.
func (db *Store) DashboardLesson(ctx context.Context, id int64) (string, error) {
	return db.run(ctx, dashboardCatalog+fmt.Sprintf(`
SELECT `+lessonJSON+` FROM current_lessons WHERE lesson_id = %d;`, id))
}
