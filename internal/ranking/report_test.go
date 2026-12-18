package ranking

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

// Return independent source observations and a review read back from disk format.
// A refresh can then change the live track list without changing the review.
func reviewedPair(t *testing.T, text, recording string) (discovery.Entry, discovery.Entry, candidate.Document) {
	t.Helper()
	fixture := scoringFixture(t)
	title := fixture.Work.Title
	fixture.Edition.Title, fixture.Recording.Title = title, title
	bookID, audioID := "gutenberg:"+text, "librivox:"+recording
	book := discovery.Entry{
		Source: "gutenberg", EditionID: bookID, WorkID: bookID,
		SourceURL: "https://www.gutenberg.org/browse/scores/top", RetrievedAt: scoreTime,
		Downloads: fixture.Popularity[0].Value, WindowDays: fixture.Popularity[0].WindowDays,
		Document: candidate.Document{
			Title: title, SourceURL: "https://www.gutenberg.org/ebooks/" + text,
			Candidate: &candidate.Candidate{
				Version: 1, ID: bookID, Visibility: "private", Work: fixture.Work, Edition: fixture.Edition,
				SourceIDs: &candidate.SourceIDs{Gutenberg: text}, Popularity: fixture.Popularity[:1],
			},
		},
	}
	audio := discovery.Entry{
		Source: "librivox", RecordingID: audioID, WorkID: audioID,
		SourceURL: "https://librivox.org/lantern-" + recording, RetrievedAt: scoreTime,
		Document: candidate.Document{
			Title: title, Candidate: &candidate.Candidate{
				Version: 1, ID: audioID, Visibility: "private", Work: fixture.Work, Recording: fixture.Recording,
				SourceIDs:  &candidate.SourceIDs{Gutenberg: text, LibriVox: recording, InternetArchive: "lantern_" + recording},
				Popularity: fixture.Popularity[1:],
			},
		},
	}
	doc, err := Draft([]discovery.Entry{book, audio}, bookID, audioID)
	if err != nil {
		t.Fatal(err)
	}
	p := doc.Candidate
	p.Catalog, p.CEFR, p.Quality = fixture.Catalog, fixture.CEFR, fixture.Quality
	p.Assets, p.Policy, p.Territories = fixture.Assets, fixture.Policy, fixture.Territories
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	review, err := candidate.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return book, audio, review
}

func TestReportRanking(t *testing.T) {
	book, first, a := reviewedPair(t, "11", "100")
	_, second, b := reviewedPair(t, "11", "101")
	_, third, c := reviewedPair(t, "11", "102")
	other, reading, d := reviewedPair(t, "12", "103")
	unmatched, _, _ := reviewedPair(t, "13", "104")
	// Use observed counts from the catalog despite stale counts in the review.
	*third.Document.Candidate.Popularity[0].Value = 10000
	other.WindowDays, other.Document.Candidate.Popularity[0].WindowDays = nil, nil
	*other.Downloads = 100000
	entries := []discovery.Entry{reading, second, book, first, third, other, unmatched}
	reviews := []candidate.Document{b, d, c, a}
	got, err := Build(entries, reviews, scoreTime)
	if err != nil {
		t.Fatal(err)
	}
	if got.DistinctWorks != 3 || got.EligibleWorks != 2 || got.EligiblePairs != 4 || len(got.Ranked) != 4 ||
		len(got.Unmatched) != 1 || got.Unmatched[0].ID != unmatched.EditionID {
		t.Fatalf("unexpected work counts or lost alternative reading: %+v", got)
	}
	for i, r := range got.Ranked {
		if r.ID != []string{c.Candidate.ID, a.Candidate.ID, b.Candidate.ID, d.Candidate.ID}[i] ||
			r.Score == nil || *r.Score != []int{79, 69, 69, 89}[i] ||
			r.Cohort != []string{"chart", "chart", "chart", "opds"}[i] {
			t.Errorf("incorrect order or value for %s", r.ID)
		}
	}
	if got.Ranked[1].Book.URL != book.Document.SourceURL || got.Ranked[1].Audio.URL != first.SourceURL ||
		got.Ranked[1].ArchiveURL != "https://archive.org/details/lantern_100" {
		t.Fatal("missing source links")
	}
	slices.Reverse(entries)
	slices.Reverse(reviews)
	again, err := Build(entries, reviews, scoreTime)
	if err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("unstable report after reordering input: %v", err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Example reviewer", "Taylor Reed", "Casey Lane", "sample.txt",
		"Fictional permission", "permissions/text", a.Candidate.Assets[0].SHA256, "No matching edition", "approval_status"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("report contained a private review detail %q", secret)
		}
	}
}

