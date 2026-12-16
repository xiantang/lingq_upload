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

// TestCourseInspection exercises the private upload inspection shown on
// /courses/{id} using only synthetic fixtures under temporary directories.
func TestCourseInspection(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "inspection.sqlite")
	db, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	views := int64(5)
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "synthetic", ObservedAt: time.Unix(1700000000, 0), Status: "complete",
		Courses: []storage.Course{
			{ID: 7, Language: "en", Title: "Synthetic Inspection", Visibility: "private"},
			{ID: 8, Language: "en", Title: "Other Synthetic", Visibility: "private"},
		},
		Lessons: []storage.Lesson{
			{ID: 701, CourseID: 7, Title: "Synthetic lesson one", Visibility: "private", Views: &views},
			{ID: 702, CourseID: 7, Title: "Synthetic lesson two", Visibility: "private", Views: &views},
		},
	}); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	outside := t.TempDir()
	t.Setenv("LINGQ_MEDIA_ROOT", root)
	for _, rel := range []string{"books/synth-book.epub", "books/audio/synth-01.mp3"} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("synthetic"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "outside-secret.mp3")
	if err := os.WriteFile(secret, []byte("synthetic"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "books", "synth-link-04.mp3")); err != nil {
		t.Fatal(err)
	}

	const (
		shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		shaC = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	fixtures := `PRAGMA foreign_keys=ON;
INSERT INTO upload_attempts(account_id,attempt_id,language,course_id,title,visibility,started_at,finished_at,outcome,lesson_ids) VALUES
 (1,'synth-a1','en',7,'Synthetic Inspection','private','2026-12-01T10:00:00Z','2026-12-01T10:05:00Z','succeeded','[701,702,703]'),
 (1,'synth-other','en',8,'Other Synthetic','private','2026-12-02T10:00:00Z','2026-12-02T10:05:00Z','succeeded','[801]'),
 (2,'synth-a1','en',7,'Foreign Synthetic','private','2026-12-03T10:00:00Z','2026-12-03T10:05:00Z','succeeded','[701]');
INSERT INTO upload_chapters(account_id,attempt_id,position,heading,lesson_id,alignment,audio_state,timestamp_state) VALUES
 (1,'synth-a1',4,'Synthetic Heading Four',NULL,'review','uncertain','unknown'),
 (1,'synth-a1',3,'Synthetic Heading Three',703,'ordered','confirmed','unknown'),
 (1,'synth-a1',2,'Synthetic Heading Two',702,'ordered','confirmed','unknown'),
 (1,'synth-a1',1,'Synthetic Heading One',701,'ordered','confirmed','requested'),
 (1,'synth-other',1,'OtherCourseHeading',801,'ordered','confirmed','generated'),
 (2,'synth-a1',1,'ForeignAccountHeading',701,'ordered','confirmed','generated');
INSERT INTO upload_materials(account_id,attempt_id,position,kind,filename,relative_path,sha256) VALUES
 (1,'synth-a1',0,'epub','synth-book.epub','books/synth-book.epub','` + shaA + `'),
 (1,'synth-a1',0,'cover','synth-cover.jpg','books/synth-cover.jpg','` + shaB + `'),
 (1,'synth-a1',1,'audio','synth-01.mp3','books/audio/synth-01.mp3','` + shaC + `'),
 (1,'synth-a1',2,'audio','synth-02.mp3','../escape-dir/synth-02.mp3','` + shaA + `'),
 (1,'synth-a1',3,'audio','synth-03.mp3','` + secret + `','` + shaB + `'),
 (1,'synth-a1',4,'audio','synth-link-04.mp3','books/synth-link-04.mp3','` + shaC + `'),
 (2,'synth-a1',1,'audio','foreign-audio.mp3','books/audio/synth-01.mp3','` + shaA + `');`
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, dbPath, fixtures).CombinedOutput(); err != nil {
		t.Fatalf("insert inspection fixtures: %v %s", err, out)
	}

	h := dashboard.New(db, Handler(db))
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s returned %d", path, w.Code)
		}
		return w.Body.String()
	}

	body := get("/courses/7")
	for _, want := range []string{
		"Synthetic Heading One", "Synthetic Heading Two", "Synthetic Heading Three",
		"synth-book.epub", "synth-cover.jpg", "synth-01.mp3",
		"文件缺失", "已请求", "时间戳未知", "尚未同步", "未检查",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/courses/7 missing %q", want)
		}
	}
	one := strings.Index(body, "Synthetic Heading One")
	two := strings.Index(body, "Synthetic Heading Two")
	three := strings.Index(body, "Synthetic Heading Three")
	four := strings.Index(body, "Synthetic Heading Four")
	if one < 0 || !(one < two && two < three && (four < 0 || three < four)) {
		t.Errorf("chapters not in position order: %d %d %d %d", one, two, three, four)
	}
	for _, leak := range []string{
		shaA, shaB, shaC, shaA[:16], shaC[:16], root, outside, "books/", "escape-dir", "../",
		"outside-secret", "OtherCourseHeading", "ForeignAccountHeading", "foreign-audio",
	} {
		if strings.Contains(body, leak) {
			t.Errorf("/courses/7 exposes %q", leak)
		}
	}

	// Another course of the same account still shows its own chapters.
	if !strings.Contains(get("/courses/8"), "OtherCourseHeading") {
		t.Errorf("/courses/8 missing its own chapter heading")
	}

	api := get("/api/courses/7")
	for _, leak := range []string{
		shaA, shaB, shaC, "synth-book.epub", "synth-cover.jpg", "synth-01.mp3",
		"Synthetic Heading", "books/", "escape-dir", root, outside, "文件缺失", "已请求",
	} {
		if strings.Contains(api, leak) {
			t.Errorf("/api/courses/7 exposes inspection metadata %q", leak)
		}
	}
}

// TestCourseInspectionWithoutMediaRoot checks that file states are not
// guessed when no media root is configured.
func TestCourseInspectionWithoutMediaRoot(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "inspection.sqlite")
	db, err := storage.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "synthetic", ObservedAt: time.Unix(1700000000, 0), Status: "complete",
		Courses: []storage.Course{{ID: 7, Language: "en", Title: "Synthetic Inspection", Visibility: "private"}},
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LINGQ_MEDIA_ROOT", "")
	fixtures := `INSERT INTO upload_attempts(account_id,attempt_id,language,course_id,title,visibility,started_at,finished_at,outcome,lesson_ids) VALUES
 (1,'synth-a1','en',7,'Synthetic Inspection','private','2026-12-01T10:00:00Z','2026-12-01T10:05:00Z','succeeded','[]');
INSERT INTO upload_materials(account_id,attempt_id,position,kind,filename,relative_path,sha256) VALUES
 (1,'synth-a1',0,'epub','synth-book.epub','books/synth-book.epub','dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd');`
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, dbPath, fixtures).CombinedOutput(); err != nil {
		t.Fatalf("insert inspection fixtures: %v %s", err, out)
	}
	h := dashboard.New(db, Handler(db))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/courses/7", nil))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "synth-book.epub") || strings.Contains(body, "文件缺失") ||
		strings.Contains(body, "books/") || strings.Contains(body, "dddddddd") {
		t.Errorf("without media root: code %d, expected basename shown and no missing-file guess", w.Code)
	}
}
