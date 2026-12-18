package weekly

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
	"lingq_upload/internal/storage"
)

var saturday = time.Date(2026, 3, 14, 7, 30, 0, 0, time.UTC)

func TestStorybooksStayInGradedWeeklyChanges(t *testing.T) {
	const id = "storybookscanada:en:0006"
	const link = "https://storybookscanada.ca/stories/en/0006/"
	e := discovery.Entry{Source: "storybookscanada", SourceURL: link, WorkID: id, EditionID: id, RetrievedAt: saturday,
		Storybook: &discovery.StorybookMetadata{Level: 3, LicenseURL: "https://creativecommons.org/licenses/by/4.0/"},
		Document:  candidate.Document{Title: "Story", SourceURL: link, Candidate: &candidate.Candidate{Version: 1, ID: id, Visibility: "private"}}}
	db, _ := catalog(t, e)
	r, err := Build(context.Background(), db, saturday, nil)
	if err != nil || len(r.Graded) != 1 || r.Graded[0].URL != link || r.Graded[0].Change != "new" || r.LatestObservation != nil || len(r.Eligible)+len(r.Unresolved) != 0 {
		t.Fatalf("Storybooks affected audiobook report: %+v %v", r, err)
	}
}

func catalog(t *testing.T, entries ...discovery.Entry) (*storage.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "weekly.sqlite")
	ctx := context.Background()
	db, err := storage.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		if err := db.ImportDiscovery(ctx, entries); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := storage.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return reader, path
}

func book(id string, at time.Time, downloads int64) discovery.Entry {
	key := "gutenberg:" + id
	window := 7
	return discovery.Entry{
		Source: "gutenberg", SourceURL: "https://www.gutenberg.org/ebooks/" + id,
		WorkID: key, EditionID: key, RetrievedAt: at,
		WindowDays: &window, Downloads: &downloads,
		Document: candidate.Document{Title: "Lantern", Candidate: &candidate.Candidate{
			Version: 1, ID: key, Visibility: "private",
			SourceIDs:  &candidate.SourceIDs{Gutenberg: id},
			Work:       &candidate.Work{Title: "Lantern", Authors: []string{"Alex Baker"}},
			Edition:    &candidate.Edition{Title: "Lantern", Language: "en"},
			Popularity: []candidate.Observation{{Source: "gutenberg", Metric: "downloads", ObservedOn: at.Format(time.DateOnly), WindowDays: &window, Value: &downloads}},
		}},
	}
}

func recording(id string, at time.Time) discovery.Entry {
	key := "librivox:" + id
	window, views := 30, int64(300)
	return discovery.Entry{
		Source: "librivox", SourceURL: "https://librivox.org/lantern-" + id + "/", WorkID: key, RecordingID: key, RetrievedAt: at,
		Document: candidate.Document{Title: "Lantern", Candidate: &candidate.Candidate{
			Version: 1, ID: key, Visibility: "private",
			SourceIDs:  &candidate.SourceIDs{Gutenberg: "1", LibriVox: id, InternetArchive: "lantern_" + id},
			Work:       &candidate.Work{Title: "Lantern", Authors: []string{"Alex Baker"}},
			Recording:  &candidate.Recording{Title: "Lantern", Language: "en"},
			Popularity: []candidate.Observation{{Source: "internet_archive", Metric: "views", ObservedOn: at.Format(time.DateOnly), WindowDays: &window, Value: &views}},
		}},
	}
}

func TestWeeklyEmptyAndTimestampOnly(t *testing.T) {
	start := saturday.AddDate(0, 0, -7)
	for _, entries := range [][]discovery.Entry{
		nil,
		{book("1", start, 100), book("1", saturday, 100), book("2", saturday.Add(time.Nanosecond), 200)},
		{book("1", start, 100), recording("1", start), recording("1", saturday)},
	} {
		db, _ := catalog(t, entries...)
		report, err := Build(context.Background(), db, saturday, nil)
		if err != nil || report.Eligible == nil || report.Unresolved == nil || report.FailedJobs == nil ||
			len(report.Eligible)+len(report.Unresolved)+len(report.FailedJobs) != 0 {
			t.Fatalf("expected empty report, got %+v, %v", report, err)
		}
	}
}

