package storage

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

const gradedBase = "https://english-e-reader.net/book/"

func importGradedBooks(t *testing.T, db *Store, day int, title string, slugs ...string) {
	t.Helper()
	ctx := context.Background()
	var sitemap strings.Builder
	sitemap.WriteString("<urlset>")
	for _, slug := range slugs {
		fmt.Fprintf(&sitemap, "<url><loc>%s%s</loc><image><title>Book cover of %s by Test</title></image></url>",
			gradedBase, slug, title)
	}
	sitemap.WriteString("</urlset>")
	rows, err := discovery.EnglishEReader(ctx, nil, []byte(sitemap.String()), len(slugs),
		time.Date(2027, 1, day, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ImportDiscovery(ctx, rows); err != nil {
		t.Fatal(err)
	}
}

func expectGradedChecks(t *testing.T, db *Store, want map[string]GradedCheck) {
	t.Helper()
	got, err := db.GradedChecks(context.Background())
	if err != nil || got == nil || !maps.Equal(got, want) {
		t.Fatalf("graded checks = %+v, %v; want %+v", got, err, want)
	}
}

func TestGradedChecksCurrentTitle(t *testing.T) {
	db := openTestStore(t)
	// Public checks can arrive before either discovery or the first account sync.
	checkSQL(t, db, `INSERT INTO graded_catalog_checks VALUES
        ('https://english-e-reader.net/book/first', 'Book', '2027-01-01T00:00:00.123456Z', 'match', 31, 41),
        ('https://english-e-reader.net/book/second', 'Book', '2027-01-01T00:00:00.123456Z', 'no_match', NULL, NULL),
        ('https://english-e-reader.net/book/third', 'Book', '2027-01-01T00:00:00.123456Z', 'incomplete', NULL, NULL);`, "")
	reader, err := OpenReadOnly(context.Background(), db.path)
	if err != nil {
		t.Fatal(err)
	}
	expectGradedChecks(t, reader, nil)
	importGradedBooks(t, db, 1, "Book", "first", "second", "third", "unchecked")
	const checked = "2027-01-01T00:00:00.123456Z"
	want := map[string]GradedCheck{
		gradedBase + "first":  {Title: "Book", Result: "match", CheckedAt: checked, PublicCourseID: 31, PublicLessonID: 41},
		gradedBase + "second": {Title: "Book", Result: "no_match", CheckedAt: checked},
		gradedBase + "third":  {Title: "Book", Result: "incomplete", CheckedAt: checked},
	}
	expectGradedChecks(t, reader, want)
	importGradedBooks(t, db, 3, "Changed", "first")
	importGradedBooks(t, db, 2, "Book", "first") // delayed older snapshot
	delete(want, gradedBase+"first")
	expectGradedChecks(t, reader, want)
	checkSQL(t, db, `INSERT INTO graded_catalog_checks VALUES
        ('https://english-e-reader.net/book/first', 'Changed', '2027-01-04T00:00:00.000000Z', 'match', NULL, 42);`, "")
	want[gradedBase+"first"] = GradedCheck{
		Title: "Changed", Result: "match", CheckedAt: "2027-01-04T00:00:00.000000Z", PublicLessonID: 42,
	}
	expectGradedChecks(t, reader, want)
}

func TestGradedChecksPrivateCourse(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	importGradedBooks(t, db, 1, "Book", "story", "other", "shared", "uncertain", "unrelated")
	// A remote course ID can survive a failed timestamp step. A matching
	// course title, similar folder, or an attempt from another account cannot
	// establish ownership. Attempt IDs are only unique within an account.
	checkSQL(t, db, `
CREATE TEMP TABLE fixtures(account, attempt, course, source, folder, kind);
INSERT INTO fixtures VALUES
    (1, 'late', 11, 'English-e-reader', 'story', 'epub'),
    (1, 'wrong-folder', 11, 'English-e-reader', 'other-more', 'epub'),
    (1, 'traversal', 11, 'English-e-reader', 'other/../story', 'epub'),
    (1, 'cover', 11, 'English-e-reader', 'other', 'cover'),
    (1, 'wrong-source', 11, 'Other', 'unrelated', 'epub'),
    (1, 'published', 12, 'English-e-reader', 'shared', 'epub'),
    (1, 'unknown', 13, 'English-e-reader', 'uncertain', 'epub'),
    (2, 'late', 11, 'English-e-reader', 'other', 'epub');
INSERT INTO upload_attempts(account_id, attempt_id, language, course_id, title, source, visibility,
                            started_at, finished_at, outcome)
SELECT account, attempt, 'en', course, 'Book', source, 'private',
       '2027-01-01T12:00:00Z', '2027-01-01T12:01:00Z', 'uncertain' FROM fixtures;
INSERT INTO upload_materials
SELECT account, attempt, 0, kind, 'file.epub', folder || '/file.epub', lower(hex(zeroblob(32)))
FROM fixtures;
INSERT INTO upload_chapters(account_id, attempt_id, position, lesson_id, audio_state, timestamp_state)
SELECT account, attempt, 1, course * 10, 'confirmed', 'failed' FROM fixtures;`, "")
	expectGradedChecks(t, db, nil)
	run := Batch{AccountID: 1, RunID: "one", Status: "complete", CatalogLanguage: "en",
		ObservedAt: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
		Courses: []Course{
			{ID: 11, Language: "en", Title: "Renamed", Visibility: "private"},
			{ID: 12, Language: "en", Title: "Book", Visibility: "shared"},
			{ID: 13, Language: "en", Title: "Book"},
		},
		Lessons: []Lesson{
			{ID: 110, CourseID: 11, Visibility: "private"},
			{ID: 120, CourseID: 12, Visibility: "private"},
			{ID: 130, CourseID: 13, Visibility: "private"},
		}}
	if err := db.Import(ctx, run); err != nil {
		t.Fatal(err)
	}
	expectGradedChecks(t, db, map[string]GradedCheck{gradedBase + "story": {Title: "Book", PrivateCourseID: 11}})
	run.AccountID, run.RunID, run.Status = 2, "partial", "partial"
	run.ObservedAt = run.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, run); err != nil {
		t.Fatal(err)
	}
	expectGradedChecks(t, db, map[string]GradedCheck{gradedBase + "story": {Title: "Book", PrivateCourseID: 11}})
	run.RunID, run.Status = "two", "complete"
	run.ObservedAt = run.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, run); err != nil {
		t.Fatal(err)
	}
	expectGradedChecks(t, db, map[string]GradedCheck{gradedBase + "other": {Title: "Book", PrivateCourseID: 11}})
	run.RunID, run.Courses, run.Lessons = "empty", nil, nil
	run.ObservedAt = run.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, run); err != nil {
		t.Fatal(err)
	}
	expectGradedChecks(t, db, nil)
}

