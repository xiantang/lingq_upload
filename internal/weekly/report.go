// Package weekly prepares a private change report from read-only discovery data.
package weekly

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
	"lingq_upload/internal/storage"
)

// Report compares the current catalog with the same local time seven days ago.
type Report struct {
	WindowStart       time.Time    `json:"window_start"`
	WindowEnd         time.Time    `json:"window_end"`
	Timezone          string       `json:"timezone"`
	LatestObservation *time.Time   `json:"latest_observation"`
	LatestBook        *time.Time   `json:"latest_book"`
	LatestAudio       *time.Time   `json:"latest_audio"`
	Stale             bool         `json:"stale"`
	FutureReviews     int          `json:"future_reviews"`
	Eligible          []Item       `json:"eligible"`
	Unresolved        []Item       `json:"unresolved"`
	Graded            []GradedItem `json:"graded"`
	FailedJobs        []Failure    `json:"failed_jobs"`
}

// GradedItem describes an unranked graded-reader listing for manual review.
type GradedItem struct {
	Change     string `json:"change"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Author     string `json:"author"`
	URL        string `json:"url"`
	ReviewPath string `json:"review_path"`
}

// Item links to one current pair or one unpaired catalog source.
type Item struct {
	Change            string          `json:"change"`
	ReviewPath        string          `json:"review_path"`
	Pair              *ranking.Row    `json:"pair,omitempty"`
	Source            *ranking.Source `json:"source,omitempty"`
	PossibleDuplicate bool            `json:"possible_duplicate"`
}

// Failure is one recorded job failure in the reporting window.
type Failure struct {
	Job        string    `json:"job"`
	Code       string    `json:"code"`
	FinishedAt time.Time `json:"finished_at"`
}

// Build uses current reviews only. They are external files, so they cannot
// establish a previous score or an earlier review decision.
func Build(ctx context.Context, db *storage.Store, end time.Time, reviews []candidate.Document) (Report, error) {
	start := end.AddDate(0, 0, -7)
	input, err := db.WeeklyInputs(ctx, start, end)
	if err != nil {
		return Report{}, err
	}
	today := end.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
	supplied := len(reviews)
	reviews = slices.DeleteFunc(slices.Clone(reviews), func(doc candidate.Document) bool {
		return reviewedAfter(doc.Candidate, today)
	})
	current, err := ranking.Build(input.Current, reviews, end)
	if err != nil {
		return Report{}, err
	}
	report := Report{
		WindowStart: start, WindowEnd: end, Timezone: end.Location().String(),
		FutureReviews: supplied - len(reviews),
		Eligible:      []Item{}, Unresolved: []Item{}, Graded: []GradedItem{}, FailedJobs: []Failure{},
	}
	report.addFailures(input.Failures)
	previous, changes := report.catalogChanges(input)

	type pairKey struct{ edition, recording string }
	oldPairs := make(map[pairKey]discovery.Match)
	wasPaired := make(map[string]bool)
	for _, m := range discovery.Matches(input.Previous) {
		oldPairs[pairKey{m.EditionID, m.RecordingID}] = m
		wasPaired[m.EditionID], wasPaired[m.RecordingID] = true, true
	}
	reviewed := map[string]candidate.Catalog{}
	for _, doc := range reviews {
		reviewed[doc.Candidate.ID] = doc.Candidate.Catalog
	}
	for _, rows := range [][]ranking.Row{current.Ranked, current.Blocked, current.Incomplete} {
		for i := range rows {
			r := &rows[i]
			was, exists := oldPairs[pairKey{r.Match.EditionID, r.Match.RecordingID}]
			cat, hasReview := reviewed[r.ID]
			item := Item{Pair: r, ReviewPath: "/discovery#pair-" + r.ID,
				PossibleDuplicate: cat.Status == "possible" || cat.Status == "duplicate" || len(cat.Matches) > 0}
			switch {
			case !exists:
				item.Change = "new"
			case changes[r.Book.ID] != "" || changes[r.Audio.ID] != "" || !reflect.DeepEqual(was, r.Match):
				item.Change = "changed"
			case hasReview:
				item.Change = "reviewed"
			default:
				continue
			}
			r.Book.URL = ranking.PublicURL(r.Book.URL)
			r.Audio.URL = ranking.PublicURL(r.Audio.URL)
			r.ArchiveURL = ranking.PublicURL(r.ArchiveURL)
			if r.Score != nil {
				report.Eligible = append(report.Eligible, item)
			} else {
				report.Unresolved = append(report.Unresolved, item)
			}
		}
	}
	for i := range current.Unmatched {
		src := &current.Unmatched[i]
		change := changes[src.ID]
		if old, ok := previous[src.ID]; ok && (wasPaired[old.EditionID] || wasPaired[old.RecordingID]) {
			change = "changed"
		}
		if change == "" {
			continue
		}
		src.URL = ranking.PublicURL(src.URL)
		report.Unresolved = append(report.Unresolved, Item{Change: change, Source: src, ReviewPath: "/discovery#source-" + src.ID})
	}
	return report, nil
}

func (r *Report) addFailures(failures []storage.JobFailure) {
	for _, job := range failures {
		r.FailedJobs = append(r.FailedJobs, Failure{
			Job: job.Job, Code: job.Code, FinishedAt: time.Unix(job.Finished, 0).In(r.WindowEnd.Location()),
		})
	}
	slices.SortFunc(r.FailedJobs, func(a, b Failure) int {
		if !a.FinishedAt.Equal(b.FinishedAt) {
			return b.FinishedAt.Compare(a.FinishedAt)
		}
		if a.Job != b.Job {
			return cmp.Compare(a.Job, b.Job)
		}
		return cmp.Compare(a.Code, b.Code)
	})
}

// Only the two audiobook discovery inputs determine ranking freshness.
func (r *Report) catalogChanges(input storage.WeeklyInput) (map[string]discovery.Entry, map[string]string) {
	end := r.WindowEnd
	previous := make(map[string]discovery.Entry)
	for _, e := range input.Previous {
		previous[e.Document.Candidate.ID] = comparableEntry(e)
	}
	changes := make(map[string]string)
	for _, e := range input.Current {
		id := e.Document.Candidate.ID
		old, ok := previous[id]
		if !ok {
			changes[id] = "new"
		} else if !reflect.DeepEqual(old, comparableEntry(e)) {
			changes[id] = "changed"
		}
		if discovery.IsGradedSource(e.Source) {
			if changes[id] != "" {
				r.Graded = append(r.Graded, gradedItem(e, changes[id]))
			}
			continue
		}
		at := e.CatalogTime().In(end.Location())
		if r.LatestObservation == nil || at.After(*r.LatestObservation) {
			r.LatestObservation = &at
		}
		if e.Source == "gutenberg" && (r.LatestBook == nil || at.After(*r.LatestBook)) {
			r.LatestBook = &at
		}
		if e.Source == "librivox" && (r.LatestAudio == nil || at.After(*r.LatestAudio)) {
			r.LatestAudio = &at
		}
	}
	slices.SortFunc(r.Graded, func(a, b GradedItem) int { return cmp.Compare(a.ID, b.ID) })
	r.Stale = input.UpstreamFailed || r.LatestBook == nil || r.LatestAudio == nil ||
		end.Sub(*r.LatestBook) > 36*time.Hour || end.Sub(*r.LatestAudio) > 36*time.Hour
	return previous, changes
}

func gradedItem(e discovery.Entry, change string) GradedItem {
	c := e.Document.Candidate
	author := e.Document.Author
	if author == "" && c.Work != nil {
		author = strings.Join(c.Work.Authors, ", ")
	}
	link := ranking.PublicURL(e.SourceURL)
	if !discovery.IsEnglishEReaderBookURL(link) && !discovery.IsStorybooksCanadaURL(link) {
		link = ""
	}
	return GradedItem{Change: change, ID: c.ID, Title: e.Document.Title, Author: author,
		URL: link, ReviewPath: "/discovery#source-" + c.ID}
}

// A review is one document. Never combine future judgments with past evidence.
// Dates use the same Singapore calendar as the ranking and rights checks.
func reviewedAfter(c *candidate.Candidate, date string) bool {
	if c == nil {
		return false // Let ranking reject invalid input.
	}
	if c.Catalog.CheckedOn > date || c.Policy.ReviewedOn > date {
		return true
	}
	for _, a := range c.Assets {
		if a.ReviewedOn > date {
			return true
		}
		for _, e := range a.Evidence {
			if e.ReviewedOn > date {
				return true
			}
		}
	}
	return false
}

// Repeated observations with identical measurements are routine refreshes.
// Copy the candidate and metrics before ignoring collection times.
func comparableEntry(e discovery.Entry) discovery.Entry {
	e.RetrievedAt = time.Time{}
	e.EnrichedAt, e.CatalogRetrievedAt = nil, nil
	c := *e.Document.Candidate
	c.Popularity = slices.Clone(c.Popularity)
	for i := range c.Popularity {
		c.Popularity[i].ObservedOn = ""
	}
	e.Document.Candidate = &c
	return e
}
