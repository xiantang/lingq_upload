package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/discovery"
)

func TestDiscoverStorybooksCanadaStorage(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "catalog.sqlite")
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		body := `<a href="/stories/en/0006/">Story</a>`
		if strings.HasSuffix(r.URL.Path, "/0006/") {
			body = `<h1>Story</h1><h5>Written by: Author</h5><h5>Language: English</h5><h5>Level: Level 3</h5>
<source src="/audio/en/0006/en-0006_story.mp3"><a rel="license" href="https://creativecommons.org/licenses/by/4.0/">License</a>`
		} else if r.URL.String() != "https://storybookscanada.ca/stories/en/" {
			t.Fatalf("unexpected fetch %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	now := time.Now().UTC()
	invoke := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := run(context.Background(), args, &out, client, now); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	// Preview does not require a database. Import uses the same validated snapshot.
	preview := invoke("storybookscanada", "-limit", "1")
	file := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(file, preview, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		invoke("import", "-file", file, "-db", db)
	}
	rows, err := discovery.ParseEntries(invoke("list", "-source", "storybookscanada", "-db", db))
	if err != nil || len(rows) != 1 || rows[0].Storybook.LicenseLabel() != "CC BY 4.0" {
		t.Fatalf("round trip: %v", err)
	}
	history, err := discovery.ParseEntries(invoke("history", "-id", rows[0].Document.Candidate.ID, "-db", db))
	if err != nil || len(history) != 1 {
		t.Fatal("replay duplicated the observation")
	}
	if bytes.Contains(invoke("rank", "-db", db), []byte("storybookscanada:")) {
		t.Fatal("graded stories leaked into audiobook ranking")
	}
}