func TestGradedChecksRequireCompletePrivateChapters(t *testing.T) {
	db := openTestStore(t)
	importGradedBooks(t, db, 1, "Book", "story")
	run := Batch{AccountID: 1, RunID: "one", Status: "complete", CatalogLanguage: "en",
		ObservedAt: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
		Courses: []Course{
			{ID: 11, Language: "en", Visibility: "private"},
			{ID: 12, Language: "en", Visibility: "private"},
		},
		Lessons: []Lesson{
			{ID: 111, CourseID: 11, Visibility: "private"},
			{ID: 112, CourseID: 11, Visibility: "private"},
			{ID: 113, CourseID: 11, Visibility: "shared"},
			{ID: 114, CourseID: 11},
			{ID: 121, CourseID: 12, Visibility: "private"},
		}}
	if err := db.Import(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO upload_attempts(account_id, attempt_id, language, course_id, title, source,
                                                   visibility, started_at, finished_at, outcome)
VALUES (1, 'a', 'en', 11, 'Book', 'English-e-reader', 'private',
        '2027-01-01T12:00:00Z', '2027-01-01T12:01:00Z', 'succeeded');
INSERT INTO upload_materials VALUES (1, 'a', 0, 'epub', 'book.epub', 'story/book.epub', lower(hex(zeroblob(32))));`, "")
	expectGradedChecks(t, db, nil) // No recorded chapters.
	checkSQL(t, db, `INSERT INTO upload_chapters(account_id, attempt_id, position, lesson_id, audio_state, timestamp_state)
VALUES (1, 'a', 1, 111, 'confirmed', 'requested'), (1, 'a', 2, NULL, 'pending', 'pending');`, "")
	expectGradedChecks(t, db, nil)
	for _, state := range []string{
		"lesson_id=NULL, audio_state='confirmed'", "lesson_id=112, audio_state='uncertain'",
		"lesson_id=112, audio_state='pending'", "lesson_id=999, audio_state='confirmed'",
		"lesson_id=113", "lesson_id=114", "lesson_id=121",
	} {
		checkSQL(t, db, "UPDATE upload_chapters SET "+state+" WHERE position=2;", "")
		expectGradedChecks(t, db, nil)
	}
	want := map[string]GradedCheck{gradedBase + "story": {Title: "Book", PrivateCourseID: 11}}
	checkSQL(t, db, "UPDATE upload_chapters SET lesson_id=112, timestamp_state='requested' WHERE position=2;", "")
	expectGradedChecks(t, db, want)
	checkSQL(t, db, "UPDATE upload_attempts SET outcome='uncertain';", "")
	expectGradedChecks(t, db, nil)
	checkSQL(t, db, "UPDATE upload_chapters SET timestamp_state='uncertain' WHERE position=2;", "")
	expectGradedChecks(t, db, want)
	checkSQL(t, db, "UPDATE upload_chapters SET timestamp_state='generated' WHERE position=2;", "")
	expectGradedChecks(t, db, nil) // One timestamp still only requested.
	checkSQL(t, db, "UPDATE upload_chapters SET timestamp_state='generated' WHERE position=1;", "")
	expectGradedChecks(t, db, want)
	checkSQL(t, db, "UPDATE upload_attempts SET outcome='failed';", "")
	expectGradedChecks(t, db, nil)
	checkSQL(t, db, "UPDATE upload_attempts SET outcome='running', finished_at=NULL;", "")
	expectGradedChecks(t, db, nil)
}

func TestGradedChecksConstraints(t *testing.T) {
	db := openTestStore(t)
	checkSQL(t, db, `INSERT INTO graded_catalog_checks VALUES
        ('https://english-e-reader.net/book/some--book', 'Book', '2028-02-29T12:00:00.999999Z', 'match', 1, NULL);`, "")
	for _, assignment := range []string{
		"source_url='https://example.org/book/story'",
		"source_url='https://english-e-reader.net/book/book?token=example'",
		"source_url='https://english-e-reader.net/book/../book'",
		"source_url='https://english-e-reader.net/book/-bad'",
		"source_url='https://english-e-reader.net/book/bad-'",
		"source_url='https://storybookscanada.ca/stories/en/006/'",
		"source_url='https://storybookscanada.ca/stories/en/0006'",
		"source_url='https://storybookscanada.ca/stories/fr/0006/'",
		"source_url='https://storybookscanada.ca/stories/en/0006/?token=secret'",
		"source_url='https://storybookscanada.ca/stories/en/0006/' || char(0) || 'secret'",
		"title='  '", "checked_at='2027-02-29T02:00:00.123456Z'", "checked_at='2027-01-01T00:00:00Z'",
		"checked_at='2027-01-01T00:00:00.123456+08:00'", "result='clear'", "result='incomplete'",
		"public_course_id=NULL", "public_course_id=-1", "public_lesson_id=0", "public_lesson_id='text'",
	} {
		if _, err := db.run(context.Background(), "UPDATE graded_catalog_checks SET "+assignment+";"); err == nil {
			t.Errorf("accepted %s", assignment)
		}
	}
}

func TestGradedChecksUpgrade(t *testing.T) {
	db := openTestStore(t)
	old, err := scripts.ReadFile("migrations/016_graded_checks.sql")
	if err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, "DROP TABLE graded_catalog_checks;\n"+string(old)+`
PRAGMA user_version=16;
INSERT INTO graded_catalog_checks VALUES
    ('https://english-e-reader.net/book/sea', 'Old', '2026-01-01T00:00:00.123456Z', 'match', 11, 13),
    ('https://english-e-reader.net/book/sea', 'New', '2026-01-02T00:00:00.123456Z', 'no_match', NULL, NULL);
`, "")
	if err := db.migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `SELECT * FROM graded_catalog_checks ORDER BY checked_at; PRAGMA integrity_check;`,
		"https://english-e-reader.net/book/sea|Old|2026-01-01T00:00:00.123456Z|match|11|13\n"+
			"https://english-e-reader.net/book/sea|New|2026-01-02T00:00:00.123456Z|no_match||\nok")
}

func TestGradedChecksStorybook(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	const id = "storybookscanada:en:0006"
	const link = "https://storybookscanada.ca/stories/en/0006/"
	const checked = "2026-01-01T00:00:00.123456Z"
	entry := discovery.Entry{
		Source: "storybookscanada", WorkID: id, EditionID: id, SourceURL: link, RetrievedAt: time.Unix(1700000000, 0),
		Storybook: &discovery.StorybookMetadata{Level: 2},
		Document: candidate.Document{Title: "Sea", Author: "Writer", SourceURL: link, Source: "Storybooks Canada",
			Candidate: &candidate.Candidate{Version: 1, ID: id, Visibility: "private"}},
	}
	if err := db.ImportDiscovery(ctx, []discovery.Entry{entry}); err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, Batch{AccountID: 1, RunID: "one", Status: "complete", CatalogLanguage: "en",
		ObservedAt: entry.RetrievedAt,
		Courses:    []Course{{ID: 11, Language: "en", Visibility: "private"}},
		Lessons:    []Lesson{{ID: 111, CourseID: 11, Visibility: "private"}},
	}); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `
INSERT INTO graded_catalog_checks VALUES ('https://storybookscanada.ca/stories/en/0006/',
    'Sea','2026-01-01T00:00:00.123456Z','match',7,8);
INSERT INTO upload_attempts(account_id,attempt_id,language,course_id,title,source,visibility,started_at,finished_at,outcome)
    VALUES (1,'a','en',11,'Sea','Storybooks Canada','private','2026-01-01T12:00:00Z','2026-01-01T12:01:00Z','succeeded');
INSERT INTO upload_materials VALUES (1,'a',0,'epub','story.epub','storybookscanada-0006/story.epub',lower(hex(zeroblob(32))));
INSERT INTO upload_chapters(account_id,attempt_id,position,lesson_id,audio_state)
    VALUES (1,'a',1,111,'confirmed');`, "")
	want := GradedCheck{Title: "Sea", Result: "match", CheckedAt: checked, PublicCourseID: 7, PublicLessonID: 8, PrivateCourseID: 11}
	expectGradedChecks(t, db, map[string]GradedCheck{link: want})
	want.PrivateCourseID = 0
	for _, folder := range []string{"storybookscanada-00060", "other/storybookscanada-0006", "storybookscanada-0006/..", "0006"} {
		checkSQL(t, db, "UPDATE upload_materials SET relative_path='"+folder+"/story.epub';", "")
		expectGradedChecks(t, db, map[string]GradedCheck{link: want})
	}
	checkSQL(t, db, `UPDATE upload_materials SET relative_path='storybookscanada-0006/story.epub';
		UPDATE upload_attempts SET source='English-e-reader';`, "")
	expectGradedChecks(t, db, map[string]GradedCheck{link: want})
}
