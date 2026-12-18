// Report assembly is offline. A review belongs to one specific combination
// of catalog records. Neither provider's permissions transfer to a new pair.
package ranking

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

// Source links a report row to the provider snapshot used in the calculation.
type Source struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	URL                string     `json:"url"`
	RetrievedAt        time.Time  `json:"retrieved_at"`
	CatalogRetrievedAt *time.Time `json:"catalog_retrieved_at,omitempty"`
	Rank               *int       `json:"rank,omitempty"`
	Downloads          *int64     `json:"downloads,omitempty"`
	WindowDays         *int       `json:"window_days,omitempty"`
	Warnings           []string   `json:"warnings,omitempty"`
}

// Row includes evidence for one pair without exporting private review documents.
type Row struct {
	ID            string               `json:"id"`
	Book          Source               `json:"book"`
	Audio         Source               `json:"audio"`
	ArchiveURL    string               `json:"archive_url,omitempty"`
	Match         discovery.Match      `json:"match"`
	CatalogStatus string               `json:"catalog_status"`
	CEFR          *candidate.CEFRRange `json:"cefr,omitempty"`
	Quality       *candidate.Quality   `json:"quality,omitempty"`
	Result
}

// Report separates scored pairs, blocked pairs, missing signals and unmatched sources.
type Report struct {
	EvaluatedOn   string   `json:"evaluated_on"`
	DistinctWorks int      `json:"distinct_works"`
	EligibleWorks int      `json:"eligible_works"`
	EligiblePairs int      `json:"eligible_pairs"`
	Ranked        []Row    `json:"ranked"`
	Blocked       []Row    `json:"blocked"`
	Incomplete    []Row    `json:"incomplete"`
	Unmatched     []Source `json:"unmatched"`
}

func source(e discovery.Entry) Source {
	link := e.SourceURL
	if e.Source == "gutenberg" && e.Document.SourceURL != "" {
		link = e.Document.SourceURL
	}
	var warnings []string
	for _, warning := range e.Warnings {
		switch warning {
		case "unverified_title_or_author", "incomplete_sections", "missing_title",
			"archive_missing_id", "archive_conflicting_ids", "archive_no_data", "archive_not_found", "archive_partial_data":
			warnings = append(warnings, warning)
		}
	}
	return Source{
		ID: e.Document.Candidate.ID, Title: e.Document.Title, URL: link,
		RetrievedAt: e.RetrievedAt, CatalogRetrievedAt: e.CatalogRetrievedAt, Warnings: warnings,
		Rank: e.Rank, Downloads: e.Downloads, WindowDays: e.WindowDays,
	}
}

// Index by provider identity, never by title. Treat conflicting aliases as
// invalid rather than pairing a review with an arbitrary snapshot.
type catalog struct {
	books, audio map[string]discovery.Entry
}

func index(entries []discovery.Entry) (catalog, error) {
	c := catalog{map[string]discovery.Entry{}, map[string]discovery.Entry{}}
	for _, e := range entries {
		var dst map[string]discovery.Entry
		var key string
		switch {
		case e.Source == "gutenberg" && e.EditionID != "" && e.RecordingID == "":
			dst, key = c.books, e.EditionID
		case e.Source == "librivox" && e.RecordingID != "" && e.EditionID == "":
			dst, key = c.audio, e.RecordingID
		default:
			continue
		}
		if _, ok := dst[key]; ok || e.Document.Candidate == nil {
			return catalog{}, errors.New("ambiguous or missing discovery metadata")
		}
		dst[key] = e
	}
	return c, nil
}

func pairID(m discovery.Match) string {
	// Keep standard provider IDs readable. Imported IDs can contain the
	// separator or exceed the metadata limit when combined.
	id := m.EditionID + "-" + m.RecordingID
	if len(id) <= 128 && strings.Count(id, "-") == 1 {
		return id
	}
	return fmt.Sprintf("pair:%x", sha256.Sum256([]byte(m.EditionID+"\x00"+m.RecordingID)))
}

func (c catalog) draft(m discovery.Match) candidate.Document {
	book, audio := c.books[m.EditionID].Document, c.audio[m.RecordingID].Document
	b, a := book.Candidate, audio.Candidate
	ids := &candidate.SourceIDs{}
	if b.SourceIDs != nil {
		ids.Gutenberg = b.SourceIDs.Gutenberg
	}
	if a.SourceIDs != nil {
		ids.LibriVox, ids.InternetArchive = a.SourceIDs.LibriVox, a.SourceIDs.InternetArchive
	}
	p := &candidate.Candidate{
		Version: 1, ID: pairID(m), Visibility: "private",
		Work: b.Work, Edition: b.Edition, Recording: a.Recording, SourceIDs: ids,
		Catalog: candidate.Catalog{Status: "unknown"},
	}
	for _, obs := range b.Popularity {
		if obs.Source == "gutenberg" {
			p.Popularity = append(p.Popularity, obs)
		}
	}
	for _, obs := range a.Popularity {
		if obs.Source == "internet_archive" {
			p.Popularity = append(p.Popularity, obs)
		}
	}
	return candidate.Document{Title: book.Title, Author: book.Author, SourceURL: book.SourceURL, Candidate: p}
}

