package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	if w.Code != want || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("%s returned %d: %s", target, w.Code, body)
	}
	return body
}

func TestCatalogAPI(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	handler := New(db, nil)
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
	overview = request(t, handler, "/api/overview", 200)
	for _, field := range []string{`"courses":3`, `"private_courses":1`, `"lessons":2`, `"shared_lessons":1`, `"views":null`, `"last_sync_status":"failed"`} {
		if !strings.Contains(overview, field) {
			t.Errorf("missing %s in %s", field, overview)
		}
	}
	for q, expected := range map[string]string{
		"page_size=1":                         `"id":7`,
		"page_size=1&page=2":                  `"id":3`,
		"page=2":                              `"courses":[]`,
		"visibility=private":                  `"id":3`,
		"visibility=unknown":                  `"id":2`,
		"visibility=shared&q=7":               `"id":7`,
		"q=" + url.QueryEscape("LUKE's"):      `"total":2`,
		"q=" + url.QueryEscape("'\n.quit\n%"): `"total":0`,
	} {
		if got := request(t, handler, "/api/courses?"+q, 200); !strings.Contains(got, expected) {
			t.Errorf("%s: %s", q, got)
		}
	}
	body := request(t, handler, "/api/courses/7", 200)
	for _, field := range []string{`"views":null`, `"views":40`, `"visibility":"private"`, `"upload_history":null`} {
		if !strings.Contains(body, field) {
			t.Errorf("missing %s in %s", field, body)
		}
	}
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
	for _, suffix := range []string{"/abc", "/-1", "?page=0", "?page_size=101", "?visibility=bad", "?page_size=x", "?q=%ZZ"} {
		request(t, h, "/api/courses"+suffix, 400)
	}
	request(t, h, "/api/unknown", 404)
	t.Setenv("PATH", t.TempDir())
	if got := request(t, h, "/api/overview", 500); strings.Contains(got, "sqlite") {
		t.Fatal(got)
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
