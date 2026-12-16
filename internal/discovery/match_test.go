package discovery

import (
	"reflect"
	"slices"
	"testing"

	"lingq_upload/internal/candidate"
)

func matchBook(id, title string) Entry {
	e := pgEntry(id, title, "Writer, Alex", pgPopular, 1)
	pgBibliography(&e, title, []string{"Writer, Alex"})
	e.Document.Candidate.Edition.Language = "en-GB"
	return e
}

func matchRecording(id, title, ref string) Entry {
	b := libriVoxBook{Language: "English", Title: title}
	if ref != "" {
		b.TextURL = "https://www.gutenberg.org/etext/" + ref
	}
	e := b.entry(id, lvTestTime)
	e.Document.Candidate.Work.Authors = []string{"Alex Writer"}
	return e
}

func TestMatchesExplicitReferences(t *testing.T) {
	const title = "A Reader’s Tale: Sand & Sea"
	one := matchRecording("1", "A READER'S tale – sand and sea", "11")
	two := matchRecording("2", title+" (version 3)", "11")
	three := matchRecording("3", title+" (abridged)", "11")
	entries := []Entry{
		three, matchBook("11", title), two, one, matchBook("22", title),
		matchRecording("4", title, "99"), // outside this catalog
	}
	got := Matches(entries)
	if len(got) != 3 {
		t.Fatalf("expected three alternative readings, got %+v", got)
	}
	for i, id := range []string{"librivox:1", "librivox:2", "librivox:3"} {
		m := got[i]
		if m.EditionID != "gutenberg:11" || m.RecordingID != id || m.Review != (i == 2) ||
			!slices.Contains(m.Reasons, "gutenberg_reference") {
			t.Fatalf("wrong pair or evidence: %+v", m)
		}
		if i < 2 && m.Confidence != "high" {
			t.Fatalf("expected high confidence: %+v", m)
		}
	}
	if !slices.Contains(got[2].Reasons, "abridgment_or_adaptation") {
		t.Fatalf("abridged version needs review: %+v", got[2])
	}
	slices.Reverse(entries)
	if !reflect.DeepEqual(got, Matches(entries)) {
		t.Fatal("matching depends on input order")
	}
}

func TestMatchesRequireReview(t *testing.T) {
	const title = "The Lantern"
	for _, tc := range []struct {
		name, book, recording, ref, reason string
		edit                               func(*candidate.Candidate)
	}{
		{"translations", title + " (Fox translation)", title + " (translated by Gray)", "", "translation", nil},
		{"collection", title + " and Other Stories", title, "", "collection", nil},
		{"adaptation", title, title + " (retold)", "", "abridgment_or_adaptation", nil},
		{"edition", title + " [revised edition]", title, "", "edition_notes", nil},
		{"conflicting title", title, "The Orchard", "11", "title_mismatch", nil},
		{"conflicting ID", title, title, "11", "conflicting_reference", func(c *candidate.Candidate) { c.SourceIDs.Gutenberg = "123" }},
		{"conflicting recording", title, title, "11", "conflicting_reference", func(c *candidate.Candidate) { c.SourceIDs.LibriVox = "2" }},
		{"conflicting author", title, title, "11", "authors_mismatch", func(c *candidate.Candidate) { c.Work.Authors = []string{"Pat Author"} }},
		{"missing author", title, title, "11", "authors_unknown", func(c *candidate.Candidate) { c.Work = nil }},
		{"missing language", title, title, "11", "language_unknown", func(c *candidate.Candidate) { c.Recording.Language = "" }},
		{"language", title, title, "11", "language_mismatch", func(c *candidate.Candidate) { c.Recording.Language = "fr" }},
		{"translated reading", title, title, "11", "translation", func(c *candidate.Candidate) { c.Work.Language = "ru" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			audio := matchRecording("1", tc.recording, tc.ref)
			if tc.edit != nil {
				tc.edit(audio.Document.Candidate)
			}
			got := Matches([]Entry{matchBook("11", tc.book), audio})
			if len(got) != 1 || !got[0].Review || got[0].Confidence != "low" || !slices.Contains(got[0].Reasons, tc.reason) {
				t.Fatalf("expected review with %s, got %+v", tc.reason, got)
			}
		})
	}
}

