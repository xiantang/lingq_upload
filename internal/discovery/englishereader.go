package discovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

const (
	readerSitemap = "https://english-e-reader.net/sitemap.xml"
	readerBooks   = "https://english-e-reader.net/book/"
)

// Several published slugs contain consecutive hyphens.
var readerSlug = regexp.MustCompile(`^[a-z0-9]+(-+[a-z0-9]+)*$`)

// IsEnglishEReaderBookURL accepts only canonical public book pages.
func IsEnglishEReaderBookURL(raw string) bool {
	slug, ok := strings.CutPrefix(raw, readerBooks)
	return ok && len(slug) <= 255 && readerSlug.MatchString(slug)
}

func readerID(link string) string {
	slug := strings.TrimPrefix(link, readerBooks)
	id := "englishereader:" + slug
	if len(id) > 128 {
		// The colon in this fallback cannot occur in an actual slug.
		return fmt.Sprintf("englishereader:sha256:%x", sha256.Sum256([]byte(slug)))
	}
	return id
}

// EnglishEReader returns the first distinct books in sitemap order. A non-nil
// sitemap reads a saved copy offline. Only the sitemap itself is ever fetched.
// Neither position nor the presence of a cover indicates demand or permission.
func EnglishEReader(ctx context.Context, client *http.Client, sitemap []byte, limit int, at time.Time) ([]Entry, error) {
	if limit < 1 || limit > 100 || at.IsZero() {
		return nil, errors.New("English e-Reader requires a limit of 1 to 100 and a retrieval time")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sitemap == nil {
		data, status, err := fetch(ctx, client, readerSitemap)
		if err != nil {
			return nil, fmt.Errorf("English e-Reader sitemap: %w", err)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("English e-Reader sitemap returned HTTP %d", status)
		}
		sitemap = data
	}
	var catalog struct {
		XMLName xml.Name `xml:"urlset"`
		URLs    []struct {
			Locations []string `xml:"loc"`
			Captions  []string `xml:"image>title"`
		} `xml:"url"`
	}
	dec := xml.NewDecoder(bytes.NewReader(sitemap))
	if len(sitemap) > maxResponseSize || dec.Decode(&catalog) != nil {
		return nil, errors.New("invalid English e-Reader sitemap")
	}
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		space, ok := token.(xml.CharData)
		if err != nil || (!ok || len(bytes.TrimSpace(space)) != 0) {
			return nil, errors.New("unexpected content after English e-Reader sitemap")
		}
	}
	seen := make(map[string]bool)
	var result []Entry
	for _, row := range catalog.URLs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Locations) != 1 || len(row.Captions) != 1 {
			continue
		}
		// The provider currently writes one stray double quote at the end
		// of book locations. Remove it here only, before strict validation.
		link := strings.TrimSuffix(strings.TrimSpace(row.Locations[0]), `"`)
		if !IsEnglishEReaderBookURL(link) || seen[link] {
			continue
		}
		label, ok := strings.CutPrefix(strings.Join(strings.Fields(row.Captions[0]), " "), "Book cover of ")
		i := strings.LastIndex(label, " by ")
		if !ok || i <= 0 {
			continue
		}
		title, author := label[:i], label[i+4:]
		id := readerID(link)
		doc := candidate.Document{
			Title: title, Author: author, Source: "English e-Reader", SourceURL: link,
			Candidate: &candidate.Candidate{
				Version: 1, ID: id, Visibility: "private",
				Work:    &candidate.Work{Title: title, Authors: []string{author}},
				Edition: &candidate.Edition{Title: title, Language: "en"},
			},
		}
		result = append(result, Entry{Source: "englishereader", SourceURL: link,
			RetrievedAt: at.UTC(), WorkID: id, EditionID: id, Document: doc})
		seen[link] = true
		if len(result) == limit {
			break
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no English e-Reader book metadata in sitemap")
	}
	return result, nil
}
