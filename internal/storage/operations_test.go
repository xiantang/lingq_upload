package storage

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func readOperations(t *testing.T, db *Store) OperationsReport {
	t.Helper()
	r, err := db.Operations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOperationsScopeAndTotals(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	reader, err := OpenReadOnly(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	empty := readOperations(t, reader)
	if empty.ObservedAt != "" || empty.Views != nil || empty.DailyViews != nil ||
		empty.SharedViews != nil || empty.MonthlyRewards != nil || empty.PendingReviews != 0 {
		t.Fatalf("empty database: %+v", empty)
	}
	const attempts = `INSERT INTO upload_attempts
	    (account_id, attempt_id, language, course_id, title, visibility, started_at, finished_at, outcome)
	    VALUES `
	checkSQL(t, db, attempts+`
	    (1,'a','en',10,'A','private','2026-01-01','2026-01-01','failed'),
	    (1,'b','en',10,'A','private','2026-01-01','2026-01-01','failed'),
	    (1,'c','en',10,'A','private','2026-01-01','2026-01-01','succeeded'),
	    (1,'d','en',NULL,'B','private','2026-01-01','2026-01-01','failed'),
	    (1,'e','en',NULL,'B','private','2026-01-01','2026-01-01','uncertain'),
	    (1,'f','fr',10,'A','private','2026-01-01','2026-01-01','failed');`, "")
	if got := readOperations(t, reader); got.FailedUploads != 3 || got.UncertainUploads != 1 {
		t.Fatalf("before first sync: %+v", got)
	}
	checkSQL(t, db, attempts+`
	    (2,'a','en',10,'A','private','2026-01-01','2026-01-01','failed');`, "")
	if got := readOperations(t, reader); got.FailedUploads != 0 || got.UncertainUploads != 0 {
		t.Fatalf("ambiguous account: %+v", got)
	}

	b := sample()
	b.Transactions = []Transaction{
		{ID: 1, OccurredAt: empty.RewardMonth + "-01", Kind: "RW", AmountHundredths: 875},
		{ID: 2, OccurredAt: empty.RewardMonth + "-02", Kind: "CH", AmountHundredths: -100},
	}
	importBatch := func(b Batch) {
		t.Helper()
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	other := b
	other.AccountID = 2
	other.ObservedAt = b.ObservedAt.Add(-24 * time.Hour)
	other.Lessons = []Lesson{trendLesson(21, 1)}
	importBatch(other)
	b.Courses = append(b.Courses,
		Course{ID: 11, Language: "en", Title: "Private", Visibility: "private"},
		Course{ID: 12, Language: "en", Title: "Unknown"},
		Course{ID: 13, Language: "fr", Title: "French", Visibility: "shared"},
		Course{ID: 14, Language: "en", Title: "Unknown", Visibility: "unknown"},
		Course{ID: 15, Language: "en", Title: "Other", Visibility: "external"})
	shared := trendLesson(21, 12)
	shared.CourseID = 11
	b.Lessons = append(b.Lessons, shared, Lesson{ID: 22, CourseID: 11, Visibility: "pending"})
	importBatch(b)
	b.RunID = "retry"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	importBatch(b)
	b.RunID, b.CatalogLanguage, b.Status = "failed", "en", "failed"
	b.Courses = nil
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	importBatch(b)
	other.Status, other.CatalogLanguage, other.RunID = "partial", "en", "later"
	other.ObservedAt = b.ObservedAt.Add(time.Hour)
	importBatch(other)
	r := readOperations(t, reader)
	if r.Courses != 5 || r.SharedCourses != 1 || r.PrivateCourses != 1 || r.UnknownCourses != 2 || r.OtherCourses != 1 ||
		r.Lessons != 3 || r.SharedLessons != 1 || r.PrivateLessons != 1 || r.OtherLessons != 1 ||
		r.FailedUploads != 3 || r.UncertainUploads != 1 || r.PendingReviews != 2 ||
		r.Views != nil || r.SharedViews == nil || *r.SharedViews != 12 ||
		r.HasBaseline || r.DailyViews != nil || r.MonthlyRewards == nil || *r.MonthlyRewards != 875 ||
		r.LastSyncStatus != "failed" || r.LastSyncAt <= r.ObservedAt || r.ObservationDay != "2026-01-02" {
		t.Fatalf("mixed catalog, ledger or attempt totals: %+v", r)
	}
}

func TestOperationsDailyCoverage(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, trendLesson(1, 1))
	addTrendDay(t, db, 3, trendLesson(1, 10), trendLesson(2, 20))
	if got := readOperations(t, db); got.HasBaseline || got.DailyViews != nil {
		t.Fatalf("gap: %+v", got)
	}
	// A second complete snapshot on the baseline day supersedes the first.
	b := sample()
	b.ObservedAt = time.Date(2026, 1, 3, 15, 59, 0, 0, time.UTC)
	b.Lessons = []Lesson{trendLesson(1, 12), trendLesson(2, 21)}
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	addTrendDay(t, db, 4, trendLesson(1, 13), trendLesson(2, 24))
	r := readOperations(t, db)
	if !r.HasBaseline || r.CoveredLessons != 2 || r.DailyViews == nil || *r.DailyViews != 4 ||
		r.Views == nil || *r.Views != 37 {
		t.Fatalf("complete day: %+v", r)
	}
	addTrendDay(t, db, 5, trendLesson(1, 13), trendLesson(2, 24))
	if got := readOperations(t, db); got.DailyViews == nil || *got.DailyViews != 0 {
		t.Fatalf("measured zero: %+v", got)
	}
	addTrendDay(t, db, 6, trendLesson(1, 14), trendLesson(2, 1))
	if got := readOperations(t, db); got.CoveredLessons != 1 || got.DailyViews != nil ||
		got.DeclinedLessons != 1 || len(got.DeclinedRows) != 1 ||
		got.DeclinedRows[0] != (DeclinedLesson{CourseID: 10, CourseTitle: "Luke's Podcast\n.quit", LessonID: 2,
			Title: "Chapter 2", Before: 24, After: 1}) {
		t.Fatalf("reset: %+v", got)
	}
	addTrendDay(t, db, 7, trendLesson(1, 15))
	if got := readOperations(t, db); got.CoveredLessons != 1 || got.DailyViews != nil ||
		got.DeclinedLessons != 0 || len(got.DeclinedRows) != 0 {
		t.Fatalf("removed lesson: %+v", got)
	}
	missing := trendLesson(1, 16)
	missing.Views = nil
	addTrendDay(t, db, 8, missing)
	if got := readOperations(t, db); got.Views != nil || got.SharedViews != nil || got.DailyViews != nil {
		t.Fatalf("missing counter: %+v", got)
	}
}

func TestOperationsDeclinedLessons(t *testing.T) {
	db := openTestStore(t)
	var before, after []Lesson
	for id := int64(1); id <= declinedLimit+5; id++ {
		before = append(before, trendLesson(id, 1000))
		after = append(after, trendLesson(id, 1000-id))
	}
	private := trendLesson(900, 50)
	private.Visibility = "private"
	before = append(before, private, trendLesson(901, 5))
	private.Views = new(int64)
	unknown := trendLesson(901, 0)
	unknown.Views = nil
	after = append(after, private, unknown, trendLesson(902, 0))
	addTrendDay(t, db, 1, before...)
	addTrendDay(t, db, 2, after...)
	r := readOperations(t, db)
	if r.DailyViews != nil || r.DeclinedLessons != declinedLimit+5 || len(r.DeclinedRows) != declinedLimit {
		t.Fatalf("declined totals: %d rows of %d, daily %v", len(r.DeclinedRows), r.DeclinedLessons, r.DailyViews)
	}
	first, last := r.DeclinedRows[0], r.DeclinedRows[declinedLimit-1]
	if first.LessonID != declinedLimit+5 || first.Before != 1000 || first.After != 1000-first.LessonID ||
		first.Title == "" || first.CourseID != 10 || last.LessonID != 6 {
		t.Fatalf("largest drops first: %+v, %+v", first, last)
	}
}

func TestOperationsPendingReviews(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, trendLesson(1, 1))
	review := readRights(t, db)
	asset := &review.Courses[0].Assets[0]
	asset.Source, asset.Evidence = "private-source", "private-evidence"
	asset.Territories, asset.Decision = []string{"SG"}, "restricted"
	asset.Reviewer, asset.ReviewDate = "private-reviewer", "2026-01-01"
	if err := saveRights(t, db, review); err != nil {
		t.Fatal(err)
	}
	r := readOperations(t, db)
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "private-") || r.PendingReviews != 0 {
		t.Fatalf("restricted course: %s, %v", data, err)
	}
	addTrendDay(t, db, 2, trendLesson(1, 2), trendLesson(2, 0))
	if got := readOperations(t, db); got.PendingReviews != 1 {
		t.Fatalf("stale review: %+v", got)
	}
}

func TestMonthlyRewards(t *testing.T) {
	rows := []Transaction{
		{OccurredAt: "2026-01-31T16:00:00Z", Kind: "RW", AmountHundredths: 125},
		{OccurredAt: "2026-01-31T20:00:00", Kind: "CH", AmountHundredths: -5},
	}
	if got, err := monthlyRewards(rows, "2026-02"); err != nil || got == nil || *got != 125 {
		t.Fatalf("SGT month: %v, %v", got, err)
	}
	if got, err := monthlyRewards(rows, "2026-01"); err != nil || got == nil || *got != 0 {
		t.Fatalf("known zero: %v, %v", got, err)
	}
	if got, err := monthlyRewards(rows, "2026-03"); err != nil || got != nil {
		t.Fatalf("no ledger: %v, %v", got, err)
	}
	rows = append(rows, Transaction{OccurredAt: "2026-02-01", Kind: "RW", AmountHundredths: math.MaxInt64})
	if _, err := monthlyRewards(rows, "2026-02"); err == nil {
		t.Fatal("accepted overflowing ledger")
	}
}
