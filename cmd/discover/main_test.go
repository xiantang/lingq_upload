package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSavedChartCanBeEnrichedLater(t *testing.T) {
	dir := t.TempDir()
	db, file := filepath.Join(dir, "catalog.sqlite"), filepath.Join(dir, "chart.html")
	if err := os.WriteFile(file, []byte(`<h2>Top 100 EBooks last 7 days</h2><ol><li><a href="/ebooks/8">A Book (96)</a></li></ol>`), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://www.gutenberg.org/cache/epub/8/pg8.rdf" {
			t.Fatal("unexpected request")
		}
		const rdf = `<RDF><ebook about="ebooks/8"><title>Full Title</title><downloads>301</downloads></ebook></RDF>`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(rdf))}, nil
	})}
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	args := []string{"gutenberg", "-db", db, "-file", file, "-days", "7", "-retrieved", "2026-02-01T00:00:00Z"}
	for _, cmd := range [][]string{append(args, "-offline"), args} {
		if err := run(context.Background(), cmd, io.Discard, client, now); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"history", "-db", db, "-id", "gutenberg:8"}, &out, client, now); err != nil {
		t.Fatal(err)
	}
	var rows []discovery.Entry
	if json.Unmarshal(out.Bytes(), &rows) != nil || len(rows) != 2 || calls != 1 || rows[0].EnrichedAt == nil ||
		!rows[0].EnrichedAt.Equal(now) || rows[1].EnrichedAt != nil || !rows[0].RetrievedAt.Equal(rows[1].RetrievedAt) ||
		rows[0].Downloads == nil || *rows[0].Downloads != 96 || rows[0].Document.Title != "Full Title" {
		t.Fatal("lost the original or enriched chart")
	}
}

func TestDiscoverLibriVoxToReview(t *testing.T) {
	t.Setenv("APIKey", "Token synthetic")
	db := filepath.Join(t.TempDir(), "private.sqlite")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "librivox.org" || r.URL.Path != "/api/feed/audiobooks/" || r.URL.Query().Get("title") != "^Sample" ||
			r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Fatalf("unexpected catalog request %v", r.URL)
		}
		const body = `{"books":[{"id":"12","title":"Sample","language":"English","num_sections":1,
		"url_text_source":"https://www.gutenberg.org/ebooks/17",
		"sections":[{"section_number":"1","listen_url":"https://archive.org/download/test/01.mp3"}]}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	invoke := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := run(context.Background(), args, &out, client, now); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	raw := invoke("librivox", "-title", "Sample", "-db", db)
	list := invoke("list", "-source", "librivox", "-db", db)
	if !bytes.Equal(raw, list) {
		t.Fatal("database round trip changed discovery")
	}
	var entries []discovery.Entry
	if err := json.Unmarshal(list, &entries); err != nil || len(entries) != 1 {
		t.Fatal("missing reading")
	}
	if entries[0].TextURL != "https://www.gutenberg.org/ebooks/17" {
		t.Fatal("missing source text")
	}
	metadata := invoke("metadata", "-id", "librivox:12", "-db", db)
	d, err := candidate.Parse(metadata)
	if err != nil || d.Candidate == nil || d.Candidate.Visibility != "private" || candidate.Evaluate(*d.Candidate, now).Eligible {
		t.Fatalf("discovery should remain private and unverified: %v", err)
	}
	if calls != 1 {
		t.Fatalf("unexpected requests: %d", calls)
	}
}

func TestDiscoverRejectsInvalidInputBeforeNetworkOrWrites(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "invalid.sqlite")
	file := filepath.Join(dir, "input.json")
	if err := os.WriteFile(file, []byte(`[{"metadata":{"title":"x"},"metadata":{"title":"y"}}]`), 0600); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected network request")
		return nil, nil
	})}
	for _, args := range [][]string{
		{"gutenberg", "-limit", "101"}, {"gutenberg", "-limit", "0"}, {"gutenberg", "-offline"},
		{"gutenberg", "-days", "7"}, {"gutenberg", "-file", file}, {"gutenberg", "-file", file, "-days", "7", "-retrieved", "invalid"},
		{"librivox", "-title", " "}, {"librivox", "-title", "book", "-limit", "0"}, {"list", "-source", "unrecognized"},
		{"history"}, {"metadata"}, {"import", "-file", file}, {"import"},
	} {
		var out bytes.Buffer
		if err := run(context.Background(), append(args, "-db", db), &out, client, time.Now()); err == nil || out.Len() != 0 {
			t.Errorf("accepted %v", args)
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatal("invalid request created a database")
		}
	}
}
