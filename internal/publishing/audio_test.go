package publishing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
)

// Use the real catalog, job lock and files. Replace all access to LingQ.
func silentLessons(t *testing.T) (*Service, AudioLesson) {
	t.Helper()
	ctx := context.Background()
	s := testService(t)
	if _, err := s.AudioLesson(ctx, 42, 10, 5); err == nil {
		t.Fatal("unknown duration treated as missing audio")
	}
	b, _, err := s.db.Publication(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	zero, second := int64(0), int64(2)
	b.RunID, b.ObservedAt = "silent", b.ObservedAt.Add(time.Second)
	b.Lessons[0].DurationSeconds = &zero
	b.Lessons = append(b.Lessons, storage.Lesson{ID: 6, CourseID: 10, Visibility: "private",
		DurationSeconds: &zero, ChapterPosition: &second})
	if err := s.db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	s.generate = func(context.Context, string, int64, storage.Course, storage.Lesson, string,
		func(context.Context, string) ([]byte, error)) (string, error) {
		t.Error("unexpected audio request")
		return "audio_failed", nil
	}
	row, err := s.AudioLesson(ctx, 42, 10, 5)
	if err != nil || row.LocalReady || row.Revision == "" || row.Previous.State != "" {
		t.Fatalf("unexpected initial selection %+v, %v", row, err)
	}
	return s, row
}

func TestAudioSelectionRecheckedByWorker(t *testing.T) {
	ctx := context.Background()
	s, row := silentLessons(t)
	if _, err := s.AudioLesson(ctx, 43, 10, 5); err == nil {
		t.Fatal("wrong account accepted")
	}
	if s.StartAudio(42, row, "kokoro") == nil || s.StartAudio(42, row, "other") == nil {
		t.Fatal("unavailable provider was queued")
	}
	row.Revision = ""
	if s.StartAudio(42, row, "lingq") == nil {
		t.Fatal("unbound selection was queued")
	}
	// Revalidate the reviewed version before even reading the credential.
	s.credential = func(context.Context) (string, error) {
		t.Error("credential requested for stale selection")
		return "", errors.New("unavailable")
	}
	row.Revision = "stale"
	if err := s.StartAudio(42, row, "lingq"); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "audio_changed" {
		t.Fatalf("unexpected stale selection result %+v", j)
	}
}

func TestAudioResultAndRetryProtection(t *testing.T) {
	for _, tt := range []struct {
		state            string
		refresh, protect bool
	}{
		{"audio_confirmed", true, true},
		{"audio_exists", true, true},
		{"audio_requested", false, true},
		{"audio_uncertain", false, true},
		{"audio_unavailable", false, false},
		{"audio_changed", false, false},
		{"audio_failed", false, false},
	} {
		t.Run(tt.state, func(t *testing.T) {
			s, row := silentLessons(t)
			var calls, syncs int
			s.refresh = func(ctx context.Context, key string, account int64) error {
				syncs++
				if key != "synthetic-secret" || account != 42 {
					t.Error("refresh used the wrong account")
				}
				return errors.New("synthetic network failure")
			}
			s.generate = func(ctx context.Context, key string, account int64, c storage.Course, l storage.Lesson,
				provider string, synth func(context.Context, string) ([]byte, error)) (string, error) {
				calls++
				if key != "synthetic-secret" || account != 42 || c.ID != 10 || l.ID != 5 || provider != "lingq" {
					t.Error("wrong generation target or provider")
				}
				// Even an interruption during a write must block a replay.
				pending, err := s.AudioLesson(ctx, 42, 10, 5)
				if err != nil || pending.Previous.State != "audio_uncertain" {
					t.Error("missing durable pre-write record")
				}
				if !tt.protect || tt.state == "audio_uncertain" {
					return tt.state, errors.New("private lesson text")
				}
				return tt.state, nil
			}
			if err := s.StartAudio(42, row, "lingq"); err != nil {
				t.Fatal(err)
			}
			j := waitFinished(t, s)
			if calls != 1 || j.State != tt.state || j.Message == "" || j.LessonID != 5 || j.CourseID != 10 ||
				j.Target != "lingq" || j.SyncFailed != tt.refresh || (syncs == 1) != tt.refresh || syncs > 1 {
				t.Fatalf("unexpected outcome %+v, requests=%d refreshes=%d", j, calls, syncs)
			}
			updated, err := s.AudioLesson(context.Background(), 42, 10, 5)
			if err != nil || (updated.Previous.State != "") != tt.protect ||
				(tt.protect && updated.Previous.State != tt.state) {
				t.Fatalf("unexpected retry protection %+v, %v", updated.Previous, err)
			}
			for _, path := range []string{s.audioRecord(42, 10, 5), filepath.Join(s.runtime, "latest.json")} {
				data, err := os.ReadFile(path)
				if err != nil && !(os.IsNotExist(err) && !tt.protect) ||
					strings.Contains(string(data), "synthetic-secret") || strings.Contains(string(data), "private lesson text") {
					t.Fatal("unexpected persisted worker data")
				}
			}
		})
	}
}

func TestAudioDuplicateSurvivesAnotherJobAndRestart(t *testing.T) {
	ctx := context.Background()
	s, first := silentLessons(t)
	second, err := s.AudioLesson(ctx, 42, 10, 6)
	if err != nil {
		t.Fatal(err)
	}
	s.generate = func(context.Context, string, int64, storage.Course, storage.Lesson, string,
		func(context.Context, string) ([]byte, error)) (string, error) {
		return "audio_requested", nil
	}
	for _, row := range []AudioLesson{first, second} {
		if err := s.StartAudio(42, row, "lingq"); err != nil {
			t.Fatal(err)
		}
		if j := waitFinished(t, s); j.LessonID != row.Lesson.ID || j.State != "audio_requested" {
			t.Fatalf("wrong job %+v", j)
		}
	}
	restart, err := New(s.db, s.database, s.runtime, s.root)
	if err != nil {
		t.Fatal(err)
	}
	restart.credential = func(context.Context) (string, error) {
		t.Error("replay reached credential lookup")
		return "", errors.New("unexpected")
	}
	row, err := restart.AudioLesson(ctx, 42, 10, 5)
	if err != nil || restart.Latest(42).LessonID != 6 || row.Previous.LessonID != 5 ||
		restart.StartAudio(42, row, "lingq") == nil {
		t.Fatal("previous job lost on restart")
	}
	// A stale browser tab can still have the original selection.
	if err := restart.StartAudio(42, first, "lingq"); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, restart); j.State != "audio_changed" {
		t.Fatalf("replayed generation %+v", j)
	}
}