func TestWeeklyCutoffAndFailures(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	end := saturday.In(zone)
	start := end.AddDate(0, 0, -7)
	if end.Sub(start) != 167*time.Hour {
		t.Fatal("expected DST transition")
	}
	original := book("1", start, 10)
	later := book("1", start, 10)
	later.Document.Candidate.Edition.TXTURL = "https://www.gutenberg.org/ebooks/1.txt.utf-8"
	later.EnrichedAt = &end
	future := book("2", start, 30)
	after := end.Add(time.Nanosecond)
	future.EnrichedAt = &after
	future.Document.Title = "next report"
	newBook := book("3", end, 15)
	newBook.SourceURL = "http://127.0.0.1/private"
	db, path := catalog(t, original, later, book("2", start, 30), future, newBook)
	sql := fmt.Sprintf(`INSERT INTO job_runs(job,started_at,finished_at,result,error_code) VALUES
	('audio',0,%d,'failed','unavailable'),('discovery',0,%d,'failed','timeout'),
	('ranking',0,%d,'failed','report'),('weekly',0,%d,'failed','report'),
	('audio',0,%d,'success',NULL);`, start.Unix(), start.Unix()+1, end.Unix(), end.Unix()+1, end.Unix())
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, path, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r, err := Build(context.Background(), db, end, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.WindowStart.Equal(start) || r.Timezone != zone.String() || len(r.FailedJobs) != 2 ||
		r.FailedJobs[0].Job != "ranking" || r.FailedJobs[1].Code != "timeout" {
		t.Fatalf("wrong report window or failures %+v", r)
	}
	if len(r.Unresolved) != 2 || r.Unresolved[0].Change != "changed" || r.Unresolved[0].ReviewPath != "/discovery#source-gutenberg:1" ||
		r.Unresolved[1].Change != "new" || r.Unresolved[1].Source.URL != "" {
		t.Fatalf("unexpected sources %+v", r.Unresolved)
	}
}

func TestWeeklyFreshness(t *testing.T) {
	ctx := context.Background()
	boundary := saturday.Add(-36 * time.Hour)
	old := boundary.Add(-time.Nanosecond)
	future := saturday.Add(time.Nanosecond)
	archiveRefresh := recording("1", saturday)
	archiveRefresh.CatalogRetrievedAt = &old
	for _, tc := range []struct {
		name                string
		entries             []discovery.Entry
		book, audio, latest *time.Time
		stale               bool
	}{
		{"empty", nil, nil, nil, nil, true},
		{"future audio", []discovery.Entry{book("1", saturday, 10), recording("1", future)}, &saturday, nil, &saturday, true},
		{"missing book", []discovery.Entry{recording("1", saturday)}, nil, &saturday, &saturday, true},
		{"old book", []discovery.Entry{book("1", old, 10), recording("1", saturday)}, &old, &saturday, &saturday, true},
		{"old audio", []discovery.Entry{book("1", saturday, 10), recording("1", old)}, &saturday, &old, &saturday, true},
		{"archive only", []discovery.Entry{book("1", boundary, 10), archiveRefresh}, &boundary, &old, &boundary, true},
		{"boundary", []discovery.Entry{book("1", boundary, 10), recording("1", boundary)}, &boundary, &boundary, &boundary, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := catalog(t, tc.entries...)
			r, err := Build(ctx, db, saturday, nil)
			if err != nil || r.Stale != tc.stale || !reflect.DeepEqual(r.LatestBook, tc.book) ||
				!reflect.DeepEqual(r.LatestAudio, tc.audio) || !reflect.DeepEqual(r.LatestObservation, tc.latest) {
				t.Fatalf("wrong observation freshness %+v, %v", r, err)
			}
		})
	}
}

func TestWeeklyGradedTitles(t *testing.T) {
	ctx := context.Background()
	listing := func(slug, title string, when time.Time) discovery.Entry {
		t.Helper()
		xml := fmt.Sprintf(`<urlset xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
			<url><loc>https://english-e-reader.net/book/%s</loc>
			<image:image><image:title>Book cover of %s by Alex Baker</image:title></image:image>
			</url></urlset>`, slug, title)
		entries, err := discovery.EnglishEReader(ctx, nil, []byte(xml), 100, when)
		if err != nil || len(entries) != 1 {
			t.Fatalf("invalid synthetic listing: %v", err)
		}
		return entries[0]
	}
	start := saturday.AddDate(0, 0, -7)
	db, _ := catalog(t,
		listing("lantern", "Lantern", saturday),
		listing("sea", "The Sea", start), listing("sea", "At Sea", saturday),
		listing("rain", "Rain", start), listing("rain", "Rain", saturday),
		listing("future", "Later", saturday.Add(time.Nanosecond)))
	r, err := Build(ctx, db, saturday, nil)
	if err != nil || len(r.Graded) != 2 || len(r.Unresolved)+len(r.Eligible) != 0 ||
		!r.Stale || r.LatestObservation != nil || r.LatestBook != nil || r.LatestAudio != nil {
		t.Fatalf("graded listings changed rankings or freshness: %+v, %v", r, err)
	}
	first := GradedItem{Change: "new", ID: "englishereader:lantern", Title: "Lantern", Author: "Alex Baker",
		URL: "https://english-e-reader.net/book/lantern", ReviewPath: "/discovery#source-englishereader:lantern"}
	if r.Graded[0] != first || r.Graded[1].Change != "changed" || r.Graded[1].Title != "At Sea" {
		t.Fatalf("unexpected graded titles %+v", r.Graded)
	}
	bad := listing("rain", "Rain", saturday)
	bad.SourceURL = "https://english-e-reader.net/book/rain?token=private"
	if gradedItem(bad, "new").URL != "" {
		t.Fatal("unsafe catalog link in graded titles")
	}
}

