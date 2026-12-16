package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/storage"
)

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFingerprint(t *testing.T) {
	files := make(fileSet)
	root := t.TempDir()
	first := filepath.Join(root, "first")
	writeFile(t, first, []byte("a"))
	writeFile(t, filepath.Join(root, "second"), []byte("b"))
	writeFile(t, filepath.Join(root, "empty"), nil)
	if err := os.Symlink(first, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "linked_dir")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", ".", "..", "../first", first, "dir/../first", "link", "linked_dir/first", "empty", "missing", ".env"} {
		if _, ok := files.fingerprint(root, candidate.Asset{Path: path}); ok {
			t.Fatalf("unexpected fingerprint for %q", path)
		}
	}
	one := sha256.Sum256([]byte("a"))
	two := sha256.Sum256([]byte("b"))
	expect := digest(append(one[:], two[:]...))
	got, ok := files.fingerprint(root, candidate.Asset{Paths: []string{"first", "second"}})
	if !ok || got != expect {
		t.Fatalf("unexpected ordered fingerprint %s", got)
	}
	reversed, ok := files.fingerprint(root, candidate.Asset{Paths: []string{"second", "first"}})
	if !ok || reversed == got {
		t.Fatal("track order did not affect recording fingerprint")
	}
}

func TestReviewRechecksExpiredRights(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "review.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := candidate.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	doc.Candidate.Policy.ExpiresOn = "2026-01-01"
	file := filepath.Join(dir, "metadata.json")
	b, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, b)
	writeFile(t, filepath.Join(dir, "sample.txt"), []byte("sample"))
	now := time.Date(2026, 1, 1, 15, 59, 59, 0, time.UTC)
	report, err := Inspect(ctx, db, 7, file, now)
	if err != nil || report.Confirmation == "" || len(report.Fingerprints) != 3 {
		t.Fatalf("preview failed %v %v", err, report.Blockers)
	}
	if err = Approve(ctx, db, 7, file, report.Confirmation, "Review team", "Test record", now); err != nil {
		t.Fatal(err)
	}
	if err = CheckShared(ctx, db, 7, file, now); err != nil {
		t.Fatal(err)
	}
	tomorrow := now.Add(time.Second)
	stale, err := Inspect(ctx, db, 7, file, tomorrow)
	if err != nil || stale.Status != "stale" || stale.Confirmation != "" || stale.Rights.Eligible {
		t.Fatalf("expired review was not invalidated: %v %s", err, stale.Status)
	}
	if err = CheckShared(ctx, db, 7, file, tomorrow); err == nil {
		t.Fatal("allowed expired approval")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(ctx, db, 7, doc.Candidate.ID, stale.LastEvent, "Review team", "Expiry"); err != nil {
		t.Fatal(err)
	}
}

func TestFileSetRejectsAtomicReplacement(t *testing.T) {
	for _, name := range []string{"metadata.json", "first.mp3", "second.mp3"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{"metadata.json", "first.mp3", "second.mp3"} {
				writeFile(t, filepath.Join(dir, file), []byte("sample"))
			}
			files := make(fileSet)
			if !files.read(filepath.Join(dir, "metadata.json"), io.Discard) {
				t.Fatal("metadata read failed")
			}
			tracks := candidate.Asset{Paths: []string{"first.mp3", "second.mp3"}}
			if _, ok := files.fingerprint(dir, tracks); !ok || !files.unchanged() {
				t.Fatal("initial files should be stable")
			}
			// Preserve size and modification time to isolate the identity check.
			path := filepath.Join(dir, name)
			next := filepath.Join(dir, "replacement")
			writeFile(t, next, []byte("edited"))
			stamp := files[path].ModTime()
			if err := os.Chtimes(next, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(next, path); err != nil {
				t.Fatal(err)
			}
			if files.unchanged() {
				t.Fatal("accepted an atomic replacement")
			}
		})
	}
}

func TestFileSetRejectsSymlinkToOriginal(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tracks")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "track.mp3"), []byte("sample"))
	files := make(fileSet)
	if _, ok := files.fingerprint(root, candidate.Asset{Path: "tracks/track.mp3"}); !ok {
		t.Fatal("track read failed")
	}
	original := filepath.Join(root, "original")
	if err := os.Rename(dir, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, dir); err != nil {
		t.Fatal(err)
	}
	if files.unchanged() {
		t.Fatal("accepted a new directory symlink pointing at the same track")
	}
}
