package discovery

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

const (
	pgHost       = "https://www.gutenberg.org"
	pgScores     = pgHost + "/browse/scores/top"
	pgPopular    = pgHost + "/ebooks/search.opds/?sort_order=downloads"
	pgUnverified = "unverified_title_or_author"
)

// Gutenberg reads a user-saved Top 100 page for a 1, 7 or 30 day window.
// A nil page selects the public machine-readable OPDS catalog, whose download
// window is unspecified (days=0). A nil client means strictly offline.
func Gutenberg(ctx context.Context, client *http.Client, topHTML []byte, days, limit int, retrieved time.Time) ([]Entry, error) {
	g := pgReader{client: client, base: pgHost, pause: 2 * time.Second}
	return g.read(ctx, topHTML, days, limit, retrieved)
}

type pgReader struct {
	client *http.Client
	base   string
	pause  time.Duration
	last   time.Time
}

func (g *pgReader) get(ctx context.Context, path string, optional bool) ([]byte, error) {
	if !g.last.IsZero() && g.pause > 0 {
		timer := time.NewTimer(time.Until(g.last.Add(g.pause)))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	g.last = time.Now()
	raw, status, err := fetch(ctx, g.client, g.base+path)
	if err != nil {
		return nil, fmt.Errorf("Gutenberg catalog request: %w", err)
	}
	if optional && status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("Gutenberg catalog returned HTTP %d", status)
	}
	if len(raw) == 0 {
		return nil, errors.New("empty Gutenberg catalog response")
	}
	return raw, nil
}

func (g *pgReader) read(ctx context.Context, top []byte, days, limit int, retrieved time.Time) ([]Entry, error) {
	if limit < 1 || limit > 100 || retrieved.IsZero() {
		return nil, errors.New("Gutenberg requires a limit of 1 to 100 and a retrieval time")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var entries []Entry
	var err error
	if top != nil {
		entries, err = pgTop(top, days, limit)
	} else {
		if g.client == nil || days != 0 {
			return nil, errors.New("live Gutenberg requires a client and unspecified window")
		}
		entries, err = g.list(ctx, limit)
	}
	if err != nil {
		return nil, err
	}
	for i := range entries {
		e := &entries[i]
		e.RetrievedAt = retrieved.UTC()
		if g.client != nil {
			if err := g.enrich(ctx, e); err != nil {
				return nil, err
			}
		}
		e.Document.Candidate.Popularity = []candidate.Observation{{
			Source: "gutenberg", Metric: "downloads", ObservedOn: e.RetrievedAt.Format(time.DateOnly),
			WindowDays: e.WindowDays, Value: e.Downloads,
		}}
	}
	return entries, nil
}

func pgEntry(id, title, author, source string, rank int) Entry {
	key := "gutenberg:" + id
	w := &candidate.Work{Title: title}
	if author != "" {
		w.Authors = []string{author}
	}
	doc := candidate.Document{
		Title: title, Author: author, Source: "Project Gutenberg", SourceURL: pgHost + "/ebooks/" + id,
		Candidate: &candidate.Candidate{
			Version: 1, ID: key, Visibility: "private", Work: w, Edition: &candidate.Edition{Title: title},
			SourceIDs: &candidate.SourceIDs{Gutenberg: id},
		},
	}
	return Entry{Source: "gutenberg", SourceURL: source, WorkID: key, EditionID: key, Rank: &rank, Document: doc, Warnings: []string{pgUnverified}}
}

// Names in the chart or listing are presentation text. Never split an OPDS
// byline at arbitrary commas or "and". Prefer the structured name elements.
func pgBibliography(e *Entry, title string, authors []string) {
	w := e.Document.Candidate.Work
	if title = strings.TrimSpace(title); title != "" {
		w.Title, e.Document.Title, e.Document.Candidate.Edition.Title = title, title, title
	}
	var names []string
	for _, name := range authors {
		if s := strings.TrimSpace(name); s != "" && !slices.Contains(names, s) {
			names = append(names, s)
		}
	}
	if len(names) > 0 {
		w.Authors, e.Document.Author = names, strings.Join(names, "; ")
		e.Warnings = slices.DeleteFunc(e.Warnings, func(s string) bool { return s == pgUnverified })
	} else if e.SourceURL == pgScores && title != "" {
		// A title such as "A Journey by Sea" is not an author statement.
		w.Authors, e.Document.Author = nil, ""
	}
}

var (
	pgHeading = regexp.MustCompile(`(?is)<h[1-6]\b[^>]*>(.*?)</h[1-6]\s*>`)
	pgList    = regexp.MustCompile(`(?is)<ol\b[^>]*>(.*?)</ol\s*>`)
	pgRows    = regexp.MustCompile(`(?is)<li\b[^>]*>(.*?)</li\s*>`)
	pgRowTags = regexp.MustCompile(`(?i)</?li\b`)
	// Skip quoted attributes as units so neither data-href nor a literal href
	// inside a title attribute can be mistaken for the destination.
	pgAnchor = regexp.MustCompile(`(?is)<a(?:\s(?:[^'"><]|"[^"]*"|'[^']*')*?)?\s+href\s*=\s*["'](?:https?://(?:www\.)?gutenberg\.org)?/ebooks/([1-9][0-9]*)/?["'][^>]*>(.*?)</a\s*>`)
	pgTags   = regexp.MustCompile(`<[^>]*>`)
	pgCount  = regexp.MustCompile(`\s+\(([0-9]+|[0-9]{1,3}(?:,[0-9]{3})+)\)$`)
	pgBookID = regexp.MustCompile(`^/ebooks/([1-9][0-9]*)\.opds$`)
)

func pgText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(pgTags.ReplaceAllString(s, ""))), " ")
}

