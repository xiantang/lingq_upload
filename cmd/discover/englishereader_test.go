package main

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lingq_upload/internal/discovery"
)

func TestDiscoverEnglishEReaderOffline(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "private.sqlite")
	save := func(name, data string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	chart := save("chart.html", `<h2>Top 100 EBooks last 7 days</h2>
		<ol><li><a href="/ebooks/7">Plain Story (16)</a></li></ol>`)
	sitemap := save("reader.xml", `<urlset xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
		<url><loc>https://english-e-reader.net/book/rain-at-sea"</loc>
			<image:image><image:title>Book cover of Rain at Sea by Pat Lane</image:title></image:image></url>
		<url><loc>https://english-e-reader.net/book/dry-land"</loc>
			<image:image><image:title>Book cover of Dry Land by Pat Lane</image:title></image:image></url>
	</urlset>`)
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected network request")
		return nil, nil
	})}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	invoke := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := run(context.Background(), append(args, "-db", db), &out, client, now); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	invoke("gutenberg", "-file", chart, "-offline", "-days", "7")
	before := invoke("rank")
	saved := invoke("englishereader", "-file", sitemap, "-limit", "1")
	list := invoke("list", "-source", "englishereader")
	info, err := os.Stat(sitemap)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := discovery.ParseEntries(list)
	if err != nil || len(rows) != 1 || rows[0].EditionID != "englishereader:rain-at-sea" ||
		rows[0].Document.Author != "Pat Lane" || !rows[0].RetrievedAt.Equal(info.ModTime()) || !bytes.Equal(saved, list) {
		t.Fatalf("saved catalog did not round trip through the filtered list: %v", err)
	}
	if !bytes.Contains(before, []byte("gutenberg:7")) || !bytes.Equal(before, invoke("rank")) {
		t.Fatal("graded books affected audiobook discovery")
	}
}
