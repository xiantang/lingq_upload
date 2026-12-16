package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

var pgTime = time.Date(2026, 5, 31, 23, 12, 0, 0, time.UTC)

const pgSaved = `<h2>Top 100 EBooks yesterday</h2><ol><li><a href="/ebooks/5">Five (95)</a></li></ol>
<h2>Top 100 Authors last 7 days</h2><ol><li><a href="/ebooks/author/5">Ignored (46)</a></li></ol>
<h2 id="books-last7">Top 100 EBooks last 7 days</h2>
<ol><li><a href="/ebooks/3">Tea &amp; Toast by A. Reader (2,314)</a></li>
<li><a href="/ebooks/3">Repeat (2123)</a></li>
<li><a class="book" href='https://www.gutenberg.org/ebooks/4'><i>Another</i> (0)</a></li>
<li><a href="/ebooks/5">Incomplete</a></li></ol>
<h2>Top 100 EBooks last 30 days</h2><ol><li><a href="/ebooks/3">Tea (12900)</a></li></ol>`

func TestGutenbergSavedCharts(t *testing.T) {
	rows, err := Gutenberg(context.Background(), nil, []byte(pgSaved), 7, 100, pgTime)
	if err != nil || len(rows) != 3 {
		t.Fatalf("saved rows %d: %v", len(rows), err)
	}
	e := rows[0]
	if e.WorkID != "gutenberg:3" || e.EditionID != e.WorkID || e.Document.Title != "Tea & Toast" || e.Document.Author != "A. Reader" ||
		*e.Rank != 1 || *e.Downloads != 2314 || *e.WindowDays != 7 || e.SourceURL != pgScores || !e.RetrievedAt.Equal(pgTime) {
		t.Fatalf("wrong chart entry: %+v", e)
	}
	if *rows[1].Rank != 3 || *rows[1].Downloads != 0 || rows[2].Downloads != nil || rows[2].Document.Author != "" {
		t.Fatal("duplicate changed rank or unknown became zero")
	}
	for days, want := range map[int]int64{1: 95, 30: 12900} {
		entries, err := Gutenberg(context.Background(), nil, []byte(pgSaved), days, 1, pgTime)
		if err != nil || len(entries) != 1 || *entries[0].Downloads != want || *entries[0].WindowDays != days {
			t.Errorf("wrong window %d: %v", days, err)
		}
	}
	for _, broken := range []string{"", strings.Replace(pgSaved, "100 EBooks last 7", "100 Authors last 7", 1), strings.Replace(pgSaved, "/ebooks/3", "/new-links/3", 1)} {
		if _, err := Gutenberg(context.Background(), nil, []byte(broken), 7, 10, pgTime); err == nil {
			t.Error("accepted empty or changed chart")
		}
	}
}

func TestGutenbergOPDS(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/ebooks/search.opds/?sort_order=downloads":
			fmt.Fprint(w, `<feed><startIndex>1</startIndex><link rel="next" href="https://example.invalid/never"/>
<entry><id>https://www.gutenberg.org/ebooks/3.opds</id><title>Tea</title><content>A. Reader</content></entry>
<entry><id>https://www.gutenberg.org/ebooks/3.opds</id><title>Repeat</title></entry></feed>`)
		case "/ebooks/search.opds/?sort_order=downloads&start_index=3":
			fmt.Fprint(w, `<feed><startIndex>3</startIndex><entry><id>/ebooks/4.opds</id><title>Unknown</title></entry></feed>`)
		case "/ebooks/3.opds":
			fmt.Fprint(w, `<feed><entry><id>urn:gutenberg:3:2</id><published>2000-04-01T00:00:00Z</published>
<content><div><p>Downloads: 15</p></div></content><language>en</language>
<link type="application/epub+zip" href="/ebooks/3.epub.images"/>
<link type="text/plain" href="https://example.invalid/ebooks/3.txt"/>
<link type="text/plain" href="/ebooks/5.txt"/></entry></feed>`)
		case "/cache/epub/3/pg3.rdf":
			fmt.Fprint(w, `<rdf:RDF xmlns:rdf="urn:rdf"><ebook rdf:about="ebooks/3"><title>Tea, edition II</title><downloads>999</downloads>
<creator><agent><name>Reader, A.</name></agent></creator>
<hasFormat><file rdf:about="https://www.gutenberg.org/ebooks/3.txt.utf-8">
<format><Description><value>text/plain; charset=utf-8</value></Description></format></file></hasFormat></ebook></rdf:RDF>`)
		case "/ebooks/4.opds", "/cache/epub/4/pg4.rdf":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected path: %s", r.URL.RequestURI())
			http.Error(w, "unexpected", 400)
		}
	}))
	defer server.Close()
	g := pgReader{client: server.Client(), base: server.URL}
	rows, err := g.read(context.Background(), nil, 0, 5, pgTime)
	if err != nil || len(rows) != 2 {
		t.Fatalf("live rows %d: %v", len(rows), err)
	}
	first := rows[0]
	c := first.Document.Candidate
	if first.WindowDays != nil || first.Downloads == nil || *first.Downloads != 15 || c.Popularity[0].WindowDays != nil ||
		c.SourceIDs.Gutenberg != "3" || c.Edition.Title != "Tea, edition II" || c.Edition.PublishedOn != "2000-04-01" ||
		c.Edition.Language != "en" || c.Work.Authors[0] != "Reader, A." || c.Edition.TXTURL != pgHost+"/ebooks/3.txt.utf-8" ||
		c.Edition.EPUBURL != pgHost+"/ebooks/3.epub.images" || c.Work.PublishedOn != "" {
		t.Fatalf("wrong metadata: %+v", c)
	}
	if rows[1].Downloads != nil || rows[1].Document.Candidate.Edition.TXTURL != "" || *rows[1].Rank != 3 {
		t.Fatal("missing records fabricated")
	}
	for _, row := range rows {
		raw, err := json.Marshal(row.Document)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := candidate.Parse(raw); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = g.read(context.Background(), []byte(pgSaved), 7, 1, pgTime)
	if err != nil || len(rows) != 1 || *rows[0].Downloads != 2314 || rows[0].TextURL == "" {
		t.Fatalf("chart counts replaced during enrichment: %v", err)
	}
}

func TestGutenbergCatalogErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{429, "retry later"}, {503, "unavailable"}, {200, `<feed><startIndex>1</startIndex></feed>`},
		{200, `<feed><startIndex>1</startIndex><entry><title>Missing ID</title></entry></feed>`},
		{200, `<html>Unexpected markup</html>`},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		g := pgReader{client: server.Client(), base: server.URL}
		entries, err := g.read(context.Background(), nil, 0, 1, pgTime)
		server.Close()
		if err == nil || entries != nil || (tc.status > 200 && !strings.Contains(err.Error(), fmt.Sprint(tc.status))) {
			t.Fatalf("failed to report catalog error HTTP %d: %v", tc.status, err)
		}
	}
}

func TestGutenbergUnverifiedByline(t *testing.T) {
	raw := strings.Replace(pgSaved, "Tea &amp; Toast by A. Reader", "A Journey by Sea by An Author", 1)
	rows, err := Gutenberg(context.Background(), nil, []byte(raw), 7, 1, pgTime)
	if err != nil {
		t.Fatal(err)
	}
	e := rows[0]
	if e.Document.Author != "" || e.Document.Title != "A Journey by Sea by An Author" || len(e.Warnings) == 0 {
		t.Fatal("ambiguous chart byline was interpreted confidently")
	}
	pgBibliography(&e, "A Journey by Sea", []string{"Reader, Carol", "Smith, Mary"})
	if e.Document.Title != "A Journey by Sea" || e.Document.Author != "Reader, Carol; Smith, Mary" || len(e.Document.Candidate.Work.Authors) != 2 || len(e.Warnings) > 0 {
		t.Fatal("structured authors lost")
	}
	for _, u := range []string{"/files/3/3.zip", "/files/3/../4/book.txt", "https://example.org/ebooks/3.txt", "/ebooks/33.txt"} {
		pgFormat(&e, "text/plain", u)
	}
	if e.TextURL != "" || e.Document.Candidate.Edition.TXTURL != "" {
		t.Fatal("invalid plain text link stored")
	}
}

func TestGutenbergRankIntegrity(t *testing.T) {
	const chart = `<h2>Top 100 EBooks yesterday</h2><ol>`
	const row = `<li><a href="/ebooks/7">Seven (5)</a></li>`
	for _, attrs := range []string{`data-href="/ebooks/3" href="/ebooks/7"`, `title="link href='/ebooks/3'" href='/ebooks/7'`} {
		result, err := pgTop([]byte(chart+`<li><a `+attrs+`>Seven (5)</a></li></ol>`), 1, 1)
		if err != nil || len(result) != 1 || result[0].EditionID != "gutenberg:7" {
			t.Fatalf("wrong destination with %q: %+v, %v", attrs, result, err)
		}
	}
	for _, bad := range []string{
		`<li><a data-href="/ebooks/3">Three (7)</a></li>`,
		`<li>` + row + `</li>`,
		row + `<li>` + row,
		`</li>` + row,
	} {
		if _, err := pgTop([]byte(chart+bad+`</ol>`), 1, 1); err == nil {
			t.Errorf("accepted malformed list %q", bad)
		}
	}
}

func TestGutenbergConflictingFormatCounts(t *testing.T) {
	for _, second := range []int{5, 6} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<feed>
<entry><id>urn:gutenberg:7:1</id><content><div><p>Downloads: 5</p></div></content>
<link type="text/plain" href="/ebooks/7.txt"/></entry>
<entry><id>urn:gutenberg:7:2</id><content><div><p>Downloads: %d</p></div></content>
<link type="application/epub+zip" href="/ebooks/7.epub.images"/></entry></feed>`, second)
		}))
		e := pgEntry("7", "Seven", "", pgPopular, 1)
		g := pgReader{client: server.Client(), base: server.URL}
		err := g.enrich(context.Background(), &e)
		server.Close()
		if second == 5 && (err != nil || e.Downloads == nil || *e.Downloads != 5) {
			t.Fatalf("identical counts rejected: %v", err)
		}
		if second != 5 && (err == nil || !strings.Contains(err.Error(), "conflicting")) {
			t.Fatalf("expected conflicting counts, got %v", err)
		}
	}
}
