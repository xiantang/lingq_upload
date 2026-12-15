package web

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

func TestDashboard(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "fixture.sqlite"))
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
		Courses: []storage.Course{{ID: 1, Language: "en", Title: "Alice <script>", Visibility: "shared", Level: "Beginner 1"}, {ID: 2, Language: "en", Title: "Garden", Visibility: "private"}},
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
	check("/reviews", 200, "尚未导入授权记录", "0 / 5", localCourse, course)
	check("/chapters", 200, "顺序未知", course)
	check("/chapters?course=1", 200, "含未分享课时", localLesson, course, privateLesson, sharedLesson)
	check("/chapters?course=2", 404, "找不到这门课程")
	check("/chapters?course=1&days=7", 200, "有效日间隔 0 / 7")
	check("/uploads", 200, "暂无本地上传日志")
	check("/reports", 200, "2,468")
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
	if os.Getenv("LINGQ_BROWSER_TEST") == "1" {
		server := httptest.NewServer(handler)
		defer server.Close()
		cmd := exec.Command("node", "browser-test.mjs", server.URL)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("browser: %v\n%s", err, out)
		}
	}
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
