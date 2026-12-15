package storage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupRestore(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Lessons = append(b.Lessons, Lesson{ID: 21, CourseID: 10, Visibility: "shared"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	backup := filepath.Join(dir, "private copies", "today's backup.sqlite")
	if err := db.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, "DELETE FROM point_transactions;", "")
	if err := db.Backup(ctx, backup); err == nil {
		t.Fatal("overwrote an existing snapshot")
	}
	if err := Restore(ctx, backup, db.path); err == nil {
		t.Fatal("overwrote the live database")
	}
	restored := filepath.Join(dir, "restored.sqlite")
	if err := Restore(ctx, backup, restored); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{backup, restored} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("unexpected snapshot permissions: %v, %v", info, err)
		}
	}
	copyDB := &Store{path: restored}
	checkSQL(t, copyDB, "SELECT count(*) FROM courses; SELECT count(*) FROM lessons; SELECT sum(amount_hundredths) FROM point_transactions;", "1\n2\n-12345")
	checkSQL(t, db, "SELECT count(*) FROM point_transactions;", "0")
}

func TestValidateCatalog(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses = append(b.Courses, Course{ID: 11, Language: "en"})
	b.Lessons = append(b.Lessons, Lesson{ID: 22, CourseID: 11})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	b = sample()
	b.RunID = "second"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	b.Lessons = append(b.Lessons, Lesson{ID: 21, CourseID: 10})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.Status, b.RunID = "partial", "third"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	report, err := db.Validate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Courses, Lessons map[string]int
		MissingCourses   []map[string]int `json:"missing_courses"`
		MissingLessons   []map[string]int `json:"missing_lessons"`
		Balance          int              `json:"balance_hundredths"`
	}
	if err := json.Unmarshal([]byte(report), &got); err != nil {
		t.Fatal(err)
	}
	if got.Courses["shared"] != 1 || got.Lessons["private"] != 1 || got.Lessons["unknown"] != 1 ||
		len(got.MissingCourses) != 1 || got.MissingCourses[0]["course_id"] != 11 ||
		len(got.MissingLessons) != 1 || got.MissingLessons[0]["lesson_id"] != 22 || got.Balance != -12345 {
		t.Fatalf("unexpected report: %s", report)
	}
}

func TestRejectInvalidBackup(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, "PRAGMA foreign_keys=OFF; DELETE FROM lessons;", "")
	if _, err := db.Validate(ctx); err == nil {
		t.Fatal("ignored missing lesson ID")
	}
	dest := filepath.Join(t.TempDir(), "recovered.sqlite")
	if err := Restore(ctx, db.path, dest); err == nil {
		t.Fatal("accepted broken foreign keys")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("unexpected destination: %v", err)
	}
}

func TestRestoreRequiresCleanDestination(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	dest := filepath.Join(t.TempDir(), "recovered.sqlite")
	if err := os.WriteFile(dest+"-wal", []byte("previous database"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, db.path, dest); err == nil {
		t.Fatal("accepted a stale WAL file")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("unexpected destination: %v", err)
	}
}

func TestValidateEmptyLanguage(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses = append(b.Courses, Course{ID: 11, Language: "fr", Visibility: "private"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	empty := Batch{AccountID: 1, RunID: "empty", ObservedAt: b.ObservedAt.Add(time.Hour), Status: "complete", CatalogLanguage: "en"}
	if err := db.Import(ctx, empty); err != nil {
		t.Fatal(err)
	}
	report, err := db.Validate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Courses, Lessons map[string]int
		MissingLessons   []map[string]int `json:"missing_lessons"`
	}
	if err := json.Unmarshal([]byte(report), &got); err != nil {
		t.Fatal(err)
	}
	if got.Courses["private"] != 1 || len(got.Courses) != 1 || len(got.Lessons) != 0 || len(got.MissingLessons) != 1 {
		t.Fatalf("unexpected report after empty catalog: %s", report)
	}
}
