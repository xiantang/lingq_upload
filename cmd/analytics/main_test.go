package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lingq_upload/internal/storage"
)

func TestInterruptedSync(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "analytics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APIKey", "Token fixture")
	interrupted := errors.New("incomplete pagination")
	fetch := func(_ context.Context, token, language string) (storage.Batch, error) {
		if token != "Token fixture" || language != "en" {
			t.Fatal("unexpected configuration")
		}
		return storage.Batch{AccountID: 1, Courses: []storage.Course{{ID: 1, Language: "en"}},
			Lessons: []storage.Lesson{{CourseID: 1, ID: 1}}}, interrupted
	}
	if err := syncCatalog(ctx, db, "en", fetch); !errors.Is(err, interrupted) {
		t.Fatalf("expected fetch failure, got %v", err)
	}
	if got, err := db.Daily(ctx, 1, "en"); err != nil || got != "[]" {
		t.Fatalf("incomplete snapshot leaked into report: %s, %v", got, err)
	}
}

func TestInvalidInput(t *testing.T) {
	t.Setenv("APIKey", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "analytics.sqlite")
	for _, command := range []string{"validate", "daily", "backup"} {
		if err := run(context.Background(), []string{command, "-db", path}); err == nil {
			t.Fatalf("%s accepted missing database", command)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected database: %v", err)
	}
	if err := run(context.Background(), []string{"sync", "-db", path}); err == nil {
		t.Fatal("sync accepted missing key")
	}
	file := filepath.Join(dir, "bad.json")
	for _, raw := range []string{`{"Unknown":"secret"}`, `{} {}`, `{"AccountID":1}`} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run(context.Background(), []string{"import", "-db", path, "-file", file}); err == nil {
			t.Fatal("accepted invalid JSON batch")
		}
	}
}
