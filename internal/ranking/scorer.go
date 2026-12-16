// Package ranking evaluates discovery opportunities from private candidate metadata.
// A ranking is a recommendation for review and cannot authorize publication.
package ranking

import (
	"math"
	"slices"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

// Component gives the normalized 0–100 value, its percentage weight, and
// the original count where applicable. An unavailable value remains null.
type Component struct {
	Name        string                 `json:"name"`
	Weight      int                    `json:"weight"`
	Value       *int                   `json:"value"`
	Observation *candidate.Observation `json:"observation,omitempty"`
}

// Result describes one proposal. Compare totals only within the same cohort.
type Result struct {
	Cohort     string      `json:"cohort"`
	Score      *int        `json:"score"`
	Band       string      `json:"band,omitempty"`
	Components []Component `json:"components"`
	Missing    []string    `json:"missing"`
	Blocked    []string    `json:"blocked"`
}

// Band maps a rounded percentage to its review queue.
func Band(score int) string {
	switch {
	case score < 0 || score > 100:
		return ""
	case score >= 85:
		return "priority_review"
	case score >= 70:
		return "shortlist"
	case score >= 50:
		return "hold"
	default:
		return "skip"
	}
}

// Score uses exactly one observation per supported signal from the selected
// snapshots. Missing inputs never shift weight onto the other components.
func Score(c candidate.Candidate, now time.Time) Result {
	rights := candidate.Evaluate(c, now)
	r := Result{Missing: []string{}, Blocked: rights.Reasons}
	today := now.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
	book, audio := observations(c.Popularity)
	var bookScore, audioScore, gapScore, qualityScore *int
	if book != nil && c.SourceIDs != nil && c.SourceIDs.Gutenberg != "" {
		if book.WindowDays == nil {
			r.Cohort = "opds"
			bookScore = popularity(book, today, 1, 100000)
		} else {
			r.Cohort = "chart"
			bookScore = popularity(book, today, *book.WindowDays, 1000)
		}
	}
	if audio != nil && c.SourceIDs != nil && c.SourceIDs.InternetArchive != "" {
		audioScore = popularity(audio, today, 1, 10000)
	}
	cat := c.Catalog
	switch {
	case cat.Status == "duplicate" || cat.Status == "possible" || len(cat.Matches) > 0:
		r.Blocked = append(r.Blocked, "LingQ catalog comparison has a duplicate or unresolved match")
	case cat.Status == "clear" && strings.TrimSpace(cat.Reviewer) != "" && strings.TrimSpace(cat.Query) != "" &&
		strings.TrimSpace(cat.Notes) != "" && validDate(cat.CheckedOn, today):
		gap := 100
		gapScore = &gap
	}
	if q := c.Quality; q != nil && validQuality(q.Text) && validQuality(q.Audio) {
		mean := (*q.Text + *q.Audio + 1) / 2
		qualityScore = &mean
	}

	r.Components = []Component{
		{Name: "book_popularity", Weight: 30, Value: bookScore, Observation: book},
		{Name: "audio_popularity", Weight: 20, Value: audioScore, Observation: audio},
		{Name: "lingq_gap", Weight: 25, Value: gapScore},
		{Name: "learner_suitability", Weight: 15, Value: suitability(c.CEFR)},
		{Name: "quality", Weight: 10, Value: qualityScore},
	}
	total := 0
	for _, part := range r.Components {
		if part.Value == nil {
			r.Missing = append(r.Missing, part.Name)
			continue
		}
		total += *part.Value * part.Weight
	}
	if rights.Eligible && len(r.Blocked) == 0 && len(r.Missing) == 0 {
		score := (total + 50) / 100
		r.Score, r.Band = &score, Band(score)
	}
	return r
}

// Refuse to cherry-pick among competing observations, even when one is
// missing. The caller selects a single snapshot before combining providers.
func observations(metrics []candidate.Observation) (book, audio *candidate.Observation) {
	var books, recordings int
	for i := range metrics {
		m := metrics[i]
		switch {
		case m.Source == "gutenberg" && m.Metric == "downloads":
			books++
			if m.WindowDays == nil || slices.Contains([]int{1, 7, 30}, *m.WindowDays) {
				book = &m
			}
		case m.Source == "internet_archive" && m.Metric == "views" && m.WindowDays != nil && *m.WindowDays == 30:
			recordings++
			audio = &m
		}
	}
	if books != 1 {
		book = nil
	}
	if recordings != 1 {
		audio = nil
	}
	return book, audio
}

func validDate(date, today string) bool {
	t, err := time.Parse(time.DateOnly, date)
	return err == nil && t.Year() > 0 && date <= today
}

func validQuality(n *int) bool {
	return n != nil && *n >= 0 && *n <= 100
}

func popularity(m *candidate.Observation, today string, divisor, ceiling int) *int {
	if m.Value == nil || *m.Value < 0 || !validDate(m.ObservedOn, today) {
		return nil
	}
	count := float64(*m.Value) / float64(divisor)
	score := min(100, int(math.Round(100*math.Log1p(count)/math.Log1p(float64(ceiling)))))
	return &score
}

func suitability(cefr *candidate.CEFRRange) *int {
	if cefr == nil {
		return nil
	}
	levels := []string{"A1", "A2", "B1", "B2", "C1", "C2"}
	points := []int{80, 100, 100, 75, 50, 25}
	lo, hi := slices.Index(levels, cefr.Min), slices.Index(levels, cefr.Max)
	if lo < 0 || hi < lo {
		return nil
	}
	sum := 0
	for _, value := range points[lo : hi+1] {
		sum += value
	}
	n := hi - lo + 1
	mean := (sum + n/2) / n
	return &mean
}
