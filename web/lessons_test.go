package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
)

func TestLessonList(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "lessons.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(db)
	check := func(query string, code int, want ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/lessons"+query, nil))
		if w.Code != code {
			t.Fatalf("%s returned %d, want %d", query, w.Code, code)
		}
		for _, text := range want {
			if !strings.Contains(w.Body.String(), text) {
				t.Errorf("%s missing %q", query, text)
			}
		}
	}
	check("", 200, "<h1>课时库</h1>", "还没有完整快照")
	b := storage.Batch{AccountID: 1, RunID: "first", CatalogLanguage: "en", Status: "complete",
		ObservedAt: time.Unix(1700000000, 0),
		Courses:    []storage.Course{{ID: 7, Language: "en", Title: "Book <A>"}},
		Lessons: []storage.Lesson{
			{ID: 99, CourseID: 7, Title: "A <script>"},
			{ID: 100, CourseID: 7, Title: "Another", Visibility: "pending"},
		}}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	check("?q=book&visibility=other&page_size=1", 200, "Book &lt;A&gt;", "A &lt;script&gt;", "共 2 节课",
		`href="/courses/7#lesson-99"`, `href="/courses/7"`, `value="other" selected`,
		`href="https://www.lingq.com/en/learn/en/web/reader/99"`,
		`href="/lessons?page=2&amp;page_size=1&amp;q=book&amp;visibility=other"`)
	check("?visibility=shared", 200, "最近完整同步 · 2023-11-15 06:13 SGT", "没有符合条件的课时")
	for _, query := range []string{"?page=0", "?page_size=101", "?q=%FF", "?visibility=unknown",
		"?source=x", "?q=one&q=two", "?outcome=failed", "?bad=x", "?audio=all", "?audio=missing&audio=missing"} {
		check(query, 400, "筛选条件无效")
	}
	b.RunID, b.ObservedAt = "empty", b.ObservedAt.Add(time.Hour)
	b.Courses, b.Lessons = nil, nil
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	check("", 200, "没有符合条件的课时", "共 0 节课")
	t.Setenv("PATH", t.TempDir())
	check("", 500, "暂时无法读取本地数据")
}

func TestLessonAudioFilter(t *testing.T) {
	fixture := audioFixture(t)
	h := HandlerWithPublisher(fixture.db, fixture.service)
	get := func(h http.Handler, query string) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/lessons"+query, nil))
		if w.Code != 200 {
			t.Fatalf("GET /lessons%s returned %d", query, w.Code)
		}
		return w.Body.String()
	}
	if body := get(h, ""); strings.Count(body, `href="/publish/audio/`) != 2 || !strings.Contains(body, "生成课时音频") {
		t.Error("expected actions only on the two eligible lessons")
	}
	first := get(h, "?audio=missing&q=Seed&page_size=1")
	for _, want := range []string{`value="missing" selected`, "共 2 节课", `href="/publish/audio/7/70"`,
		`href="/lessons?audio=missing&amp;page=2&amp;page_size=1&amp;q=Seed"`} {
		if !strings.Contains(first, want) {
			t.Errorf("missing %q", want)
		}
	}
	second := get(h, "?audio=missing&q=Seed&page_size=1&page=2")
	if !strings.Contains(second, `href="/publish/audio/7/71"`) || strings.Contains(second, "Narrated") {
		t.Error("page 2 lost the audio filter")
	}
	readOnly := get(Handler(fixture.db), "?audio=missing")
	if !strings.Contains(readOnly, "共 2 节课") || !strings.Contains(readOnly, ">清除</a>") || strings.Contains(readOnly, "/publish/audio/") {
		t.Error("read-only filter should offer no audio actions")
	}
}
