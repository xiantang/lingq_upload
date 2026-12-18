package web

import (
	"archive/zip"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

func TestDashboard(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "fixture.sqlite")
	db, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	handler := dashboard.New(db, Handler(db))
	check := func(path string, status int, contents ...string) {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("GET %s returned %d, expected %d", path, w.Code, status)
		}
		body := w.Body.String()
		for _, content := range contents {
			if !strings.Contains(body, content) {
				t.Errorf("GET %s missing %q", path, content)
			}
		}
	}
	check("/", 200, "还没有完整快照")
	check("/reports", 200, "还没有完整快照", "上传与审核")
	check("/reports?invalid=1", 400, "筛选条件无效")
	check("/reviews?status=other", 400, "筛选条件无效")
	check("/revenue", 200, "还没有积分流水")
	check("/trending?days=6", 400, "筛选条件无效")
	check("/performance?days=abc", 400, "筛选条件无效")
	check("/chapters", 200, "当前没有已分享的课时")
	check("/chapters?days=4", 400, "筛选条件无效")
	check("/chapters?course=-1", 400, "筛选条件无效")
	check("/reviews", 200, "尚无需要审核的课程")
	views := int64(1234)
	b := storage.Batch{
		AccountID: 1, RunID: "fixture", ObservedAt: time.Unix(1700000000, 0), Status: "complete",
		Courses: []storage.Course{{ID: 1, Language: "en", Title: "Alice <script>", Visibility: "shared", Level: "Beginner 1", Author: "Taylor", Source: "Press", RemoteDate: "2023-02-01"}, {ID: 2, Language: "en", Title: "Garden", Visibility: "private", Author: "Taylor", Source: "Press", RemoteDate: "2023-03-12"}},
		Lessons: []storage.Lesson{
			{ID: 101, CourseID: 1, Title: "Down the rabbit hole", Visibility: "private", Views: &views},
			{ID: 102, CourseID: 1, Title: "A second chapter", Visibility: "shared", Views: &views},
		},
	}
	balance := int64(123450)
	b.ExpectedBalanceHundredths = &balance
	b.Transactions = []storage.Transaction{{ID: 22, Kind: "RW", AmountHundredths: balance, OccurredAt: "2023-11-01T12:00:00"}}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	const (
		course        = `href="https://www.lingq.com/en/learn/en/web/library/course/1"`
		privateCourse = `href="https://www.lingq.com/en/learn/en/web/library/course/2"`
		privateLesson = `href="https://www.lingq.com/en/learn/en/web/reader/101"`
		sharedLesson  = `href="https://www.lingq.com/en/learn/en/web/reader/102"`
		localCourse   = `href="/courses/1"`
		localLesson   = `href="/courses/1#lesson-102"`
	)
	check("/", 200, "Alice &lt;script&gt;", localCourse, course)
	check("/courses?page_size=1", 200, "下一页", localCourse, course)
	check("/courses?q=Garden", 200, "Garden", privateCourse)
	check("/courses/1", 200, "Down the rabbit hole", course, privateLesson, sharedLesson)
	check("/courses/2", 200, "此课程暂无课时", privateCourse)
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, CatalogLanguage: "en", RunID: "retry", Status: "failed",
		ObservedAt: b.ObservedAt.Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/reviews", "/courses", "/reports", "/uploads"} {
		check(path, 200, "最近完整同步 · 2023-11-15 06:13 SGT", "最近一次同步未完成（2023-11-15 07:13 SGT）")
	}
	check("/reviews", 200, "尚未导入授权记录", "0 / 5", localCourse, course)
	check("/chapters", 200, "顺序未知", course)
	check("/chapters?course=1", 200, "含未分享课时", localLesson, course, privateLesson, sharedLesson)
	check("/chapters?course=2", 404, "找不到这门课程")
	check("/chapters?course=1&days=7", 200, "有效日间隔 0 / 7")
	check("/uploads", 200, "暂无本地上传日志", "已同步课程", localCourse)
	check("/courses?q=101", 200, localCourse)
	check("/courses?q=Taylor&source=Press&outcome=unknown&from=2023-01-01&to=2023-12-31&page_size=1", 200,
		`href="/courses?from=2023-01-01&amp;outcome=unknown&amp;page=2&amp;page_size=1&amp;q=Taylor&amp;source=Press&amp;to=2023-12-31"`)
	check("/uploads?from=2025-01-10&to=2025-01-02", 400, "筛选条件无效")
	check("/courses?source=Missing", 200, `value="Missing" selected`, "没有符合条件的课程")
	check("/uploads?outcome=failed", 200, "没有符合条件的上传记录")
	check("/reports", 200, "2,468", "完整快照已超过 36 小时", "待核实版权", "缺少前一天的完整快照",
		`href="/lessons?visibility=shared"`, `href="/courses?visibility=private"`, `href="/reviews?status=pending"`)
	check("/reviews?status=pending", 200, "清单仅显示待核实课程", localCourse)
	check("/revenue", 200, "1,234.50")
	check("/revenue", 200, "余额已核对")
	check("/trending", 200, "Alice &lt;script&gt;", localCourse, course)
	check("/trending?days=7", 200, "有效日间隔 0 / 7")
	check("/trending?days=7&status=inactive", 200, "没有符合条件的记录")
	check("/trending?scope=lessons", 200, "A second chapter", localLesson, sharedLesson, course)
	check("/performance", 200, "100.0%", localCourse, course)
	check("/performance?days=30", 200, "0 / 1")
	check("/courses?visibility=invalid", 400, "筛选条件无效")
	check("/courses/99", 404, "找不到这门课程")
	const attempts = `INSERT INTO upload_attempts(account_id,attempt_id,language,course_id,title,source,
		visibility,started_at,finished_at,outcome,lesson_ids,error_code) VALUES
		(1,'attempt-1','en',1,'Demo <script>','Press','private','2024-01-01T11:00:00Z','2024-01-01T11:03:00Z','succeeded','[102]',NULL),
		(1,'attempt-2','en',1,'Demo <script>','Press','private','2024-02-01T10:00:00Z','2024-02-01T10:03:00Z','uncertain','[]','transport'),
		(1,'attempt-3','en',NULL,'Unlinked','Press','private','2024-02-01T17:00:00Z','2024-02-01T17:01:00Z','failed','[]','rejected');
		INSERT INTO upload_chapters(account_id,attempt_id,position,heading,lesson_id,alignment,audio_state,timestamp_state)
		VALUES(1,'attempt-1',1,'Demo Chapter',102,'ordered','confirmed','requested');
		INSERT INTO upload_materials(account_id,attempt_id,position,kind,filename,sha256)
		VALUES(1,'attempt-1',1,'audio','demo.mp3',lower(hex(zeroblob(32))));`
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, dbPath, attempts).CombinedOutput(); err != nil {
		t.Fatalf("insert upload fixtures: %v %s", err, out)
	}
	check("/courses?q=1", 200, "上传需核对 · 上次成功 2024-01-01 19:03")
	check("/reports", 200, `href="/uploads?outcome=failed">1 次`, `href="/uploads?outcome=uncertain">1 次`)
	check("/uploads", 200, "尚无 LingQ 课程 ID", "Demo &lt;script&gt;", "服务拒绝请求", "连接中断", sharedLesson)
	check("/courses/1", 200, "上传记录 · 2 次", "2024-01-01 19:03", "最近需核对", "attempt-2")
	check("/uploads?outcome=failed&from=2024-02-02&to=2024-02-02", 200, "Unlinked", "共 1 次上传")
	if os.Getenv("LINGQ_BROWSER_TEST") == "1" {
		dir := t.TempDir()
		discoveryFixture(t, db, dir)
		if err := db.ImportDiscovery(ctx, []discovery.Entry{storybooksBrowserEntry()}); err != nil {
			t.Fatal(err)
		}
		insertGradedMatch(t, dbPath)
		// A second book by the same author lets the filtered results exercise
		// both the public-match warning and a private preparation link.
		readers, err := db.DiscoveryHistory(ctx, "englishereader:rain-at-sea")
		if err != nil || len(readers) != 1 {
			t.Fatalf("expected one browser reader fixture: %v", err)
		}
		const id, title = "englishereader:morning-ferry", "Morning Ferry"
		const link = "https://english-e-reader.net/book/morning-ferry"
		book := &readers[0]
		book.WorkID, book.EditionID, book.SourceURL = id, id, link
		book.Document.SourceURL, book.Document.Title = link, title
		candidate := book.Document.Candidate
		candidate.ID, candidate.Work.Title, candidate.Edition.Title = id, title, title
		if err := db.ImportDiscovery(ctx, readers); err != nil {
			t.Fatal(err)
		}
		const checkReader = `INSERT INTO graded_catalog_checks (source_url,title,checked_at,result)
			VALUES ('` + link + `','` + title + `',strftime('%Y-%m-%dT%H:%M:%S.000000Z','now','-1 minute'),'no_match');`
		if out, err := exec.Command("sqlite3", "-init", os.DevNull, dbPath, checkReader).CombinedOutput(); err != nil {
			t.Fatalf("insert browser reader check: %v %s", err, out)
		}
		// A private course with no evidence must offer visibility controls
		// without allowing a submission to the shared library.
		b.RunID, b.ObservedAt = "browser", b.ObservedAt.Add(time.Second)
		position := int64(1)
		silent := int64(0)
		b.Lessons = append(b.Lessons, storage.Lesson{
			ID: 201, CourseID: 2, Title: "First seed", Visibility: "private", ChapterPosition: &position, DurationSeconds: &silent,
		})
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
		media := t.TempDir()
		t.Setenv("APIKey", "")
		t.Setenv("LINGQ_MEDIA_ROOT", media)
		publisher, err := publishing.New(db, dbPath, t.TempDir(), media)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(dashboard.New(db, HandlerWithPublisher(db, publisher, dir)))
		defer server.Close()
		cmd := exec.Command("node", "browser-test.mjs", server.URL, browserEPUB(t))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("browser: %v\n%s", err, out)
		}
		books, err := publishing.Books(media)
		if err != nil || len(books) != 1 || books[0].Title != "Test <Garden>" || books[0].Tracks != 1 {
			t.Fatalf("browser staging did not produce the expected local book: %+v, %v", books, err)
		}
		batch, review, err := db.Publication(ctx, 2)
		if err != nil || !publishing.Shareable(review) || batch.Courses[0].Visibility != "private" || publisher.Latest(1).State != "" {
			t.Fatalf("expected a locally reviewed private course and no LingQ operation: %v", err)
		}
	}
}

