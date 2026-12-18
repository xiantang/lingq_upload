package storage

import (
	"context"
	"encoding/json"
	"fmt"
)

// GradedCheck combines a title-specific public search with an independently
// confirmed private upload. An empty Result means no current public check.
type GradedCheck struct {
	Title, Result, CheckedAt                        string
	PublicCourseID, PublicLessonID, PrivateCourseID int64
}

// Match the first relative path component exactly, even for slugs too long
// to appear verbatim in a candidate ID. Only complete, private chapters
// qualify. A late timestamp failure can leave a verified upload uncertain
// even after all timestamps have been reconciled as generated.
const gradedChecksQuery = dashboardCatalog + `,
books AS (
    SELECT entry ->> '$.source_url' AS source_url, entry ->> '$.metadata.title' AS title
    FROM discovery_history h
    WHERE h.source IN ('englishereader', 'storybookscanada') AND h.snapshot_id = (
        SELECT snapshot_id FROM discovery_history
        WHERE candidate_id = h.candidate_id
        ORDER BY retrieved_at DESC, window_key DESC, enriched_at DESC LIMIT 1
    )
), private_epubs AS (
    SELECT CASE WHEN u.source = 'Storybooks Canada'
           THEN 'https://storybookscanada.ca/stories/en/' ||
                substr(m.relative_path, length('storybookscanada-') + 1, 4) || '/'
           ELSE 'https://english-e-reader.net/book/' ||
                substr(m.relative_path, 1, instr(m.relative_path, '/') - 1)
           END AS source_url,
           u.course_id, u.started_at, u.attempt_id
    FROM current_courses c
    JOIN upload_attempts u USING (account_id, course_id)
    JOIN upload_materials m USING (account_id, attempt_id)
    JOIN upload_chapters h USING (account_id, attempt_id)
    LEFT JOIN current_lessons l ON l.course_id = c.course_id AND l.lesson_id = h.lesson_id
                               AND l.visibility = 'private'
    WHERE c.visibility = 'private' AND u.visibility = 'private' AND u.language = 'en'
      AND u.outcome IN ('succeeded', 'uncertain')
      AND m.kind = 'epub' AND (lower(u.source) = 'english-e-reader'
           OR (u.source = 'Storybooks Canada'
               AND m.relative_path GLOB 'storybookscanada-[0-9][0-9][0-9][0-9]/*'))
      AND instr(m.relative_path, '/') > 1 AND instr(m.relative_path, char(0)) = 0
      AND instr(m.relative_path, '\') = 0 AND m.relative_path NOT GLOB '*/.*'
      AND m.relative_path NOT GLOB '*//*' AND m.relative_path NOT GLOB '*/'
    GROUP BY u.account_id, u.attempt_id
    HAVING count(*) = max(h.position) AND count(*) = count(l.lesson_id)
       AND (u.source <> 'Storybooks Canada' OR count(*) = 1)
       AND min(h.audio_state = 'confirmed') = 1
       AND (u.outcome = 'succeeded' OR max(h.timestamp_state IN ('failed', 'uncertain')) = 1
            OR min(h.timestamp_state = 'generated') = 1)
), uploads AS (
    SELECT source_url, course_id, row_number() OVER (
        PARTITION BY source_url ORDER BY rtrim(started_at, 'Z') DESC, attempt_id DESC
    ) AS priority FROM private_epubs
)
SELECT json_group_object(b.source_url, json_object(
    'Title', b.title, 'Result', g.result, 'CheckedAt', g.checked_at,
    'PublicCourseID', g.public_course_id, 'PublicLessonID', g.public_lesson_id,
    'PrivateCourseID', u.course_id
))
FROM books b
LEFT JOIN graded_catalog_checks g USING (source_url, title)
LEFT JOIN uploads u ON u.source_url = b.source_url AND u.priority = 1
WHERE g.result IS NOT NULL OR u.course_id IS NOT NULL;`

// GradedChecks returns checks and confirmed private courses keyed by the
// current graded-reader discovery URL. Private courses are scoped to the
// latest complete English catalog, including an explicitly empty catalog.
func (db *Store) GradedChecks(ctx context.Context) (map[string]GradedCheck, error) {
	raw, err := db.run(ctx, gradedChecksQuery)
	if err != nil {
		return nil, fmt.Errorf("read graded catalog checks: %w", err)
	}
	var checks map[string]GradedCheck
	if err := json.Unmarshal([]byte(raw), &checks); err != nil {
		return nil, fmt.Errorf("decode graded catalog checks: %w", err)
	}
	return checks, nil
}
