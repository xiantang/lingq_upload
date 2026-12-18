package publishing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/lingq"
	"lingq_upload/internal/storage"
)

func testService(t *testing.T) *Service {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	pos := int64(1)
	err = db.Import(ctx, storage.Batch{AccountID: 42, RunID: "english", ObservedAt: time.Now(), Status: "complete", CatalogLanguage: "en",
		Courses: []storage.Course{{ID: 10, Language: "en", Title: "An Example", Visibility: "private"}},
		Lessons: []storage.Lesson{{ID: 5, CourseID: 10, Visibility: "private", ChapterPosition: &pos}}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, path, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.credential = func(context.Context) (string, error) { return "synthetic-secret", nil }
	s.refresh = func(context.Context, string, int64) error { return nil }
	return s
}
func waitFinished(t *testing.T, s *Service) Job {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if j := s.Latest(42); !j.Running {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("worker did not finish")
	return Job{}
}
func TestPrivateUploadJobSerializesAndRecovers(t *testing.T) {
	s := testService(t)
	b, err := ReceiveBook(s.Root(), bookForm(t, "files", sampleFiles(t)))
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	s.upload = func(ctx context.Context, key, dir string, owner int64) Job {
		<-release
		if key != "synthetic-secret" || owner != 42 || !strings.Contains(dir, "upload-") {
			return Job{State: "failed"}
		}
		return Job{State: "private", CourseID: 118}
	}
	if err := s.StartUpload(42, b.ID); err != nil {
		t.Fatal(err)
	}
	if s.StartUpload(42, b.ID) == nil || !s.Latest(42).Running || s.Latest(43).State != "" {
		t.Error("running, lock or account isolation failure")
	}
	restarted, err := New(s.db, s.database, s.runtime, s.root)
	if err != nil || restarted.Latest(42).State != "uncertain" {
		t.Error("interrupted job treated as complete")
	}
	close(release)
	j := waitFinished(t, s)
	if j.CourseID != 118 || j.State != "private" || j.Target != "private" || j.SyncFailed {
		t.Fatalf("unexpected outcome %+v", j)
	}
	data, err := os.ReadFile(filepath.Join(s.runtime, "latest.json"))
	if err != nil || strings.Contains(string(data), "synthetic-secret") || strings.Contains(string(data), s.root) {
		t.Fatal("unexpected stored worker data")
	}
}
func TestSharedRequiresCurrentWorldwideReview(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	_, c, err := s.db.Publication(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	raw := Job{AccountID: 42, CourseID: 10, Target: "shared"}
	called := 0
	s.change = func(ctx context.Context, key string, expected storage.Batch, target string) (string, error) {
		called++
		if target != "shared" || expected.AccountID != 42 || len(expected.Lessons) != 1 {
			t.Fatal("wrong target")
		}
		return "pending", nil
	}
	if s.execute(ctx, raw, "", Revision(c)).State != "changed" || called != 0 {
		t.Fatal("unreviewed course could be shared")
	}
	old := Revision(c)
	for i := range c.Assets {
		a := &c.Assets[i]
		a.Decision = "cleared"
		a.Source = "Author"
		a.Evidence = "Grant"
		a.Reviewer = "Publisher"
		a.ReviewDate = "2026-02-01"
		a.Territories = []string{"worldwide"}
	}
	if err := s.RecordReview(ctx, 42, c); err != nil {
		t.Fatal(err)
	}
	_, c, err = s.db.Publication(ctx, 10)
	if err != nil || !Shareable(c) {
		t.Fatalf("clearance missing %v", err)
	}
	if s.execute(ctx, raw, "", old).State != "changed" || called != 0 {
		t.Fatal("stale form accepted")
	}
	if s.execute(ctx, raw, "", Revision(c)).State != "pending" || called != 1 {
		t.Fatal("pending lost")
	}
	c.HasAudio = true
	for i, a := range c.Assets {
		if a.Asset == "audio" {
			c.Assets[i].Decision = "not_applicable"
		}
	}
	if Shareable(c) {
		t.Fatal("existing recording exempted")
	}
	c.HasAudio = false
	c.Assets[0].Territories = []string{"US"}
	if Shareable(c) {
		t.Fatal("partial territory approvals must not grant global sharing")
	}
}
func TestVisibilityErrorAndRefresh(t *testing.T) {
	s := testService(t)
	ctx := context.Background()
	_, c, err := s.db.Publication(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		failure error
		state   string
		refresh bool
	}{
		{lingq.ErrExternalSource, "source", false}, {lingq.ErrVisibilityChanged, "changed", false},
		{lingq.ErrVisibilityUncertain, "uncertain", true}, {nil, "external", true},
	} {
		s.change = func(context.Context, string, storage.Batch, string) (string, error) { return "external", tc.failure }
		s.refresh = func(context.Context, string, int64) error { return errors.New("offline") }
		j := s.execute(ctx, Job{AccountID: 42, CourseID: 10, Target: "external"}, "", Revision(c))
		if j.State != tc.state || j.SyncFailed != tc.refresh {
			t.Errorf("unexpected result %+v", j)
		}
	}
}