// Draft creates a private metadata template only for a proposed match.
func Draft(entries []discovery.Entry, edition, recording string) (candidate.Document, error) {
	c, err := index(entries)
	if err != nil {
		return candidate.Document{}, err
	}
	for _, m := range discovery.Matches(entries) {
		if m.EditionID == edition && m.RecordingID == recording {
			// Give the reviewer an independent, validated copy. Editing a
			// draft in memory must never mutate its source observations.
			raw, err := json.Marshal(c.draft(m))
			if err != nil {
				return candidate.Document{}, err
			}
			return candidate.Parse(raw)
		}
	}
	return candidate.Document{}, errors.New("choose an edition and recording from discover match")
}

// Use current measurements even when the review was prepared earlier. A
// different edition or a changed track list requires a new review.
func applyReview(pair *candidate.Candidate, review *candidate.Candidate) error {
	if !reflect.DeepEqual(pair.SourceIDs, review.SourceIDs) || !reflect.DeepEqual(pair.Work, review.Work) ||
		!reflect.DeepEqual(pair.Edition, review.Edition) || !reflect.DeepEqual(pair.Recording, review.Recording) {
		return errors.New("review does not match current sources, export a new pair draft")
	}
	pair.Assets, pair.Territories, pair.Policy = review.Assets, review.Territories, review.Policy
	pair.Catalog, pair.CEFR, pair.Quality = review.Catalog, review.CEFR, review.Quality
	return nil
}

// Build evaluates one consistent set of latest observations. Report order is
// stable within each comparable population, even when multiple readings tie.
func Build(entries []discovery.Entry, reviews []candidate.Document, now time.Time) (Report, error) {
	c, err := index(entries)
	if err != nil {
		return Report{}, err
	}
	byID := map[string]*candidate.Candidate{}
	for _, doc := range reviews {
		if doc.Candidate == nil || byID[doc.Candidate.ID] != nil {
			return Report{}, errors.New("missing or duplicate pair review")
		}
		byID[doc.Candidate.ID] = doc.Candidate
	}
	r := Report{EvaluatedOn: now.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly),
		Ranked: []Row{}, Blocked: []Row{}, Incomplete: []Row{}, Unmatched: []Source{}}
	works, eligible, matched := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range discovery.Matches(entries) {
		book, audio := c.books[m.EditionID], c.audio[m.RecordingID]
		p := c.draft(m).Candidate
		if review, ok := byID[p.ID]; ok {
			if err := applyReview(p, review); err != nil {
				return Report{}, err
			}
			delete(byID, p.ID)
		}
		row := Row{ID: p.ID, Book: source(book), Audio: source(audio), Match: m,
			CatalogStatus: p.Catalog.Status, CEFR: p.CEFR, Quality: p.Quality, Result: Score(*p, now)}
		// Display only the catalog conclusion supported by the scoring evidence.
		if len(p.Catalog.Matches) > 0 && row.CatalogStatus != "duplicate" {
			row.CatalogStatus = "possible"
		} else if row.CatalogStatus == "clear" && slices.Contains(row.Missing, "lingq_gap") {
			row.CatalogStatus = "unknown"
		}
		if p.SourceIDs.InternetArchive != "" && !slices.Contains(audio.Warnings, "archive_conflicting_ids") {
			row.ArchiveURL = "https://archive.org/details/" + p.SourceIDs.InternetArchive
		}
		matched[row.Book.ID], matched[row.Audio.ID] = true, true
		if m.Review {
			row.Blocked = append(row.Blocked, "Edition and recording require manual comparison")
		}
		if slices.Contains(audio.Warnings, "archive_conflicting_ids") || slices.Contains(audio.Warnings, "incomplete_sections") {
			row.Blocked = append(row.Blocked, "Recording identity or section list requires verification")
		}
		switch {
		case len(row.Blocked) > 0:
			row.Score, row.Band = nil, ""
			r.Blocked = append(r.Blocked, row)
		case row.Score == nil:
			r.Incomplete = append(r.Incomplete, row)
		default:
			eligible[book.WorkID] = true
			r.Ranked = append(r.Ranked, row)
		}
	}
	if len(byID) > 0 {
		return Report{}, errors.New("review has no current pair")
	}
	for _, group := range []map[string]discovery.Entry{c.books, c.audio} {
		for _, e := range group {
			if e.Source == "gutenberg" {
				works[e.WorkID] = true
			}
			if !matched[e.Document.Candidate.ID] {
				r.Unmatched = append(r.Unmatched, source(e))
			}
		}
	}
	r.DistinctWorks, r.EligibleWorks, r.EligiblePairs = len(works), len(eligible), len(r.Ranked)
	slices.SortFunc(r.Unmatched, func(a, b Source) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(r.Ranked, func(a, b Row) int {
		if a.Cohort != b.Cohort {
			return cmp.Compare(a.Cohort, b.Cohort)
		}
		if *a.Score != *b.Score {
			return cmp.Compare(*b.Score, *a.Score)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return r, nil
}
