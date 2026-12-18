package web

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

const readerBase = "https://english-e-reader.net/book/"

func readerFixture(t *testing.T) (*storage.Store, *publishing.Service, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Hour)
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "seed", Status: "complete", ObservedAt: now,
		Courses: []storage.Course{{ID: 7, Language: "en", Title: "Owned", Visibility: "private"}},
		Lessons: []storage.Lesson{{ID: 70, CourseID: 7, Title: "One", Visibility: "private"}},
	}); err != nil {
		t.Fatal(err)
	}

	var sitemap strings.Builder
	sitemap.WriteString("<urlset>")
	for _, slug := range []string{"first", "second", "duplicate", "owned"} {
		fmt.Fprintf(&sitemap, "<url><loc>%s%s</loc><image><title>Book cover of Sea Story by Pat Lane</title></image></url>", readerBase, slug)
	}
	sitemap.WriteString("</urlset>")
	rows, err := discovery.EnglishEReader(ctx, nil, []byte(sitemap.String()), 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ImportDiscovery(ctx, rows); err != nil {
		t.Fatal(err)
	}
	const sql = `INSERT INTO graded_catalog_checks
		SELECT entry ->> '$.source_url', entry ->> '$.metadata.title', strftime('%Y-%m-%dT%H:%M:%S.000000Z','now','-1 minute'),
			CASE WHEN candidate_id LIKE '%duplicate' THEN 'match' ELSE 'no_match' END,
			CASE WHEN candidate_id LIKE '%duplicate' THEN 702 END, NULL FROM discovery_history;
		INSERT INTO upload_attempts(account_id,attempt_id,language,course_id,title,source,visibility,started_at,finished_at,outcome)
			VALUES(1,'a','en',7,'Owned','English-e-reader','private','2024-01-01T12:00:00Z','2024-01-01T12:01:00Z','succeeded');
		INSERT INTO upload_materials VALUES(1,'a',0,'epub','book.epub','owned/book.epub',lower(hex(zeroblob(32))));
		INSERT INTO upload_chapters(account_id,attempt_id,position,lesson_id,audio_state,timestamp_state)
			VALUES(1,'a',1,70,'confirmed','generated');`
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, path, sql).CombinedOutput(); err != nil {
		t.Fatalf("seed duplicate checks: %v %s", err, out)
	}
	runtime, root := t.TempDir(), t.TempDir()
	service, err := publishing.New(db, path, runtime, root)
	if err != nil {
		t.Fatal(err)
	}
	return db, service, runtime
}

func TestReaderDiscoveryUpload(t *testing.T) {
	db, service, runtime := readerFixture(t)
	h := dashboard.New(db, HandlerWithPublisher(db, service))
	const prefix = "/publish/reader/"
	const first = prefix + "first"
	if strings.Contains(discoveryGET(t, Handler(db), "?state=graded", 200), prefix) {
		t.Error("read-only dashboard offered an upload")
	}
	list := discoveryGET(t, h, "?state=graded", 200)
	if !strings.Contains(list, `href="`+first+`"`) || !strings.Contains(list, `href="`+prefix+`second"`) || !strings.Contains(list, "上传课程") ||
		strings.Contains(list, prefix+"duplicate") || strings.Contains(list, prefix+"owned") {
		t.Error("expected upload links only for available books")
	}
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", publishOrigin+path, nil))
		if w.Code != status {
			t.Fatalf("GET %s returned %d, want %d", path, w.Code, status)
		}
		return w.Body.String()
	}
	get(prefix+"missing", 404)
	get(first+"?book=second", 400)
	for _, slug := range []string{"duplicate", "owned"} {
		if strings.Contains(get(prefix+slug, 200), `name="token"`) {
			t.Errorf("duplicate %s offered a form", slug)
		}
	}
	token := func(step string) string {
		t.Helper()
		body := get(first, 200)
		for _, want := range []string{"Sea Story", "私密", `action="` + first + `"`, `name="step" value="` + step + `"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %q for %s", want, step)
			}
		}
		if step == "upload" && !strings.Contains(body, `name="confirm" value="yes" required`) {
			t.Fatal("missing private confirmation")
		}
		m := regexp.MustCompile(`name="token" value="([a-f0-9]{64})"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatal("missing confirmation token")
		}
		return m[1]
	}
	reject := func(status int, path string, form url.Values) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, publishPost(path, form))
		if w.Code != status || service.Latest(1).State != "" {
			t.Fatalf("unsafe POST %s not rejected before worker start (%d)", path, w.Code)
		}
	}
	reject(403, prefix+"second", url.Values{"token": {token("prepare")}, "step": {"prepare"}})
	reject(400, first, url.Values{"token": {token("prepare")}, "step": {"upload"}, "confirm": {"yes"}})

	dir := filepath.Join(service.Root(), "first")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(browserEPUB(t), filepath.Join(dir, "book.epub")); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "metadata.json"), `{"title":"Sea Story","source":"English-e-reader","sourceURL":"`+readerBase+`first"}`)
	audio := filepath.Join(dir, "01.mp3")
	write(audio, "first audio")
	reject(403, first, url.Values{"token": {"bad"}, "step": {"upload"}, "confirm": {"yes"}})
	reject(400, first, url.Values{"token": {token("upload")}, "step": {"upload"}})
	reject(400, first, url.Values{"token": {token("upload")}, "step": {"upload"}, "confirm": {"yes"}, "book": {"other"}})
	stale := token("upload")
	write(audio, "changed audio")
	reject(403, first, url.Values{"token": {stale}, "step": {"upload"}, "confirm": {"yes"}})
	write(filepath.Join(runtime, "blocked-audio.sha256"), fmt.Sprintf("%x\n", sha256.Sum256([]byte("changed audio"))))
	if body := get(first, 200); strings.Contains(body, `name="token"`) || !strings.Contains(body, "录音缺少部分原文") {
		t.Error("held recording offered an upload")
	}
}
