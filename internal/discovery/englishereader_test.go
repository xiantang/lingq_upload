package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

const readerFixture = `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"
        xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
  <url><loc>https://english-e-reader.net/faq</loc></url>
  <url><loc>https://english-e-reader.net/book/walk--by-sea"</loc>
    <image:image>
      <image:title>Book cover of A Walk by Sea by Lane &amp; Reed</image:title>
      <image:loc>https://example.invalid/private-cover</image:loc>
    </image:image>
  </url>
  <url><loc>https://english-e-reader.net/book/walk--by-sea</loc>
    <image:image><image:title>Book cover of Duplicate by Other</image:title></image:image>
  </url>
  <url><loc>https://english-e-reader.net/book/rain</loc>
    <image:image><image:title>Book cover of Rain by Pat Lane</image:title></image:image>
  </url>
</urlset>`

func TestEnglishEReaderPrivateMetadata(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.FixedZone("SGT", 8*3600))
	calls := 0
	status := http.StatusOK
	client := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.String() != "https://english-e-reader.net/sitemap.xml" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected network access")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(readerFixture))}, nil
	})}
	rows, err := EnglishEReader(ctx, client, nil, 2, at)
	if err != nil || len(rows) != 2 || calls != 1 {
		t.Fatalf("expected two distinct titles in one request: %v", err)
	}
	first := rows[0].Document
	if first.Title != "A Walk by Sea" || first.Author != "Lane & Reed" || rows[1].Document.Title != "Rain" {
		t.Fatal("wrong byline, order or deduplication")
	}
	for i, slug := range []string{"walk--by-sea", "rain"} {
		e := rows[i]
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
		c, id := e.Document.Candidate, "englishereader:"+slug
		if e.Source != "englishereader" || e.SourceURL != readerBooks+slug || e.Document.SourceURL != e.SourceURL ||
			e.WorkID != id || e.EditionID != id || c.ID != id || e.RetrievedAt != at.UTC() ||
			c.Edition.Language != "en" || c.Work.Authors[0] != e.Document.Author ||
			c.Visibility != "private" || c.CEFR != nil || candidate.Evaluate(*c, at).Eligible {
			t.Fatal("unexpected English e-Reader identity, metadata or rights")
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(raw), "private-cover") {
		t.Fatal("unexpected cover metadata")
	}
	saved, err := EnglishEReader(ctx, client, []byte(readerFixture), 1, at)
	if err != nil || len(saved) != 1 || saved[0].EditionID != rows[0].EditionID || calls != 1 {
		t.Fatal("saved input should preserve order and require no requests")
	}
	status = http.StatusTooManyRequests
	if _, err := EnglishEReader(ctx, client, nil, 1, at); err == nil || calls != 2 {
		t.Fatal("failed request accepted or retried")
	}
}

func TestEnglishEReaderStrictLinks(t *testing.T) {
	for _, link := range []string{
		"http://english-e-reader.net/book/sea", "https://english-e-reader.net.evil.invalid/book/sea",
		"https://user@english-e-reader.net/book/sea", "https://english-e-reader.net:443/book/sea",
		"https://english-e-reader.net/download", "/book/sea", readerBooks + "../sea", readerBooks + "sea/",
		readerBooks + "%2Fsea", readerBooks + "sea?token=test", readerBooks + "sea#top", readerBooks + `sea"`,
	} {
		if IsEnglishEReaderBookURL(link) {
			t.Errorf("accepted noncanonical link %q", link)
		}
	}
	long := readerBooks + strings.Repeat("sea", 50)
	if !IsEnglishEReaderBookURL(long) || !sourceKey.MatchString(readerID(long)) || readerID(long) == readerID(long+"s") {
		t.Fatal("long slugs require distinct bounded identities")
	}
	for _, alter := range []func(*Entry){
		func(e *Entry) { e.SourceURL = readerBooks + "other" },
		func(e *Entry) { e.Document.SourceURL += "?private" },
		func(e *Entry) { e.Document.Candidate.ID = "gutenberg:9" },
		func(e *Entry) { e.WorkID = "englishereader:other" },
		func(e *Entry) { e.TextURL = "https://example.invalid/text" },
		func(e *Entry) { e.Document.Candidate.Edition.EPUBURL = "https://example.invalid/book" },
		func(e *Entry) { e.Document.Candidate.Visibility = "shared" },
		func(e *Entry) { e.Document.Candidate.Policy.Allowed = new(bool) },
		func(e *Entry) { n := 1; e.Rank = &n },
	} {
		rows, err := EnglishEReader(context.Background(), nil, []byte(readerFixture), 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		alter(&rows[0])
		if rows[0].Validate() == nil {
			t.Fatal("invalid catalog import accepted")
		}
	}
}

func TestEnglishEReaderInvalidSitemaps(t *testing.T) {
	ctx := context.Background()
	for _, input := range []string{
		"", "<html/>", "<urlset>", "<urlset/>", readerFixture + "<urlset/>",
		strings.ReplaceAll(readerFixture, readerBooks, "https://example.invalid/book/"),
		strings.ReplaceAll(readerFixture, "Book cover of", "Unexpected caption"),
		strings.ReplaceAll(readerFixture, "<loc>", "<loc>ignored</loc><loc>"),
	} {
		if rows, err := EnglishEReader(ctx, nil, []byte(input), 100, time.Now()); err == nil || len(rows) != 0 {
			t.Fatal("accepted malformed or empty catalog")
		}
	}
	for _, limit := range []int{0, 101} {
		if _, err := EnglishEReader(ctx, nil, []byte(readerFixture), limit, time.Now()); err == nil {
			t.Fatal("accepted invalid limit")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := EnglishEReader(cancelled, nil, []byte(readerFixture), 1, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
}
