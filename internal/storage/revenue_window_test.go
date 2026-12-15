package storage

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func windowLesson(id, views int64, visibility string) Lesson {
	return Lesson{ID: id, CourseID: 10, Title: fmt.Sprintf("Chapter %d", id), Visibility: visibility, Views: &views}
}

// addWindowDay stores a synthetic complete English catalog late on a
// Singapore calendar day.
func addWindowDay(t *testing.T, db *Store, day time.Time, lessons ...Lesson) {
	t.Helper()
	b := sample()
	b.RunID = day.Format(time.DateOnly)
	b.ObservedAt = time.Date(day.Year(), day.Month(), day.Day(), 23, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	b.Transactions = nil
	b.Lessons = lessons
	if err := db.Import(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func windows(t *testing.T, db *Store) []RevenueWindow {
	t.Helper()
	w, err := db.RevenueWindows(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func checkWindow(t *testing.T, w RevenueWindow, month string, views int64, covered, days int) {
	t.Helper()
	if w.Month != month || w.CoveredDays != covered || w.Days != days {
		t.Fatalf("incorrect window %s: %+v", month, w)
	}
	if (views < 0) != (w.Views == nil) || (w.Views != nil && *w.Views != views) {
		t.Fatalf("incorrect views for %s: %+v", month, w)
	}
}

func TestRevenueWindowsFullMonthAndReset(t *testing.T) {
	db := openTestStore(t)
	if _, err := db.RevenueWindows(context.Background(), 0); err == nil {
		t.Fatal("accepted invalid account")
	}
	if w := windows(t, db); len(w) != 0 {
		t.Fatalf("empty store: %+v", w)
	}
	start := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	for i := 0; i <= 59; i++ { // 2026-01-31 through 2026-03-31
		day := start.AddDate(0, 0, i)
		counter := int64(1000 + 3*i)
		if day.Month() == time.March && day.Day() >= 10 {
			counter = int64(5 + i) // counter reset observed on 10 March
		}
		addWindowDay(t, db, day,
			windowLesson(1, counter, "shared"),
			windowLesson(2, int64(100+i), "shared"),
			windowLesson(3, 90000+int64(i)*50, "private"))
	}
	w := windows(t, db)
	if len(w) != 3 {
		t.Fatalf("incorrect months: %+v", w)
	}
	checkWindow(t, w[0], "2026-01", -1, 0, 31)
	checkWindow(t, w[1], "2026-02", 28*4, 28, 28)
	checkWindow(t, w[2], "2026-03", -1, 30, 31)
}

func TestRevenueWindowsGapsAndSharedSet(t *testing.T) {
	db := openTestStore(t)
	// February without the 31 January baseline cannot measure 1 February.
	for d := 1; d <= 28; d++ {
		lessons := []Lesson{windowLesson(1, int64(d), "shared")}
		if d >= 20 {
			// A newly shared lesson changes the measured set for one day.
			lessons = append(lessons, windowLesson(2, 7, "shared"))
		}
		if d == 25 {
			lessons[0].Views = nil
		}
		if d != 12 {
			addWindowDay(t, db, time.Date(2026, 2, d, 0, 0, 0, 0, time.UTC), lessons...)
		}
	}
	// 1 Feb (no baseline), 12 and 13 (gap), 20 (set change), 25 and 26 (unknown).
	w := windows(t, db)
	if len(w) != 1 {
		t.Fatalf("incorrect months: %+v", w)
	}
	checkWindow(t, w[0], "2026-02", -1, 28-6, 28)
}

func TestDayDelta(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	cases := []struct {
		name        string
		before, now map[string]*int64
		delta       int64
		ok          bool
	}{
		{"empty catalogs", map[string]*int64{}, map[string]*int64{}, 0, true},
		{"growth", map[string]*int64{"1": n(4), "2": n(1)}, map[string]*int64{"1": n(6), "2": n(1)}, 2, true},
		{"missing day", nil, map[string]*int64{"1": n(1)}, 0, false},
		{"reset", map[string]*int64{"1": n(9)}, map[string]*int64{"1": n(2)}, 0, false},
		{"unshared", map[string]*int64{"1": n(1), "2": n(1)}, map[string]*int64{"1": n(1)}, 0, false},
		{"replaced", map[string]*int64{"1": n(1)}, map[string]*int64{"2": n(1)}, 0, false},
		{"unknown", map[string]*int64{"1": nil}, map[string]*int64{"1": n(1)}, 0, false},
	}
	for _, c := range cases {
		if delta, ok := dayDelta(c.before, c.now); delta != c.delta || ok != c.ok {
			t.Errorf("%s: got %d %v", c.name, delta, ok)
		}
	}
}
