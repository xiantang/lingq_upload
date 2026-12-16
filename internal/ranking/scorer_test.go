package ranking

import (
	"math"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

var scoreTime = time.Date(2025, 1, 1, 16, 0, 0, 0, time.UTC) // Jan 2 SGT

func scoringFixture(t *testing.T) candidate.Candidate {
	t.Helper()
	data, err := os.ReadFile("../candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := candidate.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	c := *doc.Candidate
	month := 30
	c.Popularity[1].WindowDays = &month
	*c.Popularity[0].Value = 270
	*c.Popularity[1].Value = 99
	return c
}

func TestScoreBreakdown(t *testing.T) {
	c := scoringFixture(t)
	c.Catalog.CheckedOn = "2025-01-02"
	got := Score(c, scoreTime)
	if got.Score == nil || *got.Score != 69 || got.Band != "hold" || got.Cohort != "chart" ||
		len(got.Missing) != 0 || len(got.Blocked) != 0 || len(got.Components) != 5 {
		t.Fatalf("unexpected score %+v", got)
	}
	for i, value := range []int{33, 50, 100, 100, 93} {
		p := got.Components[i]
		if p.Weight != []int{30, 20, 25, 15, 10}[i] || p.Value == nil || *p.Value != value {
			t.Errorf("wrong component %+v, want %d", p, value)
		}
	}
	for i := range c.Popularity {
		if !reflect.DeepEqual(got.Components[i].Observation, &c.Popularity[i]) {
			t.Errorf("observation %d lost", i)
		}
	}
	slices.Reverse(c.Popularity)
	if !reflect.DeepEqual(Score(c, scoreTime), got) {
		t.Fatal("metric order changed the score")
	}
}

func TestScoreCohortsAndWindows(t *testing.T) {
	for _, days := range []int{1, 7, 30} {
		c := scoringFixture(t)
		c.Popularity[0].WindowDays = &days
		*c.Popularity[0].Value = int64(9 * days)
		if got := Score(c, scoreTime); got.Score == nil || *got.Score != 69 || got.Cohort != "chart" {
			t.Errorf("%d-day chart result %+v", days, got)
		}
	}
	c := scoringFixture(t)
	c.Popularity[0].WindowDays = nil
	*c.Popularity[0].Value = 99999
	*c.Popularity[1].Value = math.MaxInt64
	if got := Score(c, scoreTime); got.Cohort != "opds" || got.Score == nil || *got.Score != 99 {
		t.Fatalf("unexpected feed result %+v", got)
	}
	*c.Popularity[0].Value, *c.Popularity[1].Value = 0, 0
	weekly := 7
	huge := int64(math.MaxInt64)
	c.Popularity = append(c.Popularity,
		candidate.Observation{Source: "internet_archive", Metric: "views", Value: &huge, WindowDays: &weekly},
		candidate.Observation{Source: "internet_archive", Metric: "views_all_time", Value: &huge})
	if got := Score(c, scoreTime); got.Score == nil || *got.Score != 49 || got.Band != "skip" {
		t.Fatalf("real zero replaced or ignored %+v", got)
	}
}

func TestScoreWithheld(t *testing.T) {
	for _, tc := range []struct {
		name, missing string
		edit          func(*candidate.Candidate)
	}{
		{"unknown", "lingq_gap", func(c *candidate.Candidate) { c.Catalog.Status = "unknown" }},
		{"reviewer", "lingq_gap", func(c *candidate.Candidate) { c.Catalog.Reviewer = " " }},
		{"query", "lingq_gap", func(c *candidate.Candidate) { c.Catalog.Query = "" }},
		{"notes", "lingq_gap", func(c *candidate.Candidate) { c.Catalog.Notes = "" }},
		{"date", "lingq_gap", func(c *candidate.Candidate) { c.Catalog.CheckedOn = "2025-01-03" }},
		{"assets", "", func(c *candidate.Candidate) { c.Assets = nil }},
		{"expired", "", func(c *candidate.Candidate) { c.Policy.ExpiresOn = "2025-01-01" }},
		{"match", "", func(c *candidate.Candidate) { c.Catalog.Matches = []string{"another edition"} }},
		{"possible", "", func(c *candidate.Candidate) { c.Catalog.Status = "possible" }},
		{"duplicate", "", func(c *candidate.Candidate) { c.Catalog.Status = "duplicate" }},
		{"CEFR", "learner_suitability", func(c *candidate.Candidate) { c.CEFR = nil }},
		{"reversed", "learner_suitability", func(c *candidate.Candidate) { c.CEFR.Min = "C2" }},
		{"text", "quality", func(c *candidate.Candidate) { c.Quality.Text = nil }},
		{"audio", "quality", func(c *candidate.Candidate) { c.Quality.Audio = nil }},
		{"book", "book_popularity", func(c *candidate.Candidate) { c.Popularity[0].Value = nil }},
		{"future", "book_popularity", func(c *candidate.Candidate) { c.Popularity[0].ObservedOn = "2025-01-03" }},
		{"mixed", "book_popularity", func(c *candidate.Candidate) { c.Popularity = append(c.Popularity, c.Popularity[0]) }},
		{"recording", "audio_popularity", func(c *candidate.Candidate) { c.Popularity[1].Value = nil }},
		{"archive", "audio_popularity", func(c *candidate.Candidate) { c.SourceIDs.InternetArchive = "" }},
		{"lifetime", "audio_popularity", func(c *candidate.Candidate) { c.Popularity[1].WindowDays = nil }},
		{"ambiguous", "audio_popularity", func(c *candidate.Candidate) { c.Popularity = append(c.Popularity, c.Popularity[1]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := scoringFixture(t)
			tc.edit(&c)
			got := Score(c, scoreTime)
			if got.Score != nil || got.Band != "" || (tc.missing == "" && len(got.Blocked) == 0) ||
				(tc.missing != "" && !slices.Contains(got.Missing, tc.missing)) {
				t.Fatalf("unexpected result %+v", got)
			}
		})
	}
}

func TestBand(t *testing.T) {
	for score, want := range map[int]string{
		-1: "", 0: "skip", 49: "skip", 50: "hold", 69: "hold", 70: "shortlist",
		84: "shortlist", 85: "priority_review", 100: "priority_review", 101: "",
	} {
		if got := Band(score); got != want {
			t.Errorf("Band(%d) = %q, want %q", score, got, want)
		}
	}
}
