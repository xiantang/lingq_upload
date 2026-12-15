package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

type dailyRow struct {
	Day        string `json:"observation_day"`
	Lesson     int64  `json:"lesson_id"`
	Views      *int64 `json:"views"`
	Delta      *int64 `json:"view_delta"`
	Status     string `json:"delta_status"`
	Visibility string `json:"visibility"`
	Previous   string `json:"previous_visibility"`
	Changed    *int   `json:"visibility_changed"`
}

func dailyRows(t *testing.T, db *Store) []dailyRow {
	t.Helper()
	out, err := db.Daily(context.Background(), 1, "en")
	if err != nil {
		t.Fatal(err)
	}
	var rows []dailyRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestDailyDeltas(t *testing.T) {
	db := openTestStore(t)
	// The first two snapshots straddle Singapore midnight on the same UTC day.
	start := time.Date(2026, 1, 31, 15, 59, 0, 0, time.UTC)
	tests := []struct {
		day, views, delta int
		status            string
	}{
		{0, 700, -1, "baseline"},
		{1, 706, 6, "ok"},
		{2, 706, 0, "ok"},
		{3, 4, -1, "reset"},
		{4, 6, 2, "ok"},
		{6, 12, -1, "gap"},
		{7, -1, -1, "unavailable"},
		{8, 15, -1, "unavailable"},
		{9, 16, 1, "ok"},
	}
	for _, tt := range tests {
		b := sample()
		b.ObservedAt = start
		if tt.day > 0 {
			b.ObservedAt = start.Add(time.Minute).AddDate(0, 0, tt.day-1)
		}
		b.RunID = fmt.Sprint(tt.day)
		if tt.views < 0 {
			b.Lessons[0].Views = nil
		} else {
			*b.Lessons[0].Views = int64(tt.views)
		}
		if err := db.Import(context.Background(), b); err != nil {
			t.Fatal(err)
		}
	}
	rows := dailyRows(t, db)
	if len(rows) != len(tests) || rows[0].Day != "2026-01-31" || rows[1].Day != "2026-02-01" {
		t.Fatalf("unexpected daily rows: %+v", rows)
	}
	for i, row := range rows {
		tt := tests[i]
		if row.Status != tt.status || (row.Delta == nil) != (tt.delta < 0) ||
			(row.Delta != nil && *row.Delta != int64(tt.delta)) {
			t.Errorf("day %d: got %+v, want %+v", tt.day, row, tt)
		}
	}
}

func TestDailyCatalogSelection(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if got, err := db.Daily(ctx, 1, "en"); err != nil || got != "[]" {
		t.Fatalf("empty report: %q, %v", got, err)
	}
	if _, err := db.Daily(ctx, 1, "en' OR 1=1 --"); err == nil {
		t.Fatal("accepted an invalid language code")
	}
	b := sample()
	save := func(id, status string) {
		t.Helper()
		b.RunID, b.Status = id, status
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	b.Lessons = append(b.Lessons, Lesson{ID: 21, CourseID: 10, Visibility: "shared"})
	save("first", "complete")
	save("first", "complete")
	b.ObservedAt = b.ObservedAt.Add(24 * time.Hour)
	save("early", "complete")
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	b.Lessons = b.Lessons[:1]
	b.Lessons[0].Visibility = "shared"
	*b.Lessons[0].Views = 128
	save("retry", "complete")
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	save("interrupted", "partial")
	b.ObservedAt = b.ObservedAt.Add(24 * time.Hour)
	save("missing", "failed")
	b.ObservedAt = b.ObservedAt.Add(24 * time.Hour)
	b.Lessons[0].Visibility = "private"
	save("after-gap", "complete")
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	b.Courses[0].ID, b.Courses[0].Language = 11, "fr"
	b.Lessons[0].CourseID, b.Lessons[0].ID = 11, 22
	save("other-language", "complete")
	b.AccountID = 2
	b.Courses[0].Language = "en"
	save("other-account", "complete")
	b.AccountID = 1
	b.Courses, b.Lessons = nil, nil
	save("points", "complete")

	rows := dailyRows(t, db)
	if len(rows) != 4 || rows[0].Visibility != "private" || rows[0].Changed != nil ||
		rows[1].Lesson != 21 || rows[1].Visibility != "shared" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	if r := rows[2]; r.Lesson != 20 || r.Previous != "private" || r.Visibility != "shared" ||
		r.Changed == nil || *r.Changed != 1 || r.Views == nil || *r.Views != 128 || r.Delta == nil || *r.Delta != 5 {
		t.Fatalf("unexpected retry: %+v", r)
	}
	if r := rows[3]; r.Status != "gap" || r.Delta != nil || r.Previous != "shared" || r.Visibility != "private" {
		t.Fatalf("unexpected gap: %+v", r)
	}
}

func TestEmptyCatalog(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.CatalogLanguage = "fr"
	if err := db.Import(ctx, b); err == nil {
		t.Fatal("accepted mismatched catalog language")
	}
	b.CatalogLanguage = "en"
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.Courses, b.Lessons, b.Transactions = nil, nil, nil
	for _, lang := range []string{"fr", "en"} {
		b.RunID, b.CatalogLanguage = "empty-"+lang, lang
		b.ObservedAt = b.ObservedAt.Add(time.Hour)
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
		if rows := dailyRows(t, db); (len(rows) == 0) != (lang == "en") {
			t.Fatalf("unexpected English rows after empty %s catalog: %+v", lang, rows)
		}
	}
}

func TestCatalogScopeUpgrade(t *testing.T) {
	ctx := context.Background()
	db := &Store{path: filepath.Join(t.TempDir(), "v3.sqlite")}
	for _, name := range []string{"001_catalog.sql", "002_transactions.sql", "003_transaction_guard.sql"} {
		data, err := scripts.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		checkSQL(t, db, string(data), "")
	}
	checkSQL(t, db, `PRAGMA user_version=3;
 INSERT INTO sync_runs VALUES(1,'old','2026-01-01T00:00:00Z','2026-01-01','complete','hash');
 INSERT INTO courses VALUES(1,10,'en','2026-01-01');
 INSERT INTO lessons VALUES(1,20,'2026-01-01');
 INSERT INTO course_observations VALUES(1,'old',10,'Book','shared',NULL,NULL);
 INSERT INTO lesson_observations VALUES(1,'old',10,20,'Lesson','shared',2,NULL);`, "")
	b := sample()
	if _, err := Open(ctx, db.path); err != nil {
		t.Fatal(err)
	}
	if rows := dailyRows(t, db); len(rows) != 1 {
		t.Fatalf("missing catalog after upgrade: %+v", rows)
	}
	b.RunID = "other-language"
	b.Courses[0].Language = "fr"
	if err := db.Import(ctx, b); err == nil {
		t.Fatal("accepted changed course language")
	}
}
