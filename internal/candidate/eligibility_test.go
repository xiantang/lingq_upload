package candidate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

var eligibilityDay = time.Date(2026, 7, 1, 15, 59, 59, 0, time.UTC)

func TestTranslationExclusionRequiresConsistentLanguages(t *testing.T) {
	for _, tc := range []struct {
		name      string
		work      *Work
		edition   *Edition
		recording *Recording
		eligible  bool
	}{
		{"regional variants", &Work{Language: "en"}, &Edition{Language: "en-US"}, &Recording{Language: "en-GB"}, true},
		{"one known language", nil, &Edition{}, &Recording{Language: "fr"}, true},
		{"translated edition", &Work{Language: "en"}, &Edition{Language: "fr"}, nil, false},
		{"translated recording", &Work{Language: "en"}, &Edition{Language: "en-US"}, &Recording{Language: "fr"}, false},
		{"missing edition", &Work{Language: "en"}, nil, &Recording{Language: "fr-CA"}, false},
		{"missing work", nil, &Edition{Language: "fr"}, &Recording{Language: "en"}, false},
		{"unknown work language", &Work{}, &Edition{Language: "fr"}, &Recording{Language: "en"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := eligibleFixture()
			c.Work, c.Edition, c.Recording = tc.work, tc.edition, tc.recording
			if d := Evaluate(c, eligibilityDay); !d.Eligible {
				t.Fatalf("translation evidence present: %+v", d)
			}
			c.Assets[2] = Asset{Kind: "translation", Exclusion: "Original edition", Reviewer: "Editor", ReviewedOn: "2026-01-01"}
			if d := Evaluate(c, eligibilityDay); d.Eligible != tc.eligible {
				t.Fatalf("unexpected decision for translation exclusion: %+v", d)
			}
		})
	}
}

func eligibleFixture() Candidate {
	yes, no := true, false
	c := Candidate{
		Version: 1, ID: "sample-1", Territories: []string{"SG", "US"},
		Policy: Policy{
			URL: "https://example.org/platform", Terms: "Sharing reviewed",
			Territories: []string{"US", "SG"}, Allowed: &yes,
			Reviewer: "Reviewer", ReviewedOn: "2026-06-30",
		},
	}
	for i, kind := range []string{"text", "edition", "translation", "audio", "cover"} {
		hash := strings.Repeat("abcde"[i:i+1], 64)
		e := Evidence{
			URL: "https://example.org/" + kind, Terms: "Commercial redistribution permitted",
			Territories: []string{"US", "SG"}, CommercialRedistribution: &yes,
			Reviewer: "Reviewer", ReviewedOn: "2026-07-01", SHA256: hash, AttributionRequired: &no,
		}
		if kind != "translation" {
			e.AttributionRequired, e.Attribution = &yes, "Credit for "+kind
		}
		c.Assets = append(c.Assets, Asset{Kind: kind, SHA256: hash, Evidence: []Evidence{e}})
	}
	return c
}

func TestEligibilityTerritoriesAndCredits(t *testing.T) {
	c := eligibleFixture()
	c.Assets[1].Evidence[0].Attribution = "Credit for text"
	c.Assets[2].Evidence[0].Attribution = "Optional translator credit"
	slices.Reverse(c.Assets)
	want := []string{"Credit for text", "Optional translator credit", "Credit for audio", "Credit for cover"}
	for _, target := range [][]string{{"SG", "US"}, {"SG"}} {
		c.Territories = target
		d := Evaluate(c, eligibilityDay)
		if !d.Eligible || len(d.Reasons) != 0 || !slices.Equal(d.Attribution, want) {
			t.Fatalf("target %v: %+v", target, d)
		}
	}
	if c.Assets[0].Kind != "cover" || c.Policy.Territories[0] != "US" {
		t.Fatal("evaluation reordered candidate input")
	}
	c.Territories = []string{"SG", "US", "AU"}
	d := Evaluate(c, eligibilityDay)
	if d.Eligible || len(d.Attribution) > 0 || !strings.Contains(strings.Join(d.Reasons, " "), "territories") {
		t.Fatalf("granted a new territory: %+v", d)
	}
}

func TestEligibilityEvidenceBlocks(t *testing.T) {
	no := false
	for name, change := range map[string]func(*Evidence){
		"missing terms":         func(e *Evidence) { e.Terms = "  " },
		"missing URL":           func(e *Evidence) { e.URL = "" },
		"signed URL":            func(e *Evidence) { e.URL = "https://example.org/?token=secret-marker" },
		"local file":            func(e *Evidence) { e.URL = "file:///secret-marker" },
		"missing reviewer":      func(e *Evidence) { e.Reviewer = "" },
		"missing date":          func(e *Evidence) { e.ReviewedOn = "" },
		"impossible date":       func(e *Evidence) { e.ReviewedOn = "2026-02-29" },
		"future review":         func(e *Evidence) { e.ReviewedOn = "2026-07-02" },
		"expired":               func(e *Evidence) { e.ExpiresOn = "2026-06-30" },
		"unknown permission":    func(e *Evidence) { e.CommercialRedistribution = nil },
		"commercial use denied": func(e *Evidence) { e.CommercialRedistribution = &no },
		"unknown attribution":   func(e *Evidence) { e.AttributionRequired = nil },
		"missing credit":        func(e *Evidence) { e.Attribution = "  " },
		"US only":               func(e *Evidence) { e.Territories = []string{"US"} },
		"duplicate territories": func(e *Evidence) { e.Territories = []string{"US", "SG", "US"} },
		"missing digest":        func(e *Evidence) { e.SHA256 = "" },
		"changed digest":        func(e *Evidence) { e.SHA256 = strings.Repeat("f", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			c := eligibleFixture()
			change(&c.Assets[3].Evidence[0])
			d := Evaluate(c, eligibilityDay)
			reasons := strings.Join(d.Reasons, " ")
			if d.Eligible || !strings.Contains(reasons, "audio") || strings.Contains(reasons, "secret-marker") ||
				slices.Contains(d.Attribution, "Credit for audio") || !slices.Contains(d.Attribution, "Credit for cover") {
				t.Fatalf("unexpected decision: %+v", d)
			}
		})
	}
}