func browserEPUB(t *testing.T) string {
	t.Helper()
	filename := filepath.Join(t.TempDir(), "fixture.epub")
	file, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(file)
	for _, member := range []struct{ name, data string }{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<container><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`},
		{"book.opf", `<package><manifest><item href="one.xhtml" id="one" media-type="application/xhtml+xml"/></manifest></package>`},
		{"one.xhtml", "<p>First seed</p>"},
	} {
		entry, err := w.Create(member.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, member.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestRightsRegisterRemainsPrivate(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "reviews.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "x", Status: "complete", ObservedAt: time.Unix(1700000000, 0),
		Courses: []storage.Course{{ID: 3, Language: "en", Title: "Demo", Visibility: "shared"}},
	}); err != nil {
		t.Fatal(err)
	}
	err = db.ImportRights(ctx, []byte(`{"account_id":1,"courses":[{"id":3,"assets":[{
		"asset":"text","source":"secret-source","evidence":"secret-evidence",
		"reviewer":"secret-reviewer","territories":["secret-territory"],"decision":"unverified"
	}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	h := dashboard.New(db, Handler(db))
	for path, code := range map[string]int{"/reviews": 200, "/api/rights": 404, "/api/courses/3": 200} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != code || strings.Contains(w.Body.String(), "secret-") {
			t.Fatalf("%s returned %d or leaked a private field", path, w.Code)
		}
	}
}
