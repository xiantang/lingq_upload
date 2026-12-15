package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
)

func request(t *testing.T, handler http.Handler, target string, want int) string {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "127.0.0.1:7000"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != want || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("%s returned %d: %s", target, w.Code, body)
	}
	return body
}

func requireFields(t *testing.T, body string, fields ...string) {
	t.Helper()
	for _, field := range fields {
		if !strings.Contains(body, field) {
			t.Errorf("missing %s in %s", field, body)
		}
	}
}

func TestCatalogAPI(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	handler := New(db, nil)
	requireFields(t, request(t, handler, "/api/sync", 200),
		`"run_id":null`, `"last_sync_id":null`, `"last_sync_status":null`, `"observed_at":null`)
	requireFields(t, request(t, handler, "/api/uploads", 200), `"uploads":[]`, `"total":0`)
	overview := request(t, handler, "/api/overview", 200)
	if !strings.Contains(overview, `"last_sync_at":null`) || !strings.Contains(overview, `"views":null`) {
		t.Fatal(overview)
	}
	if got := request(t, handler, "/api/courses", 200); !strings.Contains(got, `"courses":[]`) {
		t.Fatal(got)
	}
	views := int64(40)
	batch := storage.Batch{AccountID: 1, CatalogLanguage: "en",
		ObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Courses: []storage.Course{
			{ID: 7, Language: "en", Title: "Luke's Podcast", Visibility: "shared"},
			{ID: 3, Language: "en", Title: "Luke's Podcast", Visibility: "private"},
			{ID: 2, Language: "en", Title: "Z"},
		},
		Lessons: []storage.Lesson{
			{CourseID: 7, ID: 10, Title: "Intro", Visibility: "private", Views: &views},
			{CourseID: 7, ID: 11, Title: "End", Visibility: "shared"},
		}}
	add := func(name, status string) {
		t.Helper()
		batch.RunID, batch.Status = name, status
		batch.ObservedAt = batch.ObservedAt.Add(time.Hour)
		if err := db.Import(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	add("1", "complete")
	add("2", "failed")
	requireFields(t, request(t, handler, "/api/sync", 200),
		`"run_id":"1"`, `"last_sync_id":"2"`, `"last_sync_status":"failed"`,
		`"observed_at":"2026-01-01T01:00:00`, `"last_sync_at":"2026-01-01T02:00:00`)
	requireFields(t, request(t, handler, "/api/lessons/11", 200),
		`"id":11`, `"course_id":7`, `"title":"End"`, `"views":null`, `"remote_date":null`,
		`"last_sync_at":"2026-01-01T01:00:00`)
	overview = request(t, handler, "/api/overview", 200)
	requireFields(t, overview, `"courses":3`, `"private_courses":1`, `"lessons":2`,
		`"shared_lessons":1`, `"views":null`, `"last_sync_status":"failed"`)
	for q, expected := range map[string]string{
		"page_size=1":                         `"id":7`,
		"page_size=1&page=2":                  `"id":3`,
		"page=2":                              `"courses":[]`,
		"visibility=private":                  `"id":3`,
		"visibility=unknown":                  `"id":2`,
		"visibility=shared&q=7":               `"id":7`,
		"outcome=unknown":                     `"total":3`,
		"from=2026-01-01":                     `"total":0`,
		"q=" + url.QueryEscape("LUKE's"):      `"total":2`,
		"q=" + url.QueryEscape("'\n.quit\n%"): `"total":0`,
	} {
		if got := request(t, handler, "/api/courses?"+q, 200); !strings.Contains(got, expected) {
			t.Errorf("%s: %s", q, got)
		}
	}
	body := request(t, handler, "/api/courses/7", 200)
	requireFields(t, body, `"views":null`, `"views":40`, `"visibility":"private"`,
		`"upload_history":null`, `"outcome":null`, `"uploaded_at":null`)
	batch.Lessons[1].Views = &views
	add("3", "complete")
	request(t, handler, "/api/chapters?days=6", 400)
	request(t, handler, "/api/chapters?days=1&days=7", 400)
	got := request(t, handler, "/api/chapters?days=7", 200)
	for _, want := range []string{`"days":7`, `"ratio":null`, `"not_shared"`, `"incomplete_window"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	if got := request(t, handler, "/api/overview", 200); !strings.Contains(got, `"views":80`) {
		t.Fatal(got)
	}
	batch.Courses, batch.Lessons = nil, nil
	batch.CatalogLanguage = "fr"
	add("4", "complete")
	request(t, handler, "/api/courses/7", 200)
	batch.CatalogLanguage = "en"
	add("5", "complete")
	request(t, handler, "/api/courses/7", 404)
	request(t, handler, "/api/lessons/11", 404)
}

func TestUploadAPI(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uploads.sqlite")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	batch := storage.Batch{
		AccountID: 1, RunID: "catalog", Status: "complete", CatalogLanguage: "en",
		ObservedAt: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC),
		Courses: []storage.Course{
			{ID: 7, Language: "en", Title: "Example", Visibility: "shared",
				Author: "Lee", Source: "Audio Books", RemoteDate: "2026-01-01"},
			{ID: 8, Language: "en", Title: "Example"},
		},
		Lessons: []storage.Lesson{{CourseID: 7, ID: 10, Title: "Intro"}},
	}
	if err := db.Import(ctx, batch); err != nil {
		t.Fatal(err)
	}
	// Two attempts for course 7 span midnight in Singapore. A third never got an ID.
	const attempts = `INSERT INTO upload_attempts
		(account_id, attempt_id, language, course_id, title, author, source, visibility,
		 started_at, finished_at, outcome, lesson_ids, error_code) VALUES
		(1, 'first', 'en', 7, 'Example', 'Lee', 'Audio Books', 'private',
		 '2026-01-01T15:00:00Z', '2026-01-01T15:01:00Z', 'succeeded', '[10]', NULL),
		(1, 'retry', 'en', 7, 'Example', 'Lee', 'Audio Books', 'private',
		 '2026-01-01T16:00:00Z', '2026-01-01T16:01:00Z', 'uncertain', '[]', 'transport'),
		(1, 'missing', 'en', NULL, 'Example', NULL, NULL, 'private',
		 '2026-01-02T16:00:00Z', '2026-01-02T16:01:00Z', 'failed', '[]', 'rejected');`
	cmd := exec.CommandContext(ctx, "sqlite3", "-batch", "-init", os.DevNull, path, attempts)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("insert attempts: %v: %s", err, out)
	}
	reader, err := storage.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(reader, nil)
	filtered := "/api/courses?q=lee&source=Audio+Books&visibility=shared&outcome=uncertain&from=2026-01-01&to=2026-01-01"
	requireFields(t, request(t, h, filtered, 200), `"total":1`, `"id":7`,
		`"attempt_count":2`, `"outcome":"uncertain"`, `"uploaded_at":"2026-01-01T15:01:00Z"`)
	requireFields(t, request(t, h, "/api/courses/7", 200), `"attempt_id":"retry"`, `"attempt_id":"first"`)
	requireFields(t, request(t, h, "/api/uploads?outcome=failed&source=unknown", 200),
		`"total":1`, `"attempt_id":"missing"`, `"course_id":null`, `"last_sync_at":null`,
		`"lessons":null`, `"error_code":"rejected"`)
	requireFields(t, request(t, h, "/api/uploads?from=2026-01-02&to=2026-01-02", 200),
		`"total":1`, `"attempt_id":"retry"`, `"visibility":"private"`, `"lessons":1`)
	requireFields(t, request(t, h, "/api/uploads?q=10", 200),
		`"total":1`, `"lesson_ids":[10]`, `"attempt_id":"first"`)
	requireFields(t, request(t, h, "/api/uploads?q=Lee&page_size=1&page=2", 200),
		`"total":2`, `"page":2`, `"page_size":1`, `"attempt_id":"first"`)
	requireFields(t, request(t, h, "/api/uploads?page_size=1&page=4", 200),
		`"total":3`, `"uploads":[]`)
}

func TestGuardAndErrors(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "secret.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	h := New(db, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		host, method string
		status       int
	}{
		{"localhost", "GET", 204}, {"localhost:8000", "HEAD", 204}, {"localhost.example", "GET", 403},
		{"127.0.0.1.evil:9000", "GET", 403}, {"127.0.0.1", "POST", 405},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, "/", nil)
		r.Host = tc.host
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%+v: %v", tc, w.Code)
		}
	}
	for _, route := range []string{"/api/courses/", "/api/lessons/"} {
		for _, id := range []string{"", "0", "abc", "-1", "+2", "1/2", "9223372036854775808", "1?account=2"} {
			request(t, h, route+id, 400)
		}
	}
	for _, route := range []string{"/api/courses", "/api/uploads"} {
		for _, query := range []string{
			"page=0", "page=1000001", "page_size=101", "page_size=x", "page=1&page=1",
			"visibility=bad", "outcome=bad", "from=2025-02-29", "to=2026-02", "from=2026-02-01&to=2026-01-31",
			"q=%ZZ", "q=%FF", "q=%00", "q=" + strings.Repeat("x", 513), "source=" + strings.Repeat("x", 513),
			"source=a&source=b", "account=2",
		} {
			request(t, h, route+"?"+query, 400)
		}
	}
	request(t, h, "/api/sync?account=2", 400)
	request(t, h, "/api/unknown", 404)
	t.Setenv("PATH", t.TempDir())
	for _, route := range []string{"/api/overview", "/api/courses", "/api/courses/7", "/api/lessons/11", "/api/uploads", "/api/sync"} {
		if got := request(t, h, route, 500); strings.Contains(got, "sqlite") {
			t.Fatal(got)
		}
	}
}

func TestReportAPI(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "reports.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	views := int64(51)
	b := storage.Batch{AccountID: 1, RunID: "first", ObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Status: "complete",
		Courses:      []storage.Course{{ID: 7, Language: "en", Title: "Test Book"}},
		Lessons:      []storage.Lesson{{CourseID: 7, ID: 8, Visibility: "shared", Views: &views}},
		Transactions: []storage.Transaction{{ID: 3, Kind: "RW", OccurredAt: "2026-01-02", AmountHundredths: 1200}}}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	handler := New(db, nil)
	for _, route := range []string{"/api/trending", "/api/performance"} {
		for _, days := range []string{"", "0", "1", "7", "30", "90"} {
			path := route
			want := `"days":0`
			if days != "" {
				path += "?days=" + days
				want = `"days":` + days
			}
			body := request(t, handler, path, 200)
			if !strings.Contains(body, want) || strings.Contains(body, "rewards") {
				t.Errorf("invalid report: %s", body)
			}
		}
		for _, q := range []string{"days=", "days=7&days=30", "days=-1", "days=14", "days=%ZZ"} {
			request(t, handler, route+"?"+q, 400)
		}
	}
	if body := request(t, handler, "/api/revenue", 200); !strings.Contains(body, `"rewards":1200`) {
		t.Fatal(body)
	}
	request(t, handler, "/api/revenue?account=2", 400)
	t.Setenv("PATH", t.TempDir())
	for _, route := range []string{"/api/trending", "/api/performance", "/api/revenue"} {
		if body := request(t, handler, route, 500); strings.Contains(body, "sqlite") {
			t.Fatal(body)
		}
	}
}

func TestReportDaysWithFilters(t *testing.T) {
	for query, expected := range map[string]int{"scope=lessons": 0, "scope=lessons&status=declining&page=3&days=1": 1} {
		if got, err := ReportDays(query); err != nil || got != expected {
			t.Fatalf("days(%s) = %d, %v", query, got, err)
		}
	}
}