func TestEligibilityMissingAndConflicting(t *testing.T) {
	no := false
	for name, change := range map[string]func(*Candidate){
		"version":               func(c *Candidate) { c.Version++ },
		"empty ID":              func(c *Candidate) { c.ID = "" },
		"invalid ID":            func(c *Candidate) { c.ID = "../../file" },
		"no target":             func(c *Candidate) { c.Territories = nil },
		"duplicate target":      func(c *Candidate) { c.Territories = []string{"US", "US"} },
		"invalid target":        func(c *Candidate) { c.Territories = []string{"*"} },
		"missing cover":         func(c *Candidate) { c.Assets = c.Assets[:4] },
		"unknown asset":         func(c *Candidate) { c.Assets = append(c.Assets, Asset{Kind: "other"}) },
		"two editions":          func(c *Candidate) { c.Assets = append(c.Assets, c.Assets[1]) },
		"missing text evidence": func(c *Candidate) { c.Assets[0].Evidence = nil },
		"invalid asset digest": func(c *Candidate) {
			c.Assets[0].SHA256, c.Assets[0].Evidence[0].SHA256 = "not-a-hash", "not-a-hash"
		},
		"replaced cover":        func(c *Candidate) { c.Assets[4].SHA256 = strings.Repeat("f", 64) },
		"missing policy":        func(c *Candidate) { c.Policy = Policy{} },
		"policy denied":         func(c *Candidate) { c.Policy.Allowed = &no },
		"policy unknown":        func(c *Candidate) { c.Policy.Allowed = nil },
		"policy US only":        func(c *Candidate) { c.Policy.Territories = []string{"US"} },
		"expired policy":        func(c *Candidate) { c.Policy.ExpiresOn = "2026-06-30" },
		"invalid policy expiry": func(c *Candidate) { c.Policy.ExpiresOn = "never" },
		"conflicting permission": func(c *Candidate) {
			e := c.Assets[2].Evidence[0]
			e.CommercialRedistribution = &no
			c.Assets[2].Evidence = append(c.Assets[2].Evidence, e)
		},
		"conflicting credit": func(c *Candidate) {
			e := c.Assets[0].Evidence[0]
			e.AttributionRequired = &no
			c.Assets[0].Evidence = append(c.Assets[0].Evidence, e)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := eligibleFixture()
			change(&c)
			if d := Evaluate(c, eligibilityDay); d.Eligible || len(d.Reasons) == 0 {
				t.Fatalf("unexpected eligibility: %+v", d)
			}
		})
	}
}

func TestEligibilityExclusionsAndCalendar(t *testing.T) {
	c := eligibleFixture()
	for _, i := range []int{2, 4} {
		c.Assets[i] = Asset{Kind: c.Assets[i].Kind, Exclusion: "Unused in this edition", Reviewer: "Reviewer", ReviewedOn: "2026-07-01"}
	}
	c.Assets[0].Evidence[0].ExpiresOn = "2026-07-01"
	c.Policy.ExpiresOn = "2026-07-01"
	if d := Evaluate(c, eligibilityDay); !d.Eligible {
		t.Fatalf("valid exemptions and final day: %+v", d)
	}
	if d := Evaluate(c, eligibilityDay.Add(time.Second)); d.Eligible || len(d.Reasons) != 2 {
		t.Fatalf("SGT midnight: %+v", d)
	}
	for _, change := range []func(*Asset){
		func(a *Asset) { a.Exclusion = " " },
		func(a *Asset) { a.Reviewer = "" },
		func(a *Asset) { a.ReviewedOn = "" },
		func(a *Asset) { a.Path = "cover.png" },
		func(a *Asset) { a.Paths = []string{"cover.png"} },
		func(a *Asset) { a.SHA256 = strings.Repeat("a", 64) },
		func(a *Asset) { a.Evidence = []Evidence{{}} },
	} {
		cover := c.Assets[4]
		change(&c.Assets[4])
		if d := Evaluate(c, eligibilityDay); d.Eligible {
			t.Errorf("invalid exemption passed: %+v", c.Assets[4])
		}
		c.Assets[4] = cover
	}
	for _, index := range []int{0, 1, 3} {
		a := c.Assets[index]
		c.Assets[index] = c.Assets[2]
		c.Assets[index].Kind = a.Kind
		if d := Evaluate(c, eligibilityDay); d.Eligible {
			t.Errorf("mandatory asset %s exempted", a.Kind)
		}
		c.Assets[index] = a
	}
}

func TestDecisionJSON(t *testing.T) {
	d := Evaluate(Candidate{}, time.Time{})
	raw, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(raw), `"eligible":false,"reasons":[`) ||
		!strings.Contains(string(raw), `"attribution":[]`) {
		t.Fatalf("malformed decision: %s %v", raw, err)
	}
}
