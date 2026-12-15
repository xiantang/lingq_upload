package storage

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func trendLesson(id, views int64) Lesson {
	seconds := int64(1800)
	return Lesson{ID: id, CourseID: 10, Title: fmt.Sprintf("Chapter %d", id), Visibility: "shared", Views: &views, DurationSeconds: &seconds}
}

func addTrendDay(t *testing.T, db *Store, day int, lessons ...Lesson) {
	t.Helper()
	b := sample()
	b.RunID = fmt.Sprint(day)
	b.ObservedAt = time.Date(2026, 1, day, 23, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	b.Courses[0].Level = "Intermediate 2"
	b.Courses[0].Tags = []string{"fiction"}
	b.Transactions = nil
	b.Lessons = lessons
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func trends(t *testing.T, db *Store, days int) TrendReport {
	t.Helper()
	report, err := db.Trending(context.Background(), days)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestTrendingWindows(t *testing.T) {
	db := openTestStore(t)
	if _, err := db.Trending(context.Background(), 2); err == nil {
		t.Fatal("accepted unsupported window")
	}
	if report := trends(t, db, 7); report.AsOf != "" || len(report.Lessons) != 0 {
		t.Fatalf("empty store: %+v", report)
	}
	for day := 1; day <= 15; day++ {
		n := int64(day + 100)
		if day > 8 {
			n += int64(day - 8)
		}
		slow := int64(day - 1)
		if day > 8 {
			slow = 8
		}
		private := trendLesson(4, 50000)
		private.Visibility = "private"
		addTrendDay(t, db, day, trendLesson(1, n), trendLesson(2, slow), trendLesson(3, 99), private)
	}
	report := trends(t, db, 7)
	if report.AsOf != "2026-01-15" || report.Start != "2026-01-09" || report.PreviousStart != "2026-01-02" || report.CoveredDays != 7 || report.PreviousCoveredDays != 7 || len(report.Lessons) != 3 || len(report.Courses) != 1 {
		t.Fatalf("incorrect coverage: %+v", report)
	}
	c := report.Courses[0]
	if c.Status != "rising" || *c.Views != 15 || *c.PreviousViews != 14 || *c.ViewsPerAudioHour != 10 || c.CoveredLessons != 3 || c.ActiveDays != 7 || c.Level != "Intermediate 2" || c.Tags[0] != "fiction" {
		t.Fatalf("incorrect course: %+v", c)
	}
	a, b, d := report.Lessons[0], report.Lessons[1], report.Lessons[2]
	if a.ID != 1 || *a.Views != 14 || *a.GrowthPct != 100 || *a.ViewsPerActiveDay != 2 || *a.ViewsPerAudioHour != 28 || *a.LifetimeViews != 122 || a.Title != "Chapter 1" {
		t.Fatalf("incorrect growth: %+v", a)
	}
	if b.ID != 2 || b.Status != "declining" || b.ActiveDays != 1 || *b.ViewsPerActiveDay != 1 || *b.Views != 1 || *b.PreviousViews != 7 {
		t.Fatalf("incorrect decline: %+v", b)
	}
	if d.ID != 3 || d.Status != "inactive" || *d.Views != 0 || d.ViewsPerActiveDay != nil || d.GrowthPct != nil {
		t.Fatalf("incorrect inactive: %+v", d)
	}
	for _, days := range []int{30, 90} {
		r := trends(t, db, days)
		if r.CoveredDays != 14 || r.Courses[0].Views != nil || r.Lessons[0].Status != "unavailable" {
			t.Fatalf("extrapolated missing days: %+v", r)
		}
	}
	life := trends(t, db, 0)
	if *life.Courses[0].Views != 229 || life.Lessons[1].ID != 3 || life.Lessons[1].Status != "lifetime" || life.Lessons[1].PreviousViews != nil {
		t.Fatalf("lifetime: %+v", life)
	}
}

func TestTrendingMissingVisibilityAndCounters(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, trendLesson(1, 11), trendLesson(2, 10))
	if r := trends(t, db, 1); r.CoveredDays != 0 || r.Lessons[0].Views != nil {
		t.Fatal("attributed existing views to first day")
	}
	addTrendDay(t, db, 3, trendLesson(1, 22), trendLesson(2, 15))
	if r := trends(t, db, 1); r.CoveredDays != 0 || r.Lessons[0].Views != nil {
		t.Fatal("counted views across gap")
	}
	addTrendDay(t, db, 4, trendLesson(1, 23), trendLesson(2, 3))
	r := trends(t, db, 1)
	if r.CoveredDays != 1 || r.Courses[0].CoveredLessons != 1 || r.Courses[0].Views != nil || r.Courses[0].CoveredDays != 0 || *r.Lessons[0].Views != 1 || r.Lessons[1].Views != nil {
		t.Fatalf("reset: %+v", r)
	}
	private := trendLesson(2, 4)
	private.Visibility = "private"
	addTrendDay(t, db, 5, trendLesson(1, 23), private)
	r = trends(t, db, 1)
	if len(r.Lessons) != 1 || *r.Lessons[0].Views != 0 || r.Courses[0].Views != nil {
		t.Fatalf("lost a lesson: %+v", r)
	}
	addTrendDay(t, db, 6, trendLesson(1, 24), trendLesson(2, 5))
	r = trends(t, db, 1)
	if r.Lessons[0].Status != "rising" || r.Lessons[0].GrowthPct != nil || r.Lessons[1].Views != nil || r.Courses[0].Views != nil {
		t.Fatalf("gained a lesson: %+v", r)
	}
	missing := trendLesson(1, 30)
	missing.Views = nil
	short := trendLesson(2, 6)
	short.DurationSeconds = nil
	addTrendDay(t, db, 7, missing, short)
	r = trends(t, db, 1)
	if r.Lessons[0].ViewsPerAudioHour != nil || r.Lessons[1].LifetimeViews != nil || r.Courses[0].LifetimeViews != nil {
		t.Fatalf("unknown values: %+v", r)
	}
}

func TestTrendingLatestComplete(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, trendLesson(1, 55))
	addTrendDay(t, db, 2, trendLesson(1, 60))
	b := sample()
	b.Lessons = []Lesson{trendLesson(1, 65)}
	b.ObservedAt = time.Date(2026, 1, 2, 15, 59, 0, 0, time.UTC)
	for _, status := range []string{"complete", "partial", "failed"} {
		b.RunID, b.Status = status, status
		if err := db.Import(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		b.ObservedAt = b.ObservedAt.Add(time.Hour)
	}
	r := trends(t, db, 1)
	if *r.Courses[0].Views != 10 || r.Courses[0].PreviousViews != nil || r.Courses[0].Status != "active" {
		t.Fatalf("wrong snapshot: %+v", r)
	}
	addTrendDay(t, db, 3)
	if r := trends(t, db, 1); len(r.Courses) > 0 || len(r.Lessons) > 0 {
		t.Fatalf("resurrected removed course: %+v", r)
	}
}

func TestTrendingStableOrder(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, trendLesson(10, 0), trendLesson(20, 0))
	unknown := trendLesson(40, 0)
	unknown.Views = nil
	addTrendDay(t, db, 2, trendLesson(30, 300), trendLesson(20, 0), trendLesson(10, 0), unknown)
	r := trends(t, db, 1)
	for i, id := range []int64{10, 20, 30, 40} {
		if r.Lessons[i].ID != id {
			t.Fatalf("unexpected ranking: %+v", r.Lessons)
		}
	}
	// Changes to another language or to a foreign account outside the latest catalog
	// never provide historical baselines for our current lessons.
	b := sample()
	b.AccountID = 2
	b.ObservedAt = time.Date(2026, 1, 1, 14, 0, 0, 0, time.UTC)
	b.Lessons = []Lesson{trendLesson(30, 10)}
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	b.AccountID = 1
	b.Courses[0].Language = "fr"
	b.Courses[0].ID = 11
	b.Lessons[0].CourseID = 11
	b.ObservedAt = b.ObservedAt.AddDate(0, 0, 2)
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	r = trends(t, db, 1)
	if len(r.Lessons) != 4 || r.Lessons[2].Views != nil || r.AsOf != "2026-01-02" {
		t.Fatalf("cross-account or cross-language leakage: %+v", r)
	}
}
