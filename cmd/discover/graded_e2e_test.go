//go:build e2e

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
	"lingq_upload/internal/weekly"
)

func TestGradedDiscoveryToWeeklyCLI(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	build := exec.Command("go", "build", "-o", bin, ".", "../weekly")
	build.Env = append(os.Environ(), "GOPROXY=off", "APIKey=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build catalog commands: %v\n%s", err, out)
	}
	const db = "private catalog.sqlite"
	command := func(name string, args ...string) *exec.Cmd {
		cmd := exec.Command(filepath.Join(bin, name), append(args, "-db", db)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir,
			"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1"}
		return cmd
	}
	run := func(name string, args ...string) []byte {
		t.Helper()
		out, err := command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return out
	}
	save := func(name, data string, at time.Time) {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}

	// Same title, different editions. A graded reader must never enter the
	// Gutenberg ranking or turn the unpaired original into a matched book.
	const key = "englishereader:rain-at-sea"
	const catalog = `<urlset xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
		<url><loc>https://english-e-reader.net/book/rain-at-sea"</loc>
		<image:image><image:title>Book cover of Rain at Sea by Pat Lane</image:title>
		<image:loc>https://example.invalid/cover.jpg</image:loc></image:image></url></urlset>`
	at := time.Date(2024, 1, 5, 12, 0, 0, 0, time.UTC)
	save("chart.html", `<h2>Top 100 EBooks last 7 days</h2>
		<ol><li><a href="/ebooks/7">Rain at Sea by Pat Lane (16)</a></li></ol>`, at)
	run("discover", "gutenberg", "-file", "chart.html", "-days", "7", "-offline")
	save("reader.xml", catalog, at)
	for i := 0; i < 2; i++ {
		run("discover", "englishereader", "-file", "reader.xml")
	}
	next := at.AddDate(0, 0, 7)
	save("reader.xml", strings.Replace(catalog, "Pat Lane", "Pat Lee", 1), next)
	run("discover", "englishereader", "-file", "reader.xml")
	history := run("discover", "history", "-id", key)
	rows, err := discovery.ParseEntries(history)
	if err != nil || len(rows) != 2 || rows[0].Document.Author != "Pat Lee" ||
		rows[1].Document.Author != "Pat Lane" || rows[0].Document.Candidate.Visibility != "private" {
		t.Fatalf("unexpected graded history after replay and update: %v", err)
	}

	// A valid first entry followed by truncated XML must not partially commit.
	save("reader.xml", strings.TrimSuffix(catalog, "</urlset>"), next.Add(time.Hour))
	bad := command("discover", "englishereader", "-file", "reader.xml")
	if out, err := bad.CombinedOutput(); err == nil || !bytes.Contains(out, []byte("invalid English e-Reader sitemap")) {
		t.Fatalf("expected a sitemap parse failure: %v\n%s", err, out)
	}
	if !bytes.Equal(history, run("discover", "history", "-id", key)) {
		t.Fatal("invalid sitemap changed history")
	}
	var ranked ranking.Report
	if err := json.Unmarshal(run("discover", "rank"), &ranked); err != nil || ranked.DistinctWorks != 1 ||
		len(ranked.Unmatched) != 1 || ranked.Unmatched[0].ID != "gutenberg:7" || ranked.EligiblePairs != 0 {
		t.Fatalf("graded reader leaked into rankings: %v", err)
	}
	for _, tc := range []struct {
		until, change, author string
		unresolved            int
	}{
		{"2024-01-06T07:30:00+08:00", "new", "Pat Lane", 1},
		{"2024-01-13T07:30:00+08:00", "changed", "Pat Lee", 0},
	} {
		var week weekly.Report
		out := run("weekly", "-timezone", "Asia/Singapore", "-until", tc.until)
		if err := json.Unmarshal(out, &week); err != nil || len(week.Graded) != 1 ||
			len(week.Eligible) != 0 || len(week.Unresolved) != tc.unresolved || !week.Stale {
			t.Fatalf("unexpected weekly groups at %s: %v\n%s", tc.until, err, out)
		}
		item := week.Graded[0]
		if item.ID != key || item.Change != tc.change || item.Author != tc.author ||
			item.ReviewPath != "/discovery#source-"+key || item.URL != "https://english-e-reader.net/book/rain-at-sea" ||
			bytes.Contains(out, []byte("cover.jpg")) {
			t.Fatalf("unexpected weekly record at %s: %+v", tc.until, item)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		switch file.Name() {
		case "chart.html", "reader.xml", db, db + "-wal", db + "-shm":
		default:
			t.Errorf("unexpected file from metadata-only discovery: %s", file.Name())
		}
	}
}
