//go:build e2e

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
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
}
