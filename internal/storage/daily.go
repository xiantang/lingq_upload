package storage

import (
	"context"
	"fmt"
	"regexp"
)

var languageCode = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

// Daily returns a JSON array of lesson snapshots for one account and language.
// Each Singapore day uses the last complete catalog for that language. A change
// in visibility indicates when it was observed, not when it took effect.
func (db *Store) Daily(ctx context.Context, accountID int64, language string) (string, error) {
	if accountID <= 0 || !languageCode.MatchString(language) {
		return "", fmt.Errorf("daily report requires a positive account ID and a language code")
	}
	// Choose a single run before joining its lessons. Picking the latest row
	// per lesson would resurrect lessons removed by a later same-day sync.
	sql := fmt.Sprintf(`.mode json
WITH catalogs AS (
    SELECT r.account_id, r.run_id, r.observed_at, r.observation_day,
           row_number() OVER (
               PARTITION BY r.observation_day ORDER BY r.observed_at DESC, r.run_id DESC
           ) AS rank
    FROM sync_runs AS r
    JOIN run_languages AS scope USING (account_id, run_id)
    WHERE r.account_id = %d AND r.status = 'complete' AND scope.language = '%s'
), history AS (
    SELECT observation_day, observed_at, course_id, lesson_id, visibility, views,
           lag(observation_day) OVER lesson AS previous_day,
           lag(visibility) OVER lesson AS previous_visibility,
           lag(views) OVER lesson AS previous_views
    FROM catalogs
    JOIN lesson_observations USING (account_id, run_id)
    JOIN courses USING (account_id, course_id)
    WHERE rank = 1 AND language = '%s'
    WINDOW lesson AS (PARTITION BY lesson_id ORDER BY observation_day)
), classified AS (
    SELECT *, CASE
        WHEN previous_day IS NULL THEN 'baseline'
        WHEN date(previous_day, '+1 day') != observation_day THEN 'gap'
        WHEN views IS NULL OR previous_views IS NULL THEN 'unavailable'
        WHEN views < previous_views THEN 'reset'
        ELSE 'ok'
    END AS delta_status
    FROM history
)
SELECT observation_day, observed_at, course_id, lesson_id, visibility,
       previous_visibility, previous_day, visibility != previous_visibility AS visibility_changed,
       views, CASE WHEN delta_status = 'ok' THEN views - previous_views END AS view_delta,
       delta_status
FROM classified
ORDER BY observation_day, lesson_id;`, accountID, language, language)

	out, err := db.run(ctx, sql)
	if err != nil {
		return "", fmt.Errorf("query daily lesson observations: %w", err)
	}
	if out == "" {
		return "[]", nil
	}
	return out, nil
}
