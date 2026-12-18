package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// CatalogAccount identifies the account in the latest complete English
// snapshot, even when its course list is empty. Never infer it from uploads.
func (db *Store) CatalogAccount(ctx context.Context) (int64, error) {
	raw, err := db.run(ctx, dashboardCatalog+" SELECT account_id FROM latest;")
	if err != nil {
		return 0, fmt.Errorf("read catalog account: %w", err)
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("missing complete English catalog")
	}
	return id, nil
}

// Publication pins one course, its ordered lessons and rights decision to one
// complete English snapshot. These are observed fields, without inferred source
// or author. Callers must check the decision and revalidate remotely before
// sharing. The returned review contains private evidence.
func (db *Store) Publication(ctx context.Context, id int64) (Batch, RightsCourse, error) {
	if id <= 0 {
		return Batch{}, RightsCourse{}, errors.New("expected a positive course ID")
	}
	const query = dashboardCatalog + rightsReviewable + `
SELECT json_object(
    'AccountID', c.account_id, 'RunID', c.run_id,
    'ObservedAt', (SELECT observed_at FROM latest),
    'CatalogLanguage', 'en', 'Status', 'complete',
    'Courses', json_array(json_object(
        'ID', c.course_id, 'Language', 'en', 'Title', c.title, 'Visibility', c.visibility,
        'RemoteDate', c.remote_date, 'Level', c.level, 'Tags', json(c.tags),
        'Author', c.author, 'Source', c.source)),
    'Lessons', (SELECT json_group_array(json_object(
        'ID', lesson_id, 'CourseID', course_id, 'Title', title, 'Visibility', visibility,
        'RemoteDate', remote_date, 'Views', views, 'DurationSeconds', duration_seconds,
        'ChapterPosition', chapter_position))
        FROM (SELECT * FROM current_lessons WHERE course_id = c.course_id
              ORDER BY chapter_position IS NULL, chapter_position, lesson_id)),
    'TimedAudio', EXISTS(SELECT 1 FROM current_lessons
                         WHERE course_id = c.course_id AND duration_seconds > 0),
    'Materials', (SELECT json_group_array(DISTINCT m.kind)
                  FROM upload_attempts u JOIN upload_materials m USING (account_id, attempt_id)
                  WHERE u.account_id = c.account_id AND u.course_id = c.course_id
                    AND u.language = 'en' AND m.kind IN ('audio','cover')),
    'Review', ` + rightsCourseJSON + `
) FROM (
    SELECT r.*, o.level, o.tags, o.author, o.source
    FROM reviewable r JOIN course_observations o USING (account_id, run_id, course_id)
    WHERE r.course_id = %d
) c;`
	raw, err := db.run(ctx, fmt.Sprintf(query, id))
	if err != nil {
		return Batch{}, RightsCourse{}, fmt.Errorf("read course for publication: %w", err)
	}
	if raw == "" {
		return Batch{}, RightsCourse{}, errors.New("course missing from current English catalog")
	}
	var snapshot struct {
		Batch
		Review     RightsCourse
		TimedAudio int
		Materials  []string
	}
	if json.Unmarshal([]byte(raw), &snapshot) != nil || len(snapshot.Courses) != 1 ||
		snapshot.Courses[0].ID != id || snapshot.Review.ID != id || snapshot.AccountID <= 0 {
		return Batch{}, RightsCourse{}, errors.New("invalid publication snapshot")
	}
	if err := snapshot.Review.summarize(); err != nil {
		return Batch{}, RightsCourse{}, fmt.Errorf("check publication rights: %w", err)
	}
	snapshot.Review.HasAudio = snapshot.TimedAudio != 0 || slices.Contains(snapshot.Materials, "audio")
	snapshot.Review.HasCover = slices.Contains(snapshot.Materials, "cover")
	return snapshot.Batch, snapshot.Review, nil
}
