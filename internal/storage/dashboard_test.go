package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDashboardUploadScope(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	f := LibraryFilters{Page: 1, PageSize: 10}
	// The upload can arrive before a complete catalog. The account and the
	// language must both match, even when the course and attempt IDs collide.
	const insert = `INSERT INTO upload_attempts
	    (account_id, attempt_id, language, course_id, title, source, visibility, started_at, outcome)
	    VALUES `
	checkSQL(t, db, insert+`
	    (1,'same','en',10,'First','Books','private','2026-01-01T16:00:00Z','running'),
	    (1,'extra','fr',10,'Other language','French','private','2026-01-01T16:00:00Z','running');`, "")

	checkUploads := func(total int, lessons string) {
		t.Helper()
		raw, err := db.Uploads(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Total   int
			Sources []string
			Uploads []struct {
				Title   string
				Lessons json.RawMessage
			}
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != total || len(page.Uploads) != total || len(page.Sources) != total {
			t.Fatal(raw)
		}
		if total == 1 && (page.Uploads[0].Title != "First" || page.Sources[0] != "Books" ||
			string(page.Uploads[0].Lessons) != lessons) {
			t.Fatal(raw)
		}
	}
	checkUploads(1, "null")
	checkSQL(t, db, insert+`
	    (2,'same','en',10,'Other account','Secret','private','2026-01-01T16:00:00Z','running');`, "")
	checkUploads(0, "")

	b := sample()
	b.CatalogLanguage = "en"
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	retry := Batch{AccountID: 2, CatalogLanguage: "en", RunID: "unrelated", Status: "failed",
		ObservedAt: b.ObservedAt.Add(time.Hour)}
	if err := db.Import(ctx, retry); err != nil {
		t.Fatal(err)
	}
	checkUploads(1, "1")
	if raw, err := db.DashboardSync(ctx); err != nil || !strings.Contains(raw, `"last_sync_id":"initial"`) ||
		strings.Contains(raw, "account_id") || strings.Contains(raw, "payload_hash") {
		t.Fatalf("sync = %s, %v", raw, err)
	}
	b.Courses, b.Lessons, b.Transactions = nil, nil, nil
	b.RunID, b.ObservedAt = "empty", b.ObservedAt.Add(2*time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	checkUploads(1, "null")
	if raw, err := db.DashboardCourse(ctx, 10); err != nil || raw != "" {
		t.Fatalf("removed course = %s, %v", raw, err)
	}
}

func TestDashboardLibraryFilters(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses = []Course{
		{ID: 30, Language: "en", Title: "Same", Source: "Reader's choice", RemoteDate: "2026-03-01"},
		{ID: 10, Language: "en", Title: "Same", RemoteDate: "2026-02-28"},
		{ID: 40, Language: "en", Title: "A Book - An Author - English-e-reader"},
		{ID: 50, Language: "en", Title: "A Book - Part 2 - An Author - English-e-reader"},
	}
	b.Lessons = append(b.Lessons, Lesson{ID: 19, CourseID: 30})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		f         LibraryFilters
		total, id int
	}{
		{LibraryFilters{Query: "same", Page: 1}, 2, 10},
		{LibraryFilters{Query: "same", Page: 2}, 2, 30},
		{LibraryFilters{Query: "same", Page: 3}, 2, 0},
		{LibraryFilters{Query: "19"}, 1, 30},
		{LibraryFilters{Query: "019"}, 0, 0},
		{LibraryFilters{Source: "Reader's choice"}, 1, 30},
		{LibraryFilters{Source: "' OR 1=1 --\n.quit"}, 0, 0},
		{LibraryFilters{Source: "unknown"}, 1, 10},
		{LibraryFilters{From: "2026-03-01"}, 1, 30},
		{LibraryFilters{To: "2026-02-28"}, 1, 10},
		{LibraryFilters{From: "2026-02-28", To: "2026-03-01"}, 2, 10},
	} {
		f := tc.f
		f.Page, f.PageSize = max(1, f.Page), 1
		raw, err := db.Library(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Total   int
			Sources []string
			Courses []struct{ ID int }
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != tc.total || !slices.Equal(page.Sources, []string{"English-e-reader", "Reader's choice"}) ||
			(tc.id == 0 && len(page.Courses) != 0) ||
			(tc.id != 0 && (len(page.Courses) != 1 || page.Courses[0].ID != tc.id)) {
			t.Errorf("%+v: %s", f, raw)
		}
	}
	for id, author := range map[int64]string{40: `"An Author"`, 50: "null"} {
		raw, err := db.DashboardCourse(ctx, id)
		if err != nil || !strings.Contains(raw, `"author":`+author) ||
			!strings.Contains(raw, `"uploaded_at":null`) || !strings.Contains(raw, `"attempt_count":0`) {
			t.Errorf("legacy course %d = %s, %v", id, raw, err)
		}
	}
}

func TestDashboardCourseHistory(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	pos, duration := int64(1), int64(120)
	b.Lessons = append(b.Lessons, Lesson{ID: 24, CourseID: 10, ChapterPosition: &pos, DurationSeconds: &duration})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO upload_attempts
	    (account_id, attempt_id, language, course_id, title, author, source, visibility,
	     started_at, finished_at, outcome, lesson_ids) VALUES
	    (1,'a','en',10,'Same','Author','Books','private',
	     '2026-01-01T15:59:59Z','2026-01-01T16:00:01Z','succeeded','[20]'),
	    (1,'b','en',10,'Same','Author','Books','private',
	     '2026-01-01T15:59:59.999999Z','2026-01-01T16:00:01.500000Z','succeeded','[24,20]'),
	    (1,'c','en',10,'Same','Author','Books','private',
	     '2026-01-01T15:59:59.999999Z','2026-01-01T16:00:02Z','failed','[]');`, "")

	raw, err := db.DashboardCourse(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Course struct {
			Author, Source, Outcome string
			UploadedAt              string `json:"uploaded_at"`
			Count                   int    `json:"attempt_count"`
		}
		History []struct {
			Attempt string `json:"attempt_id"`
			Lessons []int  `json:"lesson_ids"`
		} `json:"upload_history"`
		Lessons []struct {
			ID       int
			Duration int `json:"duration_seconds"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &detail); err != nil {
		t.Fatal(err)
	}
	c := detail.Course
	if c.Count != 3 || c.Author != "Author" || c.Source != "Books" || c.Outcome != "failed" ||
		c.UploadedAt != "2026-01-01T16:00:01.500000Z" || len(detail.History) != 3 ||
		detail.History[0].Attempt != "c" || !slices.Equal(detail.History[1].Lessons, []int{24, 20}) ||
		len(detail.Lessons) != 2 || detail.Lessons[0].ID != 24 || detail.Lessons[0].Duration != 120 {
		t.Fatal(raw)
	}
	f := LibraryFilters{From: "2026-01-01", To: "2026-01-01", Page: 2, PageSize: 1}
	raw, err = db.Uploads(ctx, f)
	if err != nil || !strings.Contains(raw, `"total":3`) || !strings.Contains(raw, `"attempt_id":"b"`) {
		t.Fatalf("second attempt before Singapore midnight = %s, %v", raw, err)
	}
}

func TestDashboardPageOverviewAndPreview(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	for id := int64(1); id <= 6; id++ {
		b.Courses = append(b.Courses, Course{ID: id, Title: "Copy", Language: "en"})
	}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.RunID, b.Status, b.CatalogLanguage = "retry", "partial", "en"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	overview, err := db.DashboardOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkPage := func(f LibraryFilters, uploads bool, wantPreview ...int) {
		t.Helper()
		list := db.Library
		if uploads {
			list = db.Uploads
		}
		raw, err := list(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Overview json.RawMessage
			Preview  []struct{ ID int }
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		var ids []int
		for _, c := range page.Preview {
			ids = append(ids, c.ID)
		}
		if string(page.Overview) != overview || (page.Preview != nil) != uploads || !slices.Equal(ids, wantPreview) {
			t.Errorf("page %+v (uploads %t) = %s", f, uploads, raw)
		}
	}
	first := LibraryFilters{Page: 1, PageSize: 2}
	checkPage(first, false)
	checkPage(first, true, 10, 1, 2, 3, 4)
	checkPage(LibraryFilters{Query: "missing", Page: 1, PageSize: 2}, false)
	checkPage(LibraryFilters{Outcome: "failed", Page: 1, PageSize: 2}, true)
	checkPage(LibraryFilters{Page: 2, PageSize: 2}, true)
	checkSQL(t, db, `INSERT INTO upload_attempts
	    (account_id,attempt_id,language,title,visibility,started_at,outcome)
	    VALUES (1,'new','en','Another','private','2026-02-01T00:00:00Z','running');`, "")
	checkPage(first, true)
}

func TestDashboardMetadataPrecedence(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses[0].Title = "Story - Guessed - English-e-reader"
	b.Courses = append(b.Courses, Course{ID: 11, Language: "en", Title: b.Courses[0].Title,
		Author: "Synced author", Source: "Synced source"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO upload_attempts
	    (account_id,attempt_id,language,course_id,title,author,source,visibility,started_at,outcome) VALUES
	    (1,'a','en',10,'Story','Old','Recorded source','private','2026-01-01T15:00:00Z','running'),
	    (1,'b','en',10,'Story','Recorded author','  ','private','2026-01-02T15:00:00Z','running'),
	    (1,'c','en',10,'Story',NULL,NULL,'private','2026-01-03T15:00:00Z','running'),
	    (1,'d','en',11,'Story','Old','Old source','private','2026-01-01T15:00:00Z','running');`, "")

	for _, tc := range []struct {
		query, source string
		id            int
	}{
		{"Recorded author", "Recorded source", 10},
		{"Synced author", "Synced source", 11},
	} {
		f := LibraryFilters{Page: 1, PageSize: 10, Query: tc.query, Source: tc.source}
		raw, err := db.Library(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Courses []struct{ ID int }
			Sources []string
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Courses) != 1 || page.Courses[0].ID != tc.id ||
			!slices.Equal(page.Sources, []string{"Recorded source", "Synced source"}) {
			t.Fatal(raw)
		}
	}
	// The original attempt still reports its own metadata. Missing fields in
	// a retry use the course's resolved values.
	for _, tc := range []struct{ author, source, attempt string }{
		{"Old", "Old source", "d"},
		{"Recorded author", "Recorded source", "c"},
	} {
		f := LibraryFilters{Page: 1, PageSize: 1, Query: tc.author, Source: tc.source}
		raw, err := db.Uploads(ctx, f)
		if err != nil || !strings.Contains(raw, `"attempt_id":"`+tc.attempt+`"`) {
			t.Errorf("attempt %s = %s, %v", tc.attempt, raw, err)
		}
	}
}
