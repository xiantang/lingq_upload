package storage

import (
	"context"
	"slices"
	"testing"
	"time"
)

func chapterLesson(id, position, views int64) Lesson {
	l := trendLesson(id, views)
	l.ChapterPosition = &position
	return l
}

func chapters(t *testing.T, db *Store, days int) ChapterReport {
	t.Helper()
	r, err := db.Chapters(context.Background(), days)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestChaptersWindows(t *testing.T) {
	db := openTestStore(t)
	if _, err := db.Chapters(context.Background(), 2); err == nil {
		t.Fatal("accepted unsupported window")
	}
	if r := chapters(t, db, 7); r.AsOf != "" || len(r.Courses) != 0 {
		t.Fatalf("expected empty report: %+v", r)
	}
	// Neither IDs, titles, nor insertion order match the observed positions.
	for i := 1; i <= 8; i++ {
		n := int64(i)
		addTrendDay(t, db, i, chapterLesson(10, 2, 40+n), chapterLesson(5, 3, 10+2*n),
			chapterLesson(25, 1, 40+4*n))
	}
	r := chapters(t, db, 7)
	if r.AsOf != "2026-01-08" || r.Start != "2026-01-02" || r.CoveredDays != 7 || len(r.Courses) != 1 {
		t.Fatalf("wrong date range: %+v", r)
	}
	c := r.Courses[0]
	if c.Ratio == nil || *c.Ratio != .5 || len(c.Warnings) > 0 || len(c.Chapters) != 3 {
		t.Fatalf("wrong ratio: %+v", c)
	}
	for i, want := range []struct{ id, views int64 }{{25, 28}, {10, 7}, {5, 14}} {
		row := c.Chapters[i]
		if row.ID != want.id || *row.Position != int64(i+1) || *row.Views != want.views {
			t.Fatalf("wrong chapter: %+v", row)
		}
	}
	for _, days := range []int{30, 90} {
		r := chapters(t, db, days)
		c := r.Courses[0]
		if r.CoveredDays != 7 || c.Ratio != nil || c.Chapters[0].Views != nil || !slices.Contains(c.Warnings, "incomplete_window") {
			t.Fatalf("extrapolated a partial window: %+v", r)
		}
	}
	life := chapters(t, db, 0)
	if life.Start != "" || *life.Courses[0].Ratio != 26.0/72 || *life.Courses[0].Chapters[0].Views != 72 {
		t.Fatalf("wrong lifetime counters: %+v", life)
	}
}

func TestChaptersTemporaryChange(t *testing.T) {
	db := openTestStore(t)
	for i := 1; i <= 8; i++ {
		first, last := int64(1), int64(2)
		if i == 4 {
			first, last = last, first
		}
		n := int64(i)
		addTrendDay(t, db, i, chapterLesson(20, first, 5*n), chapterLesson(10, last, n))
	}
	c := chapters(t, db, 7).Courses[0]
	if c.Ratio != nil || !slices.Contains(c.Warnings, "order_changed") || *c.Chapters[0].Views != 35 {
		t.Fatalf("missed a temporary reorder or lost measured deltas: %+v", c)
	}
}

func TestChaptersScope(t *testing.T) {
	db := openTestStore(t)
	b := sample()
	b.Lessons = []Lesson{chapterLesson(1, 1, 25), chapterLesson(2, 2, 15)}
	b.AccountID = 2
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	b.AccountID = 1
	b.ObservedAt = b.ObservedAt.Add(24 * time.Hour)
	for _, id := range []int64{11, 12, 13} {
		c, l := b.Courses[0], chapterLesson(id, 1, 20)
		c.ID, l.CourseID = id, id
		if id == 11 {
			c.Language = "fr"
		}
		if id == 12 {
			l.Visibility = "private"
		}
		b.Courses = append(b.Courses, c)
		b.Lessons = append(b.Lessons, l)
	}
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	r := chapters(t, db, 1)
	if r.CoveredDays != 0 || len(r.Courses) != 2 || r.Courses[0].ID != 10 || r.Courses[1].ID != 13 {
		t.Fatalf("mixed accounts, languages, or hidden courses: %+v", r)
	}
}

func TestChaptersWarnings(t *testing.T) {
	first, last := chapterLesson(1, 1, 50), chapterLesson(2, 2, 25)
	private := last
	private.Visibility = "private"
	unavailable := last
	unavailable.Views = nil
	for _, tc := range []struct {
		name, warning string
		before, after []Lesson
	}{
		{"single", "single_lesson", nil, []Lesson{first}},
		{"legacy", "order_unknown", nil, []Lesson{trendLesson(1, 50), trendLesson(2, 25)}},
		{"legacy baseline", "order_unknown", []Lesson{trendLesson(1, 25), trendLesson(2, 15)}, []Lesson{first, last}},
		{"duplicate", "order_unknown", nil, []Lesson{first, chapterLesson(2, 1, 25)}},
		{"gap", "missing_chapters", nil, []Lesson{first, chapterLesson(2, 3, 25), chapterLesson(3, 4, 20)}},
		{"removed", "missing_chapters", []Lesson{first, last, chapterLesson(3, 3, 5)}, []Lesson{first, last}},
		{"new", "missing_chapters", []Lesson{first}, []Lesson{first, last}},
		{"reordered", "order_changed", []Lesson{chapterLesson(2, 1, 10), chapterLesson(1, 2, 20)}, []Lesson{first, last}},
		{"private", "not_shared", nil, []Lesson{first, private}},
		{"newly shared", "not_shared", []Lesson{first, private}, []Lesson{first, last}},
		{"no views", "zero_first", nil, []Lesson{chapterLesson(1, 1, 0), last}},
		{"reset", "incomplete_window", []Lesson{first, chapterLesson(2, 2, 30)}, []Lesson{first, last}},
		{"missing counter", "incomplete_window", nil, []Lesson{first, unavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestStore(t)
			days := 0
			if tc.before != nil {
				addTrendDay(t, db, 1, tc.before...)
				days = 1
			}
			addTrendDay(t, db, 2, tc.after...)
			c := chapters(t, db, days).Courses[0]
			if c.Ratio != nil || !slices.Contains(c.Warnings, tc.warning) || len(c.Chapters) != len(tc.after) {
				t.Fatalf("expected %s and no ratio: %+v", tc.warning, c)
			}
			if tc.warning == "not_shared" && c.Chapters[1].Views != nil {
				t.Fatal("reported views for a private interval")
			}
		})
	}
}

func TestChaptersDailySelection(t *testing.T) {
	db := openTestStore(t)
	addTrendDay(t, db, 1, chapterLesson(1, 1, 25), chapterLesson(2, 2, 10))
	addTrendDay(t, db, 2, chapterLesson(1, 2, 30), chapterLesson(2, 1, 20))
	b := sample()
	b.Lessons = []Lesson{chapterLesson(1, 1, 35), chapterLesson(2, 2, 25)}
	b.ObservedAt = time.Date(2026, 1, 2, 15, 59, 0, 0, time.UTC)
	for _, status := range []string{"complete", "partial", "failed"} {
		b.RunID, b.Status = status, status
		if err := db.Import(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		b.ObservedAt = b.ObservedAt.Add(time.Hour)
	}
	c := chapters(t, db, 1).Courses[0]
	if c.Ratio == nil || *c.Ratio != 1.5 || !slices.Equal(c.Warnings, []string{"low_sample", "above_one"}) {
		t.Fatalf("wrong snapshot or clamped ratio: %+v", c)
	}
	addTrendDay(t, db, 4, chapterLesson(1, 1, 55), chapterLesson(2, 2, 25))
	c = chapters(t, db, 1).Courses[0]
	if c.Ratio != nil || !slices.Contains(c.Warnings, "incomplete_window") {
		t.Fatalf("counted views across a gap: %+v", c)
	}
	addTrendDay(t, db, 5, chapterLesson(1, 1, 75), chapterLesson(2, 2, 25))
	c = chapters(t, db, 1).Courses[0]
	if c.Ratio == nil || *c.Ratio != 0 || len(c.Warnings) != 0 {
		t.Fatalf("lost a measured zero: %+v", c)
	}
	addTrendDay(t, db, 6)
	if len(chapters(t, db, 1).Courses) != 0 {
		t.Fatal("resurrected chapters from an older catalog")
	}
}