func TestAudioLocalIsolationAndNoFallback(t *testing.T) {
	ctx := context.Background()
	s, row := silentLessons(t)
	// Only synthetic placeholders. A failing executable stands in for the
	// isolated Python interpreter. No model or LingQ connection is needed.
	for _, file := range []string{"synthesize_lesson.py", "kokoro/kokoro-v1.0.onnx", "kokoro/voices-v1.0.bin", "kokoro/venv/bin/python"} {
		path := filepath.Join(s.runtime, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ready, err := s.AudioLesson(ctx, 42, 10, 5)
	if err != nil || !ready.LocalReady || ready.Revision == row.Revision {
		t.Fatal("local provider readiness must be part of confirmation")
	}
	var calls int
	s.generate = func(ctx context.Context, key string, account int64, c storage.Course, l storage.Lesson,
		provider string, synth func(context.Context, string) ([]byte, error)) (string, error) {
		calls++
		if provider != "kokoro" {
			t.Error("unexpected fallback provider")
			return "audio_failed", nil
		}
		if _, err := synth(ctx, "synthetic narration"); err == nil {
			t.Error("accepted failed synthesis")
		}
		return "audio_failed", errAudioLesson
	}
	if err := s.StartAudio(42, ready, "kokoro"); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); calls != 1 || j.State != "audio_failed" || j.Target != "kokoro" {
		t.Fatalf("unexpected local result %+v", j)
	}
	// The local process should receive lesson text over stdin, never via
	// command-line arguments or alongside inherited LingQ credentials.
	t.Setenv("APIKey", "synthetic-secret")
	const fakeInterpreter = `#!/bin/sh
[ -z "$APIKey" ] && [ "$#" = 4 ] && [ "$1" = -I ] && [ "$2" = -B ] || exit 1
[ "$(cat)" = "synthetic narration" ] || exit 1
printf 'ID3%0300d' 1
`
	if err := os.WriteFile(filepath.Join(s.runtime, "kokoro/venv/bin/python"), []byte(fakeInterpreter), 0700); err != nil {
		t.Fatal(err)
	}
	if audio, err := s.synthesize(ctx, "synthetic narration"); err != nil || len(audio) != 303 {
		t.Fatalf("isolated local synthesis failed: %v", err)
	}
}

func TestUnresolvedAudioBlocksSharingUntilSync(t *testing.T) {
	ctx := context.Background()
	s, row := silentLessons(t)
	b, review, err := s.db.Publication(ctx, 10)
	if err != nil || s.unresolvedAudio(b) {
		t.Fatalf("unexpected initial hold %v", err)
	}
	for i := range review.Assets {
		a := &review.Assets[i]
		a.Decision, a.Source, a.Evidence, a.Reviewer = "cleared", "Writer", "Permission", "Owner"
		a.ReviewDate, a.Territories = "2026-02-01", []string{"worldwide"}
	}
	if err := s.RecordReview(ctx, 42, review); err != nil {
		t.Fatal(err)
	}
	_, review, err = s.db.Publication(ctx, 10)
	if err != nil || !Shareable(review) {
		t.Fatalf("missing baseline review: %v", err)
	}
	s.generate = func(context.Context, string, int64, storage.Course, storage.Lesson, string,
		func(context.Context, string) ([]byte, error)) (string, error) {
		return "audio_requested", nil
	}
	if err := s.StartAudio(42, row, "lingq"); err != nil {
		t.Fatal(err)
	}
	if j := waitFinished(t, s); j.State != "audio_requested" || !s.unresolvedAudio(b) {
		t.Fatalf("missing generation hold %+v", j)
	}
	s.change = func(context.Context, string, storage.Batch, string) (string, error) {
		t.Error("visibility change reached LingQ with pending audio")
		return "", nil
	}
	for _, visibility := range []string{"shared", "external"} {
		j := s.execute(ctx, Job{AccountID: 42, CourseID: 10, Target: visibility}, "", Revision(review))
		if j.State != "changed" {
			t.Fatalf("expected a hold on %s, got %+v", visibility, j)
		}
	}
	seconds := int64(15)
	b.RunID, b.ObservedAt = "recorded", b.ObservedAt.Add(time.Second)
	b.Lessons[0].DurationSeconds = &seconds
	if err := s.db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	current, changed, err := s.db.Publication(ctx, 10)
	if err != nil || s.unresolvedAudio(current) || changed.Scope == review.Scope || Shareable(changed) {
		t.Fatalf("observed audio must release the hold and invalidate old rights: %v", err)
	}
	if _, err := s.AudioLesson(ctx, 42, 10, 5); err == nil {
		t.Error("recorded lesson still available for generation")
	}
}
