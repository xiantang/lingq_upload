//go:build e2e

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
)

func TestDiscoverCLI(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "discover")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build discover: %v\n%s", err, out)
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("discover %v: %v\n%s", args, err, out)
		}
		return out
	}
	decode := func(out []byte, expected int) []discovery.Entry {
		t.Helper()
		var rows []discovery.Entry
		if err := json.Unmarshal(out, &rows); err != nil || len(rows) != expected {
			t.Fatalf("got %d rows, want %d: %v", len(rows), expected, err)
		}
		return rows
	}

	var chart strings.Builder
	chart.WriteString("<h2>Top 100 EBooks last 7 days</h2><ol>")
	for i := 1; i < 100; i++ {
		fmt.Fprintf(&chart, `<li><a href="/ebooks/%d">Book %d by Example Author (%d)</a></li>`, i, i, 99-i)
	}
	chart.WriteString(`<li><a href="/ebooks/100">Unknown count</a></li></ol>
	<h2>Top 100 EBooks last 30 days</h2><ol>
	<li><a href="/ebooks/1">Book 1 by Example Author (251)</a></li></ol>`)
	page := filepath.Join(dir, "saved chart.html")
	if err := os.WriteFile(page, []byte(chart.String()), 0600); err != nil {
		t.Fatal(err)
	}
	const at = "2026-01-02T00:00:00Z"
	export := run("gutenberg", "-file", page, "-days", "7", "-offline", "-retrieved", at)
	for i, row := range decode(export, 100) {
		if row.Rank == nil || *row.Rank != i+1 || row.WindowDays == nil || *row.WindowDays != 7 ||
			row.EditionID != fmt.Sprintf("gutenberg:%d", i+1) {
			t.Fatalf("unexpected rank or identity at index %d", i)
		}
		if i == 99 {
			if row.Downloads != nil || row.Document.Author != "" {
				t.Fatal("invented missing count or author")
			}
		} else if row.Downloads == nil || *row.Downloads != int64(98-i) || row.Document.Author != "Example Author" {
			t.Fatalf("incorrect count or author at index %d", i)
		}
	}
	saved := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(saved, export, 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "private catalog.sqlite")
	for i := 0; i < 2; i++ {
		run("import", "-file", saved, "-db", db)
	}
	run("gutenberg", "-file", page, "-days", "30", "-offline", "-retrieved", at, "-db", db)
	current := decode(run("list", "-db", db, "-source", "gutenberg"), 100)
	if current[0].Downloads == nil || *current[0].Downloads != 251 || current[99].Downloads != nil {
		t.Fatal("list must prefer the longest window and retain missing data")
	}
	history := decode(run("history", "-db", db, "-id", "gutenberg:1"), 2)
	for i, days := range []int{30, 7} {
		if history[i].WindowDays == nil || *history[i].WindowDays != days || !history[i].RetrievedAt.Equal(current[0].RetrievedAt) {
			t.Fatal("replay failed to preserve both windows of one chart")
		}
	}
	doc, err := candidate.Parse(run("metadata", "-db", db, "-id", "gutenberg:1"))
	if err != nil || doc.Candidate == nil || doc.Candidate.Visibility != "private" ||
		len(doc.Candidate.Popularity) != 1 || doc.Candidate.Popularity[0].Value == nil ||
		*doc.Candidate.Popularity[0].Value != 251 {
		t.Fatalf("invalid or stale candidate metadata: %v", err)
	}

	// A later refresh of one work must not inflate the size of the catalog.
	book := current[0]
	book.RetrievedAt = book.RetrievedAt.Add(24 * time.Hour)
	book.Warnings = nil
	book.Document.Candidate.Edition.Language = "en"
	days, views := 30, int64(99)
	audio := discovery.Entry{
		Source: "librivox", SourceURL: "https://librivox.org/example/", RetrievedAt: book.RetrievedAt,
		WorkID: "librivox:2", RecordingID: "librivox:2",
		Document: candidate.Document{Title: book.Document.Title, Candidate: &candidate.Candidate{
			ID: "librivox:2", Version: 1, Visibility: "private", Work: book.Document.Candidate.Work,
			Recording:  &candidate.Recording{Title: book.Document.Title, Language: "en"},
			SourceIDs:  &candidate.SourceIDs{Gutenberg: "1", LibriVox: "2", InternetArchive: "example"},
			Popularity: []candidate.Observation{{Source: "internet_archive", Metric: "views", ObservedOn: "2026-01-03", WindowDays: &days, Value: &views}},
		}},
	}
	save := func(path string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(saved, []discovery.Entry{book, audio})
	run("import", "-file", saved, "-db", db)
	var matches []discovery.Match
	if err := json.Unmarshal(run("match", "-db", db), &matches); err != nil || len(matches) != 1 || matches[0].Review {
		t.Fatalf("expected one high confidence match: %v, %v", matches, err)
	}
	draft, err := candidate.Parse(run("pair", "-db", db, "-edition", book.EditionID, "-recording", audio.RecordingID))
	if err != nil || draft.Candidate == nil || draft.Candidate.Visibility != "private" || len(draft.Candidate.Assets) != 0 {
		t.Fatalf("expected private draft without permissions: %v", err)
	}
	var blocked ranking.Report
	before := run("rank", "-db", db)
	if err := json.Unmarshal(before, &blocked); err != nil || blocked.DistinctWorks != 100 ||
		blocked.EligibleWorks != 0 || len(blocked.Blocked) != 1 || len(blocked.Unmatched) != 99 || blocked.Blocked[0].Score != nil {
		t.Fatalf("expected 100 distinct works and one blocked pair: %v", err)
	}
	review, err := os.ReadFile("../../internal/candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	template, err := candidate.Parse(review)
	if err != nil {
		t.Fatal(err)
	}
	p, fixture := draft.Candidate, template.Candidate
	p.Assets, p.Policy, p.Territories = fixture.Assets, fixture.Policy, fixture.Territories
	p.Catalog, p.Quality, p.CEFR = fixture.Catalog, fixture.Quality, fixture.CEFR
	p.Popularity = nil // Measurement inputs must come from the private catalog.
	reviewFile := filepath.Join(dir, "review.json")
	save(reviewFile, draft)
	args := []string{"rank", "-db", db, "-review", reviewFile}
	out := run(args...)
	var ranked ranking.Report
	if err := json.Unmarshal(out, &ranked); err != nil || ranked.EligibleWorks != 1 || ranked.EligiblePairs != 1 ||
		len(ranked.Ranked) != 1 || ranked.Ranked[0].Score == nil || len(ranked.Ranked[0].Components) != 5 ||
		bytes.Contains(out, []byte(p.Catalog.Reviewer)) || !bytes.Equal(out, run(args...)) {
		t.Fatalf("expected a reproducible private ranking with one eligible pair: %v", err)
	}
	if !bytes.Equal(before, run("rank", "-db", db)) {
		t.Fatal("unexpected changes to stored history")
	}
	decode(run("history", "-db", db, "-id", "gutenberg:1"), 3)
}
