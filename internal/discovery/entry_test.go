package discovery

import (
	"strings"
	"testing"
	"time"
)

func TestImportProtectsReviewedMetadata(t *testing.T) {
	const obj = `{"source":"gutenberg","source_url":"https://example.org/books","retrieved_at":"2026-02-01T00:00:00Z",
		"work_id":"book:11","edition_id":"edition:11","window_days":7,"downloads":0,
		"metadata":{"title":"Sample","candidate":{"version":1,"id":"book:11","visibility":"private",
			"popularity":[{"source":"gutenberg","metric":"downloads","observed_on":"2026-02-01","window_days":7,"value":0}]}}}`
	for _, altered := range []string{
		strings.Replace(obj, `"source":`, `"ſource":"librivox","source":`, 1),
		strings.Replace(obj, `"metadata":`, `"metadata":{},"metadata":`, 1),
		strings.Replace(obj, `"title":`, `"title":"hidden","title":`, 1),
		strings.Replace(obj, `"work_id":`, `"api_key":"private-test-label","work_id":`, 1),
	} {
		if _, err := ParseEntries([]byte("[" + altered + "]")); err == nil || strings.Contains(err.Error(), "private-test-label") {
			t.Fatal("ambiguous or unknown field accepted or echoed")
		}
	}
	entries, err := ParseEntries([]byte("[" + obj + "]"))
	if err != nil || len(entries) != 1 || entries[0].Validate() != nil {
		t.Fatalf("good entry rejected: %v", err)
	}
	e := entries[0]
	earlier := e.RetrievedAt.Add(-time.Hour)
	e.EnrichedAt = &earlier
	if e.Validate() == nil {
		t.Fatal("enrichment predates chart")
	}
	e.EnrichedAt = nil
	e.Downloads = nil
	if e.Validate() == nil {
		t.Fatal("missing value accepted as zero")
	}
	e = entries[0]
	longer := 30
	e.WindowDays = &longer
	if e.Validate() == nil {
		t.Fatal("mismatched chart windows")
	}
}
