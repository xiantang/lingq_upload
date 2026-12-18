// Package discovery collects public bibliographic data for private review.
package discovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

// ParseEntries imports the JSON array emitted by discover. Validate each
// original metadata object before re-encoding can hide duplicate review keys.
func ParseEntries(data []byte) ([]Entry, error) {
	var rows []json.RawMessage
	if json.Unmarshal(data, &rows) != nil || len(rows) == 0 {
		return nil, errors.New("expected a nonempty discovery array")
	}
	entries := make([]Entry, len(rows))
	for i, raw := range rows {
		// encoding/json accepts duplicate and case-folded keys. Reject those
		// before a second "metadata" could replace a reviewed document.
		doc, err := parseDocument(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid discovery metadata in record %d", i+1)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var row struct {
			Entry
			Metadata json.RawMessage `json:"metadata"`
		}
		if decoder.Decode(&row) != nil {
			return nil, fmt.Errorf("invalid discovery record %d", i+1)
		}
		row.Document = doc
		entries[i] = row.Entry
	}
	return entries, nil
}

func parseDocument(raw json.RawMessage) (candidate.Document, error) {
	in := json.NewDecoder(bytes.NewReader(raw))
	token, err := in.Token()
	if err != nil || token != json.Delim('{') {
		return candidate.Document{}, errors.New("expected a discovery object")
	}
	seen := make(map[string]bool)
	var metadata json.RawMessage
	for in.More() {
		key, err := in.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] || !entryKey.MatchString(name) {
			return candidate.Document{}, errors.New("ambiguous discovery field")
		}
		seen[name] = true
		var value json.RawMessage
		if err := in.Decode(&value); err != nil {
			return candidate.Document{}, err
		}
		if name == "metadata" {
			metadata = value
		}
	}
	return candidate.Parse(metadata)
}

// Entry describes one source observation. IDs are stable, provider-prefixed
// identifiers. WorkID may be shared across distinct recordings of one work.
type Entry struct {
	Source             string             `json:"source"`
	SourceURL          string             `json:"source_url"`
	TextURL            string             `json:"text_url,omitempty"`
	RetrievedAt        time.Time          `json:"retrieved_at"`
	CatalogRetrievedAt *time.Time         `json:"catalog_retrieved_at,omitempty"`
	EnrichedAt         *time.Time         `json:"enriched_at,omitempty"`
	WorkID             string             `json:"work_id"`
	EditionID          string             `json:"edition_id,omitempty"`
	RecordingID        string             `json:"recording_id,omitempty"`
	Rank               *int               `json:"rank,omitempty"`
	WindowDays         *int               `json:"window_days,omitempty"`
	Downloads          *int64             `json:"downloads,omitempty"`
	ExpectedSections   *int               `json:"expected_sections,omitempty"`
	Warnings           []string           `json:"warnings,omitempty"`
	Storybook          *StorybookMetadata `json:"storybook,omitempty"`
	Document           candidate.Document `json:"metadata"`
}

var sourceKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
var entryKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Validate checks a complete observation envelope. Descriptive fields and
// evidence may be incomplete. Eligibility stays a separate review decision.
func (e Entry) Validate() error {
	if e.Source != "gutenberg" && e.Source != "librivox" && !IsGradedSource(e.Source) {
		return errors.New("unsupported discovery source")
	}
	if e.RetrievedAt.IsZero() || e.WorkID == "" || (e.EditionID == "" && e.RecordingID == "") {
		return errors.New("discovery requires a retrieval time, work and edition or recording")
	}
	for _, id := range []string{e.WorkID, e.EditionID, e.RecordingID} {
		if id != "" && (!sourceKey.MatchString(id) || strings.Contains(id, "..")) {
			return errors.New("invalid discovery identifier")
		}
	}
	if !sourceLink(e.SourceURL) || (e.TextURL != "" && !sourceLink(e.TextURL)) {
		return errors.New("invalid discovery source link")
	}
	if (e.Rank != nil && *e.Rank < 1) || (e.WindowDays != nil && *e.WindowDays < 1) ||
		(e.Downloads != nil && *e.Downloads < 0) || (e.ExpectedSections != nil && *e.ExpectedSections < 0) {
		return errors.New("invalid discovery count or measurement window")
	}
	if e.Document.Candidate == nil {
		return errors.New("discovery requires candidate metadata")
	}
	if e.Source == "storybookscanada" {
		if err := e.validateStorybook(); err != nil {
			return err
		}
	} else if e.Storybook != nil {
		return errors.New("storybook metadata requires Storybooks Canada source")
	}
	if e.Source == "englishereader" {
		c := e.Document.Candidate
		if !IsEnglishEReaderBookURL(e.SourceURL) || e.Document.SourceURL != e.SourceURL ||
			e.Document.LegacyURL != "" || e.TextURL != "" || c.ID != readerID(e.SourceURL) ||
			e.WorkID != c.ID || e.EditionID != c.ID || e.RecordingID != "" {
			return errors.New("invalid English e-Reader discovery identity or link")
		}
		if c.Visibility != "private" || c.Recording != nil || len(c.Assets) != 0 || c.Policy.Allowed != nil ||
			(c.Edition != nil && (c.Edition.EPUBURL != "" || c.Edition.TXTURL != "")) ||
			e.Rank != nil || e.Downloads != nil || e.WindowDays != nil || len(c.Popularity) != 0 {
			return errors.New("English e-Reader discovery accepts private catalog metadata only")
		}
	}
	if e.EnrichedAt != nil && (e.EnrichedAt.Before(e.RetrievedAt) || e.Source != "gutenberg" || e.WindowDays == nil) {
		return errors.New("invalid saved chart enrichment time")
	}
	if t := e.CatalogRetrievedAt; t != nil && (e.Source != "librivox" || t.IsZero() || t.After(e.RetrievedAt)) {
		return errors.New("invalid recording catalog retrieval time")
	}
	if e.Source == "gutenberg" {
		for _, m := range e.Document.Candidate.Popularity {
			if m.Source == "gutenberg" && m.Metric == "downloads" &&
				(!sameCount(e.WindowDays, m.WindowDays) || !sameCount(e.Downloads, m.Value)) {
				return errors.New("Gutenberg download measurements disagree")
			}
		}
	}
	data, err := json.Marshal(e.Document)
	if err != nil {
		return errors.New("invalid discovery metadata")
	}
	_, err = candidate.Parse(data)
	return err
}

func sameCount[T int | int64](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

func sourceLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		u.User != nil || strings.ContainsAny(raw, " #\\") || u.ForceQuery || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	return u.RawQuery == "" || raw == "https://www.gutenberg.org/ebooks/search.opds/?sort_order=downloads"
}

// CatalogTime returns the provider catalog retrieval time. An Archive refresh
// updates recording popularity without refreshing the LibriVox catalog.
func (e Entry) CatalogTime() time.Time {
	if e.Source == "librivox" && e.CatalogRetrievedAt != nil {
		return *e.CatalogRetrievedAt
	}
	return e.RetrievedAt
}
