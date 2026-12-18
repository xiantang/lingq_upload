package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

const (
	publishOrigin     = "http://127.0.0.1:8765"
	publishChangePath = "/publish/course/7"
	publishReviewPath = "/publish/review/7"
)

func publishingFixture(t *testing.T) *publishHandler {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fixture.sqlite")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	position := int64(1)
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "fixture", ObservedAt: time.Unix(1700000000, 0), Status: "complete",
		Courses: []storage.Course{{ID: 7, Language: "en", Title: "Seed", Visibility: "private"}},
		Lessons: []storage.Lesson{{ID: 70, CourseID: 7, Title: "Opening", Visibility: "private", ChapterPosition: &position}},
	}); err != nil {
		t.Fatal(err)
	}
	// No credentials or executables are present. Only a local review may succeed.
	runtime := t.TempDir()
	service, err := publishing.New(db, path, runtime, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if files, err := os.ReadDir(runtime); err != nil || len(files) != 0 || service.Latest(1).State != "" {
			t.Errorf("unexpected publishing job or worker files: %v, %v", files, err)
		}
	})
	return &publishHandler{db: db, service: service, nonces: make(map[string]grant)}
}

func publishRequest(t *testing.T, h *publishHandler, r *http.Request, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	dashboard.New(h.db, h).ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s returned %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("publishing response must not be cached")
	}
	return w.Body.String()
}

func publishGrant(t *testing.T, h *publishHandler, action string) string {
	t.Helper()
	page := "/publish"
	if action == publishChangePath || action == publishReviewPath {
		page = publishChangePath
	}
	body := publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+page, nil), http.StatusOK)
	re := regexp.MustCompile(`<form action="` + regexp.QuoteMeta(action) + `"[^>]*>\s*<input type="hidden" name="token" value="([a-f0-9]{64})"`)
	match := re.FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("missing form grant for %s", action)
	}
	return match[1]
}

func publishPost(path string, form url.Values) *http.Request {
	r := httptest.NewRequest("POST", publishOrigin+path, strings.NewReader(form.Encode()))
	r.Header.Set("Origin", publishOrigin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestPublishRejectsUntrustedRequests(t *testing.T) {
	h := publishingFixture(t)
	const upload = "/publish/upload"
	for _, tc := range []struct {
		name  string
		alter func(*http.Request)
	}{
		{"other origin", func(r *http.Request) { r.Header.Set("Origin", "http://invalid.example") }},
		{"missing origin", func(r *http.Request) { r.Header.Del("Origin") }},
		{"two origins", func(r *http.Request) { r.Header.Add("Origin", publishOrigin) }},
		{"cross site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
		{"other peer", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.1"); r.RemoteAddr = "192.0.2.2:4567" }},
		{"query", func(r *http.Request) { r.URL.RawQuery = "visibility=shared" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := publishPost(upload, url.Values{"token": {publishGrant(t, h, upload)}, "confirm": {"yes"}, "book": {strings.Repeat("a", 64)}})
			tc.alter(r)
			publishRequest(t, h, r, http.StatusForbidden)
		})
	}
}

func TestPublishGrantsAreScopedAndSingleUse(t *testing.T) {
	h := publishingFixture(t)
	const upload = "/publish/upload"
	post := func(token string, status int) {
		t.Helper()
		// A valid token reaches confirmation validation; never start an upload.
		publishRequest(t, h, publishPost(upload, url.Values{"token": {token}}), status)
	}
	post("", 403)
	post(publishGrant(t, h, "/publish/stage"), 403)
	expired := publishGrant(t, h, upload)
	g := h.nonces[expired]
	g.expires = time.Now().Add(-time.Minute)
	h.nonces[expired] = g
	post(expired, 403)
	wrongAccount := publishGrant(t, h, upload)
	g = h.nonces[wrongAccount]
	g.account++
	h.nonces[wrongAccount] = g
	post(wrongAccount, 403)
	once := publishGrant(t, h, upload)
	post(once, 400)
	post(once, 403)
}

func TestPublishUploadDisallowsOverrides(t *testing.T) {
	h := publishingFixture(t)
	const upload = "/publish/upload"
	for _, extra := range []url.Values{
		{"visibility": {"shared"}}, {"status": {"external"}}, {"path": {"/tmp/book"}},
		{"book": {"../other"}}, {"confirm": {"yes", "yes"}}, {"token": {"duplicated"}},
	} {
		form := url.Values{"token": {publishGrant(t, h, upload)}, "confirm": {"yes"}, "book": {strings.Repeat("1", 64)}}
		for key, values := range extra {
			form[key] = append(form[key], values...)
		}
		publishRequest(t, h, publishPost(upload, form), 400)
	}
}

func TestPublishReviewAndVisibilityAreSeparate(t *testing.T) {
	h := publishingFixture(t)
	for _, path := range []string{"/publish/upload", "/publish/stage", publishReviewPath} {
		publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+path, nil), 404)
	}
	check := func(approved bool) {
		t.Helper()
		batch, rights, err := h.db.Publication(context.Background(), 7)
		if err != nil || publishing.Shareable(rights) != approved || batch.Courses[0].Visibility != "private" || batch.Lessons[0].Visibility != "private" {
			t.Fatalf("unexpected rights or visibility for approved=%v: %v", approved, err)
		}
	}
	publishRequest(t, h, publishPost(publishChangePath, url.Values{
		"token": {publishGrant(t, h, publishChangePath)}, "visibility": {"shared"}, "confirm": {"yes"},
	}), 403)
	check(false)
	stale := publishGrant(t, h, publishChangePath)
	review := url.Values{
		"token": {publishGrant(t, h, publishReviewPath)}, "source": {"Synthetic edition"}, "reviewer": {"Fixture"},
		"evidence": {"Synthetic permission"}, "territories": {"worldwide"},
	}
	publishRequest(t, h, publishPost(publishReviewPath, review), 400)
	check(false)
	review.Set("confirm", "yes")
	review.Set("token", publishGrant(t, h, publishReviewPath))
	publishRequest(t, h, publishPost(publishReviewPath, review), 303)
	check(true)
	publishRequest(t, h, publishPost(publishReviewPath, review), 403)
	// A token minted against old evidence cannot apply the new approval.
	publishRequest(t, h, publishPost(publishChangePath, url.Values{
		"token": {stale}, "visibility": {"shared"}, "confirm": {"yes"},
	}), 403)
	publishRequest(t, h, publishPost(publishChangePath, url.Values{
		"token": {publishGrant(t, h, publishChangePath)}, "visibility": {"shared"},
	}), 400)
	check(true)
}
