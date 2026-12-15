package storage

import (
	"context"
	"testing"
	"time"
)

func TestPerformance(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if _, err := db.Performance(ctx, 3); err == nil {
		t.Fatal("unsupported comparison period accepted")
	}
	views := func(v int64) *int64 { return &v }
	b := Batch{
		AccountID: 1, Status: "complete", RunID: "baseline",
		ObservedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
		Courses: []Course{
			{ID: 1, Language: "en", Title: "Example - English-e-reader", Level: "Beginner 2",
				RemoteDate: "2025-01-10", Visibility: "shared", Tags: []string{"book", "life-story", "filmed"}},
			{ID: 2, Language: "en", Title: "Luke’s English Podcast", Level: "Intermediate 1",
				RemoteDate: "2026-01-03", Visibility: "shared"},
			{ID: 3, Language: "en", Title: "Other", Visibility: "shared"},
		},
		Lessons: []Lesson{
			{ID: 10, CourseID: 1, Views: views(100), Visibility: "shared"},
			{ID: 11, CourseID: 1, Views: views(20), Visibility: "shared"},
			{ID: 12, CourseID: 1, Views: views(999), Visibility: "private"},
			{ID: 20, CourseID: 2, Views: views(40), Visibility: "shared"},
			{ID: 21, CourseID: 2, Views: views(7), Visibility: "private"},
			{ID: 30, CourseID: 3, Visibility: "shared"},
		},
	}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	report := func(days int) PerformanceReport {
		t.Helper()
		r, err := db.Performance(ctx, days)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := report(0)
	if r.Days != 0 || r.Total.Lessons != 4 || r.Total.EligibleLessons != 3 ||
		*r.Total.Views != 160 || *r.Sources[0].Share != 75 || *r.Sources[0].ViewsPerLesson != 60 {
		t.Fatalf("wrong lifetime metrics: %+v", r)
	}
	if r.LevelGenres[0].Name != "Beginner 2 × Life story" || r.Sources[1].Name != "Luke's English Podcast" ||
		r.Levels[2].Name != "Unknown" || r.Sources[2].Views != nil {
		t.Fatalf("wrong classification: %+v", r)
	}
	if window := report(7); window.Total.Views != nil || window.Total.Share != nil ||
		window.TopTenShare != nil || len(window.TopCourses) != 0 {
		t.Fatalf("fabricated views when history is missing: %+v", window)
	}

	b.RunID = "second"
	b.ObservedAt = b.ObservedAt.AddDate(0, 0, 1)
	b.Lessons[0].Views = views(107)
	b.Lessons[1].Views = views(5) // counter reset
	b.Lessons[4].Visibility = "shared"
	b.Lessons[4].Views = views(900)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	r = report(1)
	if r.Total.Lessons != 5 || r.Total.EligibleLessons != 2 || *r.Total.Views != 7 || *r.Total.ViewsPerLesson != 3.5 {
		t.Fatalf("wrong delta denominators: %+v", r.Total)
	}
	if *r.Sources[0].Share != 100 || *r.Sources[1].Share != 0 || r.Sources[2].Share != nil || *r.Sources[1].Views != 0 {
		t.Fatalf("unexpected zero/missing traffic: %+v", r.Sources)
	}
	if r.Cohorts[0].Name != "Existing" || r.Cohorts[1].Name != "New" || r.Cohorts[2].Name != "Unknown" {
		t.Fatalf("unexpected cohorts: %+v", r.Cohorts)
	}
	b.RunID = "third"
	b.ObservedAt = b.ObservedAt.AddDate(0, 0, 1)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	r = report(1)
	if r.Cohorts[0].Name != "Existing" || r.Cohorts[0].Courses != 2 ||
		*r.Total.Views != 0 || r.TopTenShare != nil || r.Sources[0].Share != nil {
		t.Fatalf("invalid zero period or aging cohort: %+v", r)
	}
}

func TestPerformanceTopTen(t *testing.T) {
	v := int64(1)
	trends := TrendReport{AsOf: "2026-01-18"}
	for id := int64(20); id > 0; id-- {
		trends.Lessons = append(trends.Lessons, TrendRow{CourseID: id, CourseTitle: "Same title", Views: &v})
	}
	r := summarizePerformance(trends)
	if len(r.TopCourses) != 10 || *r.TopTenShare != 50 || r.TopCourses[0].CourseID != 1 || r.TopCourses[9].CourseID != 10 {
		t.Fatalf("incorrect top 10 or order: %+v", r.TopCourses)
	}
	if r.Sources[0].Courses != 20 || *r.Sources[0].Views != 20 {
		t.Fatalf("merged courses with identical names: %+v", r.Sources)
	}
}

func TestPerformanceGenres(t *testing.T) {
	for _, tc := range []struct {
		tags []string
		want string
	}{
		{[]string{"Adapted", "filmed", "book"}, "Unknown"},
		{[]string{"crime", "romance"}, "Multiple"},
		{[]string{"SCI-FI", "science-fiction"}, "Science fiction"},
	} {
		if got := courseGenre(tc.tags); got != tc.want {
			t.Errorf("genre for %v: got %s, want %s", tc.tags, got, tc.want)
		}
	}
}