// Keep the original rank when duplicate IDs occur. Never take rows from a
// different scores section, including the adjacent list of popular authors.
func pgTop(top []byte, days, limit int) ([]Entry, error) {
	title := map[int]string{1: "top 100 ebooks yesterday", 7: "top 100 ebooks last 7 days", 30: "top 100 ebooks last 30 days"}[days]
	if title == "" {
		return nil, errors.New("select a 1, 7 or 30 day Gutenberg chart")
	}
	body := string(top)
	headings := pgHeading.FindAllStringSubmatchIndex(body, -1)
	for i, h := range headings {
		if strings.ToLower(pgText(body[h[2]:h[3]])) != title {
			continue
		}
		end := len(body)
		if i+1 < len(headings) {
			end = headings[i+1][0]
		}
		list := pgList.FindStringSubmatch(body[h[1]:end])
		if list == nil {
			break
		}
		var result []Entry
		seen := map[string]bool{}
		rows := pgRows.FindAllStringSubmatch(list[1], 100)
		// Nested or unclosed rows would silently shift every later rank.
		if len(pgRowTags.FindAllStringIndex(list[1], 201)) != 2*len(rows) {
			return nil, errors.New("malformed Gutenberg Top 100 list")
		}
		for n, row := range rows {
			link := pgAnchor.FindStringSubmatch(row[1])
			if link == nil {
				return nil, errors.New("unexpected Gutenberg Top 100 row")
			}
			id, label := link[1], pgText(link[2])
			if seen[id] {
				continue
			}
			seen[id] = true
			var count *int64
			if match := pgCount.FindStringSubmatch(label); match != nil {
				value, err := strconv.ParseInt(strings.ReplaceAll(match[1], ",", ""), 10, 64)
				if err != nil {
					return nil, errors.New("invalid Gutenberg download count")
				}
				count = &value
				label = strings.TrimSpace(strings.TrimSuffix(label, match[0]))
			}
			author := ""
			if strings.Count(label, " by ") == 1 {
				label, author, _ = strings.Cut(label, " by ")
			}
			if label == "" {
				return nil, errors.New("missing Gutenberg book title")
			}
			e := pgEntry(id, label, author, pgScores, n+1)
			e.Downloads, e.WindowDays = count, &days
			result = append(result, e)
			if len(result) == limit {
				break
			}
		}
		if len(result) > 0 {
			return result, nil
		}
		break
	}
	return nil, errors.New("missing or empty Gutenberg Top 100 books section")
}

type pgLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}
type pgFeed struct {
	XMLName xml.Name `xml:"feed"`
	Start   int      `xml:"startIndex"`
	Links   []pgLink `xml:"link"`
	Books   []struct {
		ID      string `xml:"id"`
		Title   string `xml:"title"`
		Content struct {
			Text       string   `xml:",chardata"`
			Paragraphs []string `xml:"div>p"`
		} `xml:"content"`
		Published string   `xml:"published"`
		Language  string   `xml:"language"`
		Authors   []string `xml:"author>name"`
		Links     []pgLink `xml:"link"`
	} `xml:"entry"`
}

func (g *pgReader) list(ctx context.Context, limit int) ([]Entry, error) {
	var result []Entry
	seen := map[string]bool{}
	for start := 1; start <= 100; {
		path := strings.TrimPrefix(pgPopular, pgHost)
		if start != 1 {
			path += "&start_index=" + strconv.Itoa(start)
		}
		raw, err := g.get(ctx, path, false)
		if err != nil {
			return nil, err
		}
		var feed pgFeed
		if xml.Unmarshal(raw, &feed) != nil || len(feed.Books) == 0 || feed.Start != start {
			return nil, errors.New("invalid or empty Gutenberg OPDS page")
		}
		added := len(result)
		for i, b := range feed.Books {
			if start+i > 100 {
				break
			}
			match := pgBookID.FindStringSubmatch(strings.TrimPrefix(b.ID, pgHost))
			if match == nil || strings.TrimSpace(b.Title) == "" {
				return nil, errors.New("invalid Gutenberg OPDS book")
			}
			id := match[1]
			if seen[id] {
				continue
			}
			seen[id] = true
			result = append(result, pgEntry(id, strings.TrimSpace(b.Title), strings.TrimSpace(b.Content.Text), pgPopular, start+i))
			if len(result) == limit {
				return result, nil
			}
		}
		if added == len(result) {
			return nil, errors.New("repeated Gutenberg OPDS page")
		}
		next := false
		for _, link := range feed.Links {
			if link.Rel == "next" {
				next = true
			}
		}
		if !next {
			break
		}
		start += len(feed.Books)
	}
	return result, nil
}