func TestReportGates(t *testing.T) {
	book, first, a := reviewedPair(t, "11", "100")
	_, second, b := reviewedPair(t, "11", "101")
	_, third, c := reviewedPair(t, "11", "102")
	_, unreviewed, _ := reviewedPair(t, "11", "103")
	a.Candidate.Policy.Allowed = nil
	b.Candidate.Catalog.Query = ""
	third.Document.Title += " (abridged)"
	// Even complete provider-side decisions cannot authorize another pairing.
	unreviewed.Document.Candidate.Assets = c.Candidate.Assets
	got, err := Build([]discovery.Entry{book, first, second, third, unreviewed}, []candidate.Document{a, b, c}, scoreTime)
	if err != nil {
		t.Fatal(err)
	}
	if got.EligibleWorks != 0 || got.EligiblePairs != 0 || len(got.Ranked) != 0 ||
		len(got.Blocked) != 3 || len(got.Incomplete) != 1 {
		t.Fatalf("incorrect exclusion counts %+v", got)
	}
	if !slices.Contains(got.Incomplete[0].Missing, "lingq_gap") || !got.Blocked[1].Match.Review {
		t.Fatal("catalog or edition flags missing")
	}
	for _, row := range got.Blocked {
		if row.Score != nil || row.Band != "" || len(row.Blocked) == 0 {
			t.Fatalf("blocked row %s scored or missing reasons", row.ID)
		}
	}
}

func TestReportCatalogEvidence(t *testing.T) {
	for _, tc := range []struct {
		status              string
		match, missingQuery bool
		want                string
	}{
		{"clear", false, false, "clear"},
		{"clear", false, true, "unknown"},
		{"clear", true, false, "possible"},
		{"unknown", true, true, "possible"},
		{"possible", false, false, "possible"},
		{"duplicate", true, false, "duplicate"},
	} {
		t.Run(tc.status+"-to-"+tc.want, func(t *testing.T) {
			book, audio, doc := reviewedPair(t, "11", "100")
			cat := &doc.Candidate.Catalog
			cat.Status = tc.status
			if tc.match {
				cat.Matches = []string{"private-match-123"}
			}
			if tc.missingQuery {
				cat.Query = ""
			}
			before := Score(*doc.Candidate, scoreTime)
			got, err := Build([]discovery.Entry{book, audio}, []candidate.Document{doc}, scoreTime)
			if err != nil {
				t.Fatal(err)
			}
			rows := append(append(got.Ranked, got.Incomplete...), got.Blocked...)
			if len(rows) != 1 || rows[0].CatalogStatus != tc.want || cat.Status != tc.status {
				t.Fatalf("incorrect catalog conclusion for %s", tc.status)
			}
			if !reflect.DeepEqual(rows[0].Result, before) {
				t.Fatal("catalog display changed the score or reasons")
			}
			raw, err := json.Marshal(got)
			if err != nil || strings.Contains(string(raw), "private-match-123") {
				t.Fatal("report could not be safely exported")
			}
		})
	}
}

func TestReportRejectsStaleReview(t *testing.T) {
	book, audio, doc := reviewedPair(t, "11", "100")
	entries := []discovery.Entry{book, audio}
	if _, err := Build(entries, []candidate.Document{doc, doc}, scoreTime); err == nil {
		t.Fatal("duplicate review accepted")
	}
	if _, err := Build(entries[:1], []candidate.Document{doc}, scoreTime); err == nil {
		t.Fatal("unmatched review accepted")
	}
	audio.Document.Candidate.Recording.Chapters[0].MP3URL = "https://example.org/changed.mp3"
	if _, err := Build(entries, []candidate.Document{doc}, scoreTime); err == nil {
		t.Fatal("stale review accepted for a replaced audio track")
	}
}

func TestReportRecordingWarnings(t *testing.T) {
	book, audio, doc := reviewedPair(t, "11", "100")
	for _, warning := range []string{"archive_conflicting_ids", "incomplete_sections"} {
		audio.Warnings = []string{warning}
		got, err := Build([]discovery.Entry{book, audio}, []candidate.Document{doc}, scoreTime)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Blocked) != 1 || got.Blocked[0].Score != nil || got.EligiblePairs != 0 {
			t.Errorf("recording with %s must remain blocked", warning)
		} else if warning == "archive_conflicting_ids" && got.Blocked[0].ArchiveURL != "" {
			t.Fatal("conflicting identifiers left an arbitrary Archive link")
		}
	}
}

func TestDraftBinding(t *testing.T) {
	book, audio, review := reviewedPair(t, "11", "100")
	entries := []discovery.Entry{book, audio}
	draft, err := Draft(entries, book.EditionID, audio.RecordingID)
	if err != nil {
		t.Fatal(err)
	}
	draft.Candidate.Recording.Chapters[0].Title = "changed"
	if _, err := Build(entries, []candidate.Document{draft}, scoreTime); err == nil {
		t.Fatal("draft edits changed the trusted source")
	}
	audio.Warnings = []string{"archive_conflicting_ids", "private information"}
	got, err := Build([]discovery.Entry{book, audio}, []candidate.Document{review}, scoreTime)
	if err != nil || len(got.Blocked) != 1 || got.Blocked[0].Score != nil || got.Blocked[0].ArchiveURL != "" ||
		!slices.Equal(got.Blocked[0].Audio.Warnings, []string{"archive_conflicting_ids"}) {
		t.Fatalf("conflicting identifiers should block ranking without exporting unknown warnings: %v", err)
	}
	first := pairID(discovery.Match{EditionID: "a", RecordingID: "b-c"})
	second := pairID(discovery.Match{EditionID: "a-b", RecordingID: "c"})
	long := pairID(discovery.Match{EditionID: strings.Repeat("a", 128), RecordingID: "b"})
	if first == second || len(long) > 128 {
		t.Fatal("ambiguous or oversized pair identifiers")
	}
}
