package publishing

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lingq_upload/internal/discovery"
)

const readerTestURL = "https://english-e-reader.net/book/the-lighthouse"

func readerFixture(t *testing.T) (*Service, Reader) {
	t.Helper()
	ctx := context.Background()
	s := testService(t)
	const sitemap = `<urlset><url><loc>` + readerTestURL + `</loc>
		<image><title>Book cover of The Lighthouse by Test</title></image></url></urlset>`
	entries, err := discovery.EnglishEReader(ctx, nil, []byte(sitemap), 1, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.ImportDiscovery(ctx, entries); err != nil {
		t.Fatal(err)
	}
	row, err := s.Reader(ctx, "the-lighthouse")
	if err != nil || row.URL != readerTestURL || row.Step() != "prepare" {
		t.Fatalf("unexpected discovery preview: %+v, %v", row, err)
	}
	return s, row
}

func TestReaderPrepareAndConfirmPrivateUpload(t *testing.T) {
	ctx := context.Background()
	s, row := readerFixture(t)
	// Another upload with the identical title must never be selected by title alone.
	if _, err := ReceiveBook(s.Root(), bookForm(t, "files", sampleFiles(t))); err != nil {
		t.Fatal(err)
	}
	files := append(sampleFiles(t), bookPart{"02.mp3", "second track"})
	files[0].content = `{"title":"The Lighthouse","author":"Test","sourceURL":"` + readerTestURL + `","lesson_headings":["Arrival",""]}`
	var prepares, credentials, uploads, refreshes int
	s.prepare = func(_ context.Context, r Reader, dir string) error {
		prepares++
		if r.URL != readerTestURL || filepath.Dir(dir) != s.Root() || filepath.Base(dir) == row.Slug {
			return errors.New("unexpected preparation request")
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.content), 0600); err != nil {
				return err
			}
		}
		return nil
	}
	s.credential = func(context.Context) (string, error) {
		credentials++
		return "synthetic", nil
	}
	s.upload = func(_ context.Context, key, dir string, account int64) Job {
		uploads++
		if key != "synthetic" || dir != filepath.Join(s.Root(), row.Slug) || account != 42 {
			return Job{State: "failed"}
		}
		return Job{State: "private", CourseID: 781}
	}
	s.refresh = func(_ context.Context, key string, account int64) error {
		refreshes++
		if key != "synthetic" || account != 42 {
			return errors.New("wrong catalog owner")
		}
		return nil
	}

	if err := s.StartReader(42, row); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "ready" || j.Target != "prepare" || j.Reader != row.Slug ||
		j.CourseID != 0 || prepares != 1 || credentials != 0 || uploads != 0 || refreshes != 0 {
		t.Fatalf("preparation must only stage files: %+v", j)
	}
	preview, err := s.Reader(ctx, row.Slug)
	if err != nil || preview.Step() != "upload" || preview.Book.ID == "" || preview.Book.Tracks != 2 ||
		len(preview.Headings) != 2 || preview.Headings[0] != "Arrival" || preview.Headings[1] != "Chapter 2" {
		t.Fatalf("missing lesson preview: %+v, %v", preview, err)
	}

	// A repeated preparation request cannot double as upload confirmation.
	if err := s.StartReader(42, row); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "changed" || prepares != 1 || uploads != 0 || credentials != 0 {
		t.Fatalf("replayed preparation: %+v", j)
	}
	for _, target := range []string{"shared", "external"} {
		job := Job{AccountID: 42, Reader: row.Slug, Target: target}
		if j := s.execute(ctx, job, preview.Book.ID, preview.Revision()); j.State != "changed" || credentials != 0 {
			t.Fatalf("accepted visibility override: %+v", j)
		}
	}

	if err := s.StartReader(42, preview); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "private" || j.Target != "private" || j.Reader != row.Slug ||
		j.CourseID != 781 || j.SyncFailed || prepares != 1 || credentials != 1 || uploads != 1 || refreshes != 1 {
		t.Fatalf("unexpected confirmed upload: %+v", j)
	}
}