// Fetch only machine-readable catalog records. Acquisition links remain data.
func (g *pgReader) enrich(ctx context.Context, e *Entry) error {
	c := e.Document.Candidate
	id := c.SourceIDs.Gutenberg
	if e.SourceURL == pgPopular {
		raw, err := g.get(ctx, "/ebooks/"+id+".opds", true)
		if err != nil {
			return err
		}
		if raw != nil {
			var feed pgFeed
			if xml.Unmarshal(raw, &feed) != nil || len(feed.Books) == 0 {
				return errors.New("invalid Gutenberg OPDS edition")
			}
			for _, book := range feed.Books {
				if !strings.HasPrefix(book.ID, "urn:gutenberg:"+id+":") {
					return errors.New("Gutenberg edition ID mismatch")
				}
				pgBibliography(e, book.Title, book.Authors)
				c.Edition.Language = book.Language
				if t, err := time.Parse(time.RFC3339, book.Published); err == nil {
					c.Edition.PublishedOn = t.Format(time.DateOnly)
				}
				for _, p := range book.Content.Paragraphs {
					if n, ok := strings.CutPrefix(strings.TrimSpace(p), "Downloads:"); ok {
						value, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
						if err != nil || value < 0 {
							return errors.New("invalid Gutenberg OPDS download count")
						}
						if e.Downloads != nil && *e.Downloads != value {
							return errors.New("conflicting Gutenberg OPDS download counts")
						}
						e.Downloads = &value
					}
				}
				for _, link := range book.Links {
					pgFormat(e, link.Type, link.Href)
				}
			}
		}
		if c.Edition.TXTURL != "" && c.Edition.EPUBURL != "" {
			return nil
		}
	}
	raw, err := g.get(ctx, "/cache/epub/"+id+"/pg"+id+".rdf", true)
	if err != nil || raw == nil {
		return err
	}
	var rdf struct {
		XMLName xml.Name `xml:"RDF"`
		Book    struct {
			ID        string   `xml:"about,attr"`
			Title     string   `xml:"title"`
			Published string   `xml:"issued"`
			Language  string   `xml:"language>Description>value"`
			Authors   []string `xml:"creator>agent>name"`
			Files     []struct {
				URL  string   `xml:"about,attr"`
				MIME []string `xml:"format>Description>value"`
			} `xml:"hasFormat>file"`
		} `xml:"ebook"`
	}
	if xml.Unmarshal(raw, &rdf) != nil || rdf.Book.ID != "ebooks/"+id {
		return errors.New("invalid or mismatched Gutenberg RDF record")
	}
	b := rdf.Book
	pgBibliography(e, b.Title, b.Authors)
	if b.Language != "" {
		c.Edition.Language = b.Language
	}
	if t, err := time.Parse(time.DateOnly, b.Published); err == nil {
		c.Edition.PublishedOn = t.Format(time.DateOnly)
	}
	for _, f := range b.Files {
		if slices.Contains(f.MIME, "application/zip") {
			continue
		}
		for _, mime := range f.MIME {
			pgFormat(e, mime, f.URL)
		}
	}
	return nil
}

func pgFormat(e *Entry, mime, href string) {
	u, err := url.Parse(href)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery ||
		path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\?#") {
		return
	}
	if u.Host == "" && strings.HasPrefix(href, "/") {
		u.Host = "www.gutenberg.org"
		u.Scheme = "https"
	}
	if (u.Scheme != "https" && u.Scheme != "http") || (u.Host != "www.gutenberg.org" && u.Host != "gutenberg.org") {
		return
	}
	id := e.Document.Candidate.SourceIDs.Gutenberg
	if !(strings.HasPrefix(u.Path, "/ebooks/"+id+".") || strings.HasPrefix(u.Path, "/files/"+id+"/") || strings.HasPrefix(u.Path, "/cache/epub/"+id+"/")) {
		return
	}
	edition := e.Document.Candidate.Edition
	kind, _, _ := strings.Cut(mime, ";")
	switch strings.TrimSpace(kind) {
	case "application/epub+zip":
		if edition.EPUBURL == "" || strings.HasSuffix(u.Path, ".epub3.images") {
			edition.EPUBURL = u.String()
		}
	case "text/plain":
		if edition.TXTURL == "" && (strings.HasSuffix(u.Path, ".txt") || strings.HasSuffix(u.Path, ".txt.utf-8")) {
			edition.TXTURL = u.String()
			e.TextURL = edition.TXTURL
		}
	}
}
