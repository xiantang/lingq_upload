package candidate

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Decision reports the results of the local evidence checks. Eligibility
// does not authorize publication. No files, URLs or external APIs are read.
type Decision struct {
	Eligible    bool     `json:"eligible"`
	Reasons     []string `json:"reasons"`
	Attribution []string `json:"attribution"`
}

// Evaluate checks every declared permission against the candidate's target
// territories and asset fingerprints as of the Singapore calendar day.
func Evaluate(c Candidate, now time.Time) Decision {
	d := Decision{Reasons: []string{}, Attribution: []string{}}
	today := now.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
	if now.IsZero() {
		d.Reasons = append(d.Reasons, "Missing evaluation time")
	}
	if c.Version != 1 {
		d.Reasons = append(d.Reasons, "Unsupported candidate version")
	}
	if !validID(c.ID) {
		d.Reasons = append(d.Reasons, "Missing or invalid candidate ID")
	}
	if len(c.Territories) == 0 || !validTerritories(c.Territories) {
		d.Reasons = append(d.Reasons, "Missing or invalid target territories")
	}

	// Require explicit coverage even for unused assets. Never select a
	// favorable record from conflicting descriptions of the same asset.
	assets := make(map[string][]Asset)
	for _, a := range c.Assets {
		if !validKind(a.Kind) {
			d.Reasons = append(d.Reasons, "Unknown asset kind")
			continue
		}
		assets[a.Kind] = append(assets[a.Kind], a)
	}
	for _, kind := range []string{"text", "edition", "translation", "audio", "cover"} {
		switch len(assets[kind]) {
		case 0:
			d.Reasons = append(d.Reasons, kind+" missing")
		case 1:
			a := assets[kind][0]
			if kind == "translation" && a.Exclusion != "" && conflictingLanguages(c) {
				d.Reasons = append(d.Reasons, "translation exclusion conflicts with the declared languages")
			}
			d.checkAsset(a, c.Territories, today)
		default:
			d.Reasons = append(d.Reasons, kind+" has conflicting asset records")
		}
	}

	p := c.Policy
	d.checkReview("LingQ policy", p.Reviewer, p.ReviewedOn, today)
	d.checkTerms("LingQ policy", p.URL, p.Terms, p.ExpiresOn, p.Territories, c.Territories, today)
	if p.Allowed == nil || !*p.Allowed {
		d.Reasons = append(d.Reasons, "LingQ policy permission is missing or denied")
	}
	d.Eligible = len(d.Reasons) == 0
	return d
}

func conflictingLanguages(c Candidate) bool {
	var languages [3]string
	if c.Work != nil {
		languages[0] = c.Work.Language
	}
	if c.Edition != nil {
		languages[1] = c.Edition.Language
	}
	if c.Recording != nil {
		languages[2] = c.Recording.Language
	}
	var known string
	for _, language := range languages {
		base, _, _ := strings.Cut(language, "-")
		if base == "" {
			continue
		}
		if known != "" && base != known {
			return true
		}
		known = base
	}
	return false
}

func (d *Decision) checkAsset(a Asset, target []string, today string) {
	if a.Exclusion != "" {
		if (a.Kind != "translation" && a.Kind != "cover") || strings.TrimSpace(a.Exclusion) == "" {
			d.Reasons = append(d.Reasons, a.Kind+" has no valid exemption")
		}
		if a.Path != "" || len(a.Paths) > 0 || a.SHA256 != "" || len(a.Evidence) > 0 {
			d.Reasons = append(d.Reasons, a.Kind+" exclusion conflicts with a supplied asset")
		}
		d.checkReview(a.Kind+" exclusion", a.Reviewer, a.ReviewedOn, today)
		return
	}

	before := len(d.Reasons)
	if !validSHA256(a.SHA256) {
		d.Reasons = append(d.Reasons, a.Kind+" needs an asset fingerprint")
	}
	if len(a.Evidence) == 0 {
		d.Reasons = append(d.Reasons, a.Kind+" needs redistribution evidence")
	}
	var required *bool
	for i, e := range a.Evidence {
		label := fmt.Sprintf("%s evidence %d", a.Kind, i+1)
		d.checkReview(label, e.Reviewer, e.ReviewedOn, today)
		d.checkTerms(label, e.URL, e.Terms, e.ExpiresOn, e.Territories, target, today)
		if e.SHA256 != a.SHA256 || !validSHA256(e.SHA256) {
			d.Reasons = append(d.Reasons, label+" does not match the asset fingerprint")
		}
		if e.CommercialRedistribution == nil || !*e.CommercialRedistribution {
			d.Reasons = append(d.Reasons, label+" lacks permission for commercial redistribution")
		}
		switch {
		case e.AttributionRequired == nil:
			d.Reasons = append(d.Reasons, label+" needs an attribution decision")
		case required != nil && *required != *e.AttributionRequired:
			d.Reasons = append(d.Reasons, label+" conflicts with other attribution requirements")
		case *e.AttributionRequired && strings.TrimSpace(e.Attribution) == "":
			d.Reasons = append(d.Reasons, label+" requires a credit line")
		}
		if e.AttributionRequired != nil {
			required = e.AttributionRequired
		}
	}
	if len(d.Reasons) == before {
		for _, e := range a.Evidence {
			if strings.TrimSpace(e.Attribution) != "" && !slices.Contains(d.Attribution, e.Attribution) {
				d.Attribution = append(d.Attribution, e.Attribution)
			}
		}
	}
}

func (d *Decision) checkReview(label, reviewer, reviewed, today string) {
	if strings.TrimSpace(reviewer) == "" {
		d.Reasons = append(d.Reasons, label+" needs a reviewer")
	}
	if date, err := time.Parse(time.DateOnly, reviewed); err != nil || date.Year() == 0 || reviewed > today {
		d.Reasons = append(d.Reasons, label+" needs a valid review date on or before today")
	}
}

func (d *Decision) checkTerms(label, url, terms, expires string, scope, target []string, today string) {
	if !validURL(url) {
		d.Reasons = append(d.Reasons, label+" needs a valid evidence URL")
	}
	if strings.TrimSpace(terms) == "" {
		d.Reasons = append(d.Reasons, label+" needs documented terms")
	}
	if !validTerritories(scope) || !coversTerritories(scope, target) {
		d.Reasons = append(d.Reasons, label+" must cover all target territories")
	}
	if expires != "" {
		if _, err := time.Parse(time.DateOnly, expires); err != nil || expires < today {
			d.Reasons = append(d.Reasons, label+" has expired or has an invalid expiry date")
		}
	}
}

func coversTerritories(scope, target []string) bool {
	if len(target) == 0 || !validTerritories(target) {
		return false
	}
	for _, t := range target {
		if !slices.Contains(scope, t) {
			return false
		}
	}
	return true
}