func TestReaderPreparationCleansPartialDownloads(t *testing.T) {
	s, row := readerFixture(t)
	s.credential = func(context.Context) (string, error) {
		t.Error("preparation requested a credential")
		return "", errors.New("forbidden")
	}
	for _, state := range []string{"prepare_failed", "invalid"} {
		s.prepare = func(_ context.Context, _ Reader, dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "book.epub"), []byte("partial"), 0600); err != nil {
				return err
			}
			if state == "prepare_failed" {
				return errors.New("simulated download failure")
			}
			return nil
		}
		if err := s.StartReader(42, row); err != nil {
			t.Fatal(err)
		}
		if j := waitFinished(t, s); j.State != state {
			t.Fatalf("want %s, got %+v", state, j)
		}
		if entries, err := os.ReadDir(s.Root()); err != nil || len(entries) != 0 {
			t.Fatalf("partial download left behind: %v, %v", entries, err)
		}
	}
}

func TestReaderAudioHoldAlsoBlocksLocalUpload(t *testing.T) {
	s, row := readerFixture(t)
	files := sampleFiles(t)
	files[0].content = `{"title":"The Lighthouse","sourceURL":"` + readerTestURL + `"}`
	book, err := ReceiveBook(s.Root(), bookForm(t, "files", files))
	if err != nil {
		t.Fatal(err)
	}
	preview, err := s.Reader(context.Background(), row.Slug)
	if err != nil || preview.Step() != "upload" || preview.Book.ID != book.ID {
		t.Fatalf("missing prepared book: %+v, %v", preview, err)
	}
	hash := fmt.Sprintf("%x\n", sha256.Sum256([]byte(files[2].content)))
	if err := os.WriteFile(filepath.Join(s.runtime, "blocked-audio.sha256"), []byte(hash), 0600); err != nil {
		t.Fatal(err)
	}
	s.credential = func(context.Context) (string, error) {
		t.Error("blocked recording requested a credential")
		return "", errors.New("forbidden")
	}
	held, err := s.Reader(context.Background(), row.Slug)
	if err != nil || !held.AudioGap || held.Step() != "" || s.StartReader(42, held) == nil {
		t.Fatalf("held book was actionable: %+v, %v", held, err)
	}
	// The hold appeared after the original preview was rendered.
	if err := s.StartReader(42, preview); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "changed" {
		t.Fatalf("accepted stale preview: %+v", j)
	}
	if err := s.StartUpload(42, book.ID); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "audio_gap" || j.CourseID != 0 {
		t.Fatalf("generic upload bypassed hold: %+v", j)
	}
}

func TestStorybookSourceAndPreview(t *testing.T) {
	const slug = "storybookscanada-0067"
	const url = "https://storybookscanada.ca/stories/en/0067/"
	if source, ref := readerSource(slug); source != "storybookscanada" || ref != url {
		t.Fatalf("story lookup returned %q %q", source, ref)
	}
	for _, invalid := range []string{"storybookscanada-67", "storybookscanada-00067", "storybookscanada-0067/", "storybookscanada-006x"} {
		if _, x := readerSource(invalid); x != "" {
			t.Fatalf("accepted %q", invalid)
		}
	}
	r := Reader{Storybook: &discovery.StorybookMetadata{AudioURL: "full", LicenseURL: "license"}}
	if r.Step() != "" {
		t.Error("missing narrator enabled preparation")
	}
	r.Storybook.Narrator = "Reader"
	if r.Step() != "prepare" {
		t.Error("complete story unavailable")
	}
	files := sampleFiles(t)
	files[0].content = `{"source":"Storybooks Canada","sourceURL":"` + url + `","title":"Cooking"}`
	root := t.TempDir()
	if _, err := ReceiveBook(root, bookForm(t, "files", files)); !errors.Is(err, ErrStorybookFolder) {
		t.Fatalf("manual staging: %v", err)
	}
	for _, dir := range []string{slug, "storybookscanada-0006", "upload-other"} {
		base := filepath.Join(root, dir)
		if err := os.Mkdir(base, 0700); err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if err := os.WriteFile(filepath.Join(base, file.name), []byte(file.content), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	books, err := preparedReaders(root)
	if err != nil || len(books) != 1 || books[url].Title != "Cooking" {
		t.Fatalf("canonical selection: %+v %v", books, err)
	}
}
