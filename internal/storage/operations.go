package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

// OperationsReport summarizes the current English catalog and its account.
// Nil view counters mean incomplete coverage. MonthlyRewards is in hundredths
// of a point and remains nil until the Singapore month has ledger entries.
type OperationsReport struct {
	CatalogSync
	ObservationDay   string `json:"observation_day"`
	Courses          int    `json:"courses"`
	SharedCourses    int    `json:"shared_courses"`
	PrivateCourses   int    `json:"private_courses"`
	UnknownCourses   int    `json:"unknown_courses"`
	OtherCourses     int    `json:"other_courses"`
	Lessons          int    `json:"lessons"`
	SharedLessons    int    `json:"shared_lessons"`
	PrivateLessons   int    `json:"private_lessons"`
	OtherLessons     int    `json:"other_lessons"`
	Views            *int64 `json:"views"`
	SharedViews      *int64 `json:"shared_views"`
	DailyViews       *int64 `json:"daily_views"`
	HasBaseline      bool   `json:"has_baseline"`
	CoveredLessons   int    `json:"covered_lessons"`
	PendingReviews   int    `json:"pending_reviews"`
	FailedUploads    int    `json:"failed_uploads"`
	UncertainUploads int    `json:"uncertain_uploads"`
	RewardMonth      string `json:"reward_month"`
	MonthlyRewards   *int64 `json:"monthly_rewards"`
	// DeclinedLessons counts shared lessons whose counter fell below the
	// previous complete day. DeclinedRows lists at most declinedLimit of them.
	DeclinedLessons int              `json:"declined_lessons"`
	DeclinedRows    []DeclinedLesson `json:"declined_rows"`
}

// DeclinedLesson is a shared lesson whose view counter decreased between the
// two compared snapshots. No cause is inferred.
type DeclinedLesson struct {
	CourseID    int64  `json:"course_id"`
	CourseTitle string `json:"course_title"`
	LessonID    int64  `json:"lesson_id"`
	Title       string `json:"title"`
	Before      int64  `json:"before"`
	After       int64  `json:"after"`
}

// declinedLimit bounds the declined lessons returned to the dashboard.
const declinedLimit = 100

// Select the prior day's last complete catalog before joining lessons. The
// total requires the same shared lessons in the same courses on both days.
var operationsQuery = dashboardLibrary + rightsCatalog + `,
previous AS (
    SELECT a.account_id, a.run_id
    FROM attempts a JOIN latest l USING (account_id)
    WHERE a.status = 'complete' AND a.observation_day = date(l.observation_day, '-1 day')
    ORDER BY a.observed_at DESC, a.run_id DESC LIMIT 1
), prior_lessons AS (
    SELECT course_id, lesson_id, views
    FROM previous JOIN lesson_observations USING (account_id, run_id)
                  JOIN courses USING (account_id, course_id)
    WHERE language = 'en' AND visibility = 'shared'
), daily AS (
    SELECT c.course_id, c.lesson_id, c.title, c.views, p.views AS before,
           CASE WHEN c.views >= p.views THEN c.views - p.views END AS delta
    FROM current_lessons c LEFT JOIN prior_lessons p USING (course_id, lesson_id)
    WHERE c.visibility = 'shared'
), declined AS (
    SELECT * FROM daily WHERE views < before
)
SELECT json_object(
    'report', json_patch((` + overviewQuery + `), json_object(
        'unknown_courses', (SELECT count(*) FROM current_courses WHERE visibility IS NULL OR visibility = 'unknown'),
        'private_lessons', (SELECT count(*) FROM current_lessons WHERE visibility = 'private'),
        'shared_views', CASE WHEN count(views) = count(*) THEN sum(views) END,
        'daily_views', CASE WHEN count(delta) = count(*) AND count(*) = (SELECT count(*) FROM prior_lessons)
                            THEN sum(delta) END,
        'covered_lessons', count(delta),
        'reward_month', strftime('%Y-%m', 'now', '+8 hours'),
        'failed_uploads', (SELECT count(*) FROM local_uploads WHERE outcome = 'failed'),
        'uncertain_uploads', (SELECT count(*) FROM local_uploads WHERE outcome = 'uncertain'),
        'declined_lessons', (SELECT count(*) FROM declined),
        'declined_rows', (
            SELECT json_group_array(json_object(
                'course_id', d.course_id, 'course_title', coalesce(cc.title, ''),
                'lesson_id', d.lesson_id, 'title', coalesce(d.title, ''),
                'before', d.before, 'after', d.views
            ))
            FROM (SELECT * FROM declined ORDER BY before - views DESC, course_id, lesson_id
                  LIMIT ` + strconv.Itoa(declinedLimit) + `) d
            LEFT JOIN current_courses cc USING (course_id)
        )
    )),
    'baseline', EXISTS (SELECT 1 FROM previous),
    'inventory', ` + rightsInventory + `,
    'transactions', (
        SELECT json_group_array(json_object(
            'OccurredAt', occurred_at, 'Kind', kind, 'AmountHundredths', amount_hundredths
        ))
        FROM point_transactions JOIN sync_runs USING (account_id, run_id)
        WHERE account_id = (SELECT account_id FROM latest) AND status = 'complete'
    )
) FROM daily;`

// Operations reads the catalog, attempts, review inventory and points in one
// SQLite snapshot. Raw reviews and ledger rows never leave the storage layer.
func (db *Store) Operations(ctx context.Context) (OperationsReport, error) {
	raw, err := db.run(ctx, operationsQuery)
	if err != nil {
		return OperationsReport{}, fmt.Errorf("read dashboard operations: %w", err)
	}
	var snapshot struct {
		Report       OperationsReport
		Baseline     int
		Inventory    []RightsCourse
		Transactions []Transaction
	}
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return OperationsReport{}, fmt.Errorf("decode dashboard operations: %w", err)
	}
	rights := RightsReport{Courses: snapshot.Inventory}
	if err := rights.summarize(); err != nil {
		return OperationsReport{}, err
	}
	report := snapshot.Report
	report.PendingReviews = rights.PendingCourses
	report.OtherCourses = report.Courses - report.SharedCourses - report.PrivateCourses - report.UnknownCourses
	report.OtherLessons = report.Lessons - report.SharedLessons - report.PrivateLessons
	report.HasBaseline = snapshot.Baseline != 0
	report.MonthlyRewards, err = monthlyRewards(snapshot.Transactions, report.RewardMonth)
	if err != nil {
		return OperationsReport{}, err
	}
	return report, nil
}

func monthlyRewards(rows []Transaction, month string) (*int64, error) {
	var period RevenuePeriod
	remaining := int64(math.MaxInt64)
	for _, row := range rows {
		key, err := transactionMonth(row.OccurredAt)
		if err != nil {
			return nil, err
		}
		if key != month {
			continue
		}
		if !reserve(&remaining, row.AmountHundredths) {
			return nil, fmt.Errorf("point ledger overflow")
		}
		period.record(row, classification{})
	}
	if period.Transactions == 0 {
		return nil, nil
	}
	return &period.Rewards, nil
}