func TestWeeklyUnrecoveredFailures(t *testing.T) {
	ctx := context.Background()
	db, path := catalog(t, book("1", saturday, 10), recording("1", saturday))
	sql := fmt.Sprintf(`INSERT INTO job_runs(job,started_at,finished_at,result,error_code) VALUES
	('audio',0,%d,'failed','timeout'),('audio',0,%d,'success',NULL),
	('ranking',0,%d,'failed','report'),('ranking',0,%d,'success',NULL),
	('snapshot',0,%d,'failed','timeout');`,
		saturday.AddDate(0, 0, -8).Unix(), saturday.Unix()+1,
		saturday.Unix()+2, saturday.Unix()+3, saturday.Unix()+3)
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, path, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for second, stale := range []bool{true, false, true, false} {
		r, err := Build(ctx, db, saturday.Add(time.Duration(second)*time.Second), nil)
		if err != nil || r.Stale != stale || len(r.Unresolved) != 1 || len(r.FailedJobs) != max(0, second-1) {
			t.Fatalf("wrong upstream failure status at second %d: %+v, %v", second, r, err)
		}
	}
}

func TestWeeklyRanksAndPrivacy(t *testing.T) {
	ctx := context.Background()
	start := saturday.AddDate(0, 0, -7)
	b, a := book("1", saturday, 200), recording("1", start)
	rows := []discovery.Entry{b, a, recording("2", saturday), recording("3", saturday)}
	db, _ := catalog(t, append(rows, book("1", start, 100))...)
	data, err := os.ReadFile("../candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := candidate.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	doc := func(id string) candidate.Document {
		t.Helper()
		d, err := ranking.Draft(rows, b.EditionID, "librivox:"+id)
		if err != nil {
			t.Fatal(err)
		}
		c, f := d.Candidate, fixture.Candidate
		c.Territories, c.Assets, c.Policy = f.Territories, f.Assets, f.Policy
		c.CEFR, c.Quality, c.Catalog = f.CEFR, f.Quality, f.Catalog
		return d
	}
	clear, duplicate := doc("1"), doc("2")
	duplicate.Candidate.Catalog.Matches = []string{"private-duplicate-url"}
	duplicate.Candidate.Catalog.Status = "possible"
	reviews := []candidate.Document{clear, duplicate}
	r, err := Build(ctx, db, saturday, reviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Eligible) != 1 || len(r.Unresolved) != 2 {
		t.Fatalf("lost new or changed pair %+v", r)
	}
	item := r.Eligible[0]
	if item.Change != "changed" || item.ReviewPath != "/discovery#pair-"+clear.Candidate.ID || item.Pair.Score == nil ||
		item.Pair.Book.URL != b.SourceURL || item.Pair.Audio.URL != a.SourceURL || item.Pair.ArchiveURL != "https://archive.org/details/lantern_1" {
		t.Fatalf("unexpected pick %+v", item)
	}
	if !r.Unresolved[0].PossibleDuplicate || r.Unresolved[1].Change != "new" || len(r.Unresolved[1].Pair.Blocked) == 0 ||
		r.Unresolved[1].Pair.Score != nil {
		t.Fatalf("expected duplicate and rights blockers %+v", r.Unresolved)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-duplicate-url", clear.Candidate.Catalog.Reviewer, clear.Candidate.Policy.URL, clear.Candidate.Assets[0].SHA256} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("leaked manual review data")
		}
	}
	next, err := Build(ctx, db, saturday.AddDate(0, 0, 7), reviews)
	if err != nil || len(next.Eligible) != 1 || next.Eligible[0].Change != "reviewed" || len(next.Unresolved) != 1 || next.Unresolved[0].Change != "reviewed" {
		t.Fatalf("unchanged manual reviews mislabelled %+v, %v", next, err)
	}
	again, err := Build(ctx, db, saturday, reviews)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("non-repeatable report")
	}
	duplicate.Candidate.Catalog.CheckedOn = "2026-03-15"
	clear.Candidate.Policy.ReviewedOn = "2026-03-15"
	past, err := Build(ctx, db, saturday, reviews)
	if err != nil || past.FutureReviews != 2 || len(past.Eligible) != 0 || len(past.Unresolved) != 3 {
		t.Fatalf("applied future reviews %+v, %v", past, err)
	}
	for _, item := range past.Unresolved {
		if item.PossibleDuplicate || item.Pair.CatalogStatus != "unknown" || item.Pair.Quality != nil {
			t.Fatal("future review judgments visible in a backdated report")
		}
	}
	// 16:00 UTC is midnight of the next Singapore review date.
	midnight := time.Date(2026, 3, 14, 16, 0, 0, 0, time.UTC)
	newDay, err := Build(ctx, db, midnight, reviews)
	if err != nil || newDay.FutureReviews != 0 || len(newDay.Eligible) != 1 || !newDay.Unresolved[0].PossibleDuplicate {
		t.Fatalf("wrong review date boundary %+v, %v", newDay, err)
	}
	clear.Candidate.Assets[0].Evidence[0].ReviewedOn = "2026-03-16"
	if !reviewedAfter(clear.Candidate, "2026-03-15") {
		t.Fatal("accepted future asset evidence")
	}
}
