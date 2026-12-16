package candidate

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// Catalog records a manual LingQ catalog comparison for the proposed edition.
type Catalog struct {
	Status    string   `json:"status"`
	CheckedOn string   `json:"checked_on"`
	Reviewer  string   `json:"reviewer"`
	Query     string   `json:"query"`
	Notes     string   `json:"notes"`
	Matches   []string `json:"matches,omitempty"`
}

// Asset identifies a specific version of a work or recording. The SHA-256
// covers the exact local file or the ordered digests of a multi-file recording.
type Asset struct {
	Kind       string     `json:"kind"`
	Path       string     `json:"path,omitempty"`
	Paths      []string   `json:"paths,omitempty"`
	SHA256     string     `json:"sha256,omitempty"`
	Exclusion  string     `json:"exclusion,omitempty"`
	Reviewer   string     `json:"reviewer,omitempty"`
	ReviewedOn string     `json:"reviewed_on,omitempty"`
	Evidence   []Evidence `json:"evidence,omitempty"`
}

// Evidence records a reviewer's decision for a particular asset fingerprint.
type Evidence struct {
	URL                      string   `json:"url"`
	Terms                    string   `json:"terms"`
	Territories              []string `json:"territories"`
	Reviewer                 string   `json:"reviewer"`
	ReviewedOn               string   `json:"reviewed_on"`
	ExpiresOn                string   `json:"expires_on,omitempty"`
	SHA256                   string   `json:"sha256"`
	CommercialRedistribution *bool    `json:"commercial_redistribution"`
	AttributionRequired      *bool    `json:"attribution_required"`
	Attribution              string   `json:"attribution,omitempty"`
}

// Policy records a human review of the platform terms for this distribution.
type Policy struct {
	URL         string   `json:"url"`
	Terms       string   `json:"terms"`
	Territories []string `json:"territories"`
	Reviewer    string   `json:"reviewer"`
	ReviewedOn  string   `json:"reviewed_on"`
	ExpiresOn   string   `json:"expires_on,omitempty"`
	Allowed     *bool    `json:"allowed"`
}

func validSHA256(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validKind(kind string) bool {
	switch kind {
	case "text", "edition", "translation", "audio", "cover":
		return true
	}
	return false
}

// IsAssetPath accepts only portable relative paths beside the metadata.
func IsAssetPath(path string) bool {
	if !fs.ValidPath(path) || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:\x00\n\r") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}

// Parsing permits gaps and conflicting reviews so the evaluator can explain
// them. Reject malformed references even when the candidate is incomplete.
func validateRights(c Candidate) error {
	dateOK := func(s string) bool {
		_, err := time.Parse(time.DateOnly, s)
		return s == "" || err == nil
	}
	switch c.Catalog.Status {
	case "", "unknown", "clear", "possible", "duplicate":
	default:
		return errors.New("invalid catalog status")
	}
	if !dateOK(c.Catalog.CheckedOn) {
		return errors.New("invalid catalog check date")
	}
	p := c.Policy
	if (p.URL != "" && !validURL(p.URL)) || !validTerritories(p.Territories) ||
		!dateOK(p.ReviewedOn) || !dateOK(p.ExpiresOn) {
		return errors.New("invalid platform policy fields")
	}
	for _, a := range c.Assets {
		if !validKind(a.Kind) || !dateOK(a.ReviewedOn) || (a.SHA256 != "" && !validSHA256(a.SHA256)) {
			return errors.New("invalid asset fields")
		}
		if a.Path != "" && !IsAssetPath(a.Path) {
			return errors.New("invalid asset path")
		}
		if len(a.Paths) != 0 {
			if a.Kind != "audio" || a.Path != "" || len(a.Paths) < 2 {
				return errors.New("paths requires multiple audio tracks and no single path")
			}
			seen := make(map[string]bool)
			for _, track := range a.Paths {
				if !IsAssetPath(track) || seen[track] {
					return errors.New("invalid or repeated audio path")
				}
				seen[track] = true
			}
		}
		for _, e := range a.Evidence {
			if (e.URL != "" && !validURL(e.URL)) || !validTerritories(e.Territories) ||
				!dateOK(e.ReviewedOn) || !dateOK(e.ExpiresOn) || (e.SHA256 != "" && !validSHA256(e.SHA256)) {
				return errors.New("invalid asset evidence fields")
			}
		}
	}
	return nil
}