func TestMatchesTitleFallback(t *testing.T) {
	const title = "A Long Journey"
	book := matchBook("11", title)
	other := matchBook("12", title)
	audio := matchRecording("1", title, "")
	unrelated := matchRecording("2", title, "")
	unrelated.Document.Candidate.Work.Authors = []string{"Jordan Reader"}
	for _, e := range []Entry{
		unrelated, matchRecording("3", title+" Home", ""), matchRecording("4", "Journey", ""), {},
	} {
		if got := Matches([]Entry{book, e}); len(got) != 0 {
			t.Fatalf("paired unrelated records: %+v", got)
		}
	}
	got := Matches([]Entry{book, audio})
	if len(got) != 1 || !got[0].Review || got[0].Confidence != "medium" || !slices.Contains(got[0].Reasons, "no_gutenberg_reference") {
		t.Fatalf("metadata alone needs review: %+v", got)
	}
	got = Matches([]Entry{book, other, audio})
	if len(got) != 2 || !got[0].Review || !got[1].Review || !slices.Contains(got[0].Reasons, "multiple_editions") {
		t.Fatalf("expected two ambiguous editions: %+v", got)
	}
}

func TestMatchesUncertainSource(t *testing.T) {
	book := matchBook("11", "The Lantern")
	audio := matchRecording("2", "The Lantern", "11")
	got := Matches([]Entry{book, audio, audio})
	if len(got) != 1 || !got[0].Review || !slices.Contains(got[0].Reasons, "duplicate_provider_id") {
		t.Fatalf("expected a single review for repeated IDs: %+v", got)
	}
	book.Document.Candidate.SourceIDs.Gutenberg = "12"
	got = Matches([]Entry{book, audio})
	if len(got) != 1 || !got[0].Review || !slices.Contains(got[0].Reasons, "conflicting_reference") {
		t.Fatalf("ignored mismatched edition ID: %+v", got)
	}
	book = matchBook("11", "The Lantern")
	book.Warnings = []string{pgUnverified}
	got = Matches([]Entry{book, audio})
	if len(got) != 1 || !got[0].Review || !slices.Contains(got[0].Reasons, "unverified_metadata") {
		t.Fatalf("trusted a chart byline: %+v", got)
	}
}

func TestMatchesEnglishCatalogForms(t *testing.T) {
	for _, tt := range []struct {
		book, audio string
		review      bool
	}{
		{"Wells, H. G. (Herbert George)", "H. G. Wells", false},
		{"Baum, L. Frank (Lyman Frank)", "L. Frank Baum", false},
		{"Doyle, Arthur Conan", "Sir Arthur Conan Doyle", false},
		{"Wells, H. G. (Henry Thomas)", "H. G. Wells", true},
		{"Wells, H. G. (translator)", "H. G. Wells", true},
	} {
		book, audio := matchBook("35", "The Time Machine"), matchRecording("817", "Time Machine", "35")
		book.Document.Candidate.Work.Authors = []string{tt.book}
		audio.Document.Candidate.Work.Authors = []string{tt.audio}
		got := Matches([]Entry{book, audio})
		if len(got) != 1 || got[0].Review != tt.review || !slices.Contains(got[0].Reasons, "leading_article_omitted") {
			t.Errorf("unexpected match for %q: %+v", tt.book, got)
		}
	}
	if len(Matches([]Entry{matchBook("35", "The Time Machine"), matchRecording("817", "Time Machine", "")})) != 0 {
		t.Fatal("stripped article without a source reference")
	}
}
