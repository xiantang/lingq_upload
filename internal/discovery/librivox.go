package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

const libriVoxEndpoint = "https://librivox.org/api/feed/audiobooks/"

// SearchLibriVox searches for English recordings by title prefix. A limit of
// zero defaults to ten. The search never follows catalog links or fetches media.
func SearchLibriVox(ctx context.Context, client *http.Client, query string, limit int, retrievedAt time.Time) ([]Entry, error) {
	return searchLibriVox(ctx, client, libriVoxEndpoint, query, limit, retrievedAt, time.Second)
}

func searchLibriVox(ctx context.Context, client *http.Client, endpoint, query string, limit int, at time.Time, delay time.Duration) ([]Entry, error) {
	query = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "^"))
	if query == "" || len(query) > 512 || strings.ContainsAny(query, "\x00\n\r") || at.IsZero() {
		return nil, errors.New("LibriVox requires a title prefix and retrieval time")
	}
	if limit == 0 {
		limit = 10
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("LibriVox limit must be between 1 and 100")
	}
	// The API has no language filter. Advance by all returned projects,
	// including duplicates, so filtering never skips any source rows.
	size := min(limit, 10)
	params := url.Values{
		"title": {"^" + query}, "format": {"json"}, "extended": {"1"},
		"limit": {strconv.Itoa(size)}, "sort_order": {"asc"},
	}
	out := make([]Entry, 0, limit)
	seen := make(map[string]bool)
	for offset, pageNo := 0, 0; pageNo < 50; pageNo++ {
		if offset > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}
		params.Set("offset", strconv.Itoa(offset))
		body, status, err := fetch(ctx, client, endpoint+"?"+params.Encode())
		if err != nil {
			return nil, fmt.Errorf("LibriVox catalog: %w", err)
		}
		var page struct {
			Books []libriVoxBook `json:"books"`
			Error string         `json:"error"`
		}
		if status == http.StatusNotFound && json.Unmarshal(body, &page) == nil && page.Error == "Audiobooks could not be found" {
			return out, nil
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("LibriVox catalog returned HTTP %d", status)
		}
		if json.Unmarshal(body, &page) != nil || page.Error != "" || page.Books == nil || len(page.Books) > size {
			return nil, errors.New("invalid LibriVox catalog response")
		}
		previous := len(seen)
		for _, b := range page.Books {
			id := lvInt(b.ID)
			if id == nil || *id == 0 {
				return nil, errors.New("invalid LibriVox book ID")
			}
			key := strconv.FormatInt(*id, 10)
			if seen[key] {
				continue
			}
			seen[key] = true
			if !strings.EqualFold(strings.TrimSpace(b.Language), "English") {
				continue
			}
			entry := b.entry(key, at)
			if err := entry.Validate(); err != nil {
				return nil, errors.New("invalid LibriVox book metadata")
			}
			out = append(out, entry)
			if len(out) == limit {
				return out, nil
			}
		}
		if len(page.Books) < size {
			return out, nil
		}
		if len(seen) == previous {
			return nil, errors.New("LibriVox returned a repeated page")
		}
		offset += len(page.Books)
	}
	return nil, errors.New("LibriVox scan limit reached, narrow the title prefix")
}

type libriVoxBook struct {
	ID         json.RawMessage `json:"id"`
	Title      string          `json:"title"`
	Language   string          `json:"language"`
	CatalogURL string          `json:"url_librivox"`
	TextURL    string          `json:"url_text_source"`
	ArchiveURL string          `json:"url_iarchive"`
	Duration   json.RawMessage `json:"totaltimesecs"`
	Count      json.RawMessage `json:"num_sections"`
	Authors    []struct {
		First string `json:"first_name"`
		Last  string `json:"last_name"`
	} `json:"authors"`
	Sections []struct {
		Number  json.RawMessage `json:"section_number"`
		Title   string          `json:"title"`
		Audio   string          `json:"listen_url"`
		Time    json.RawMessage `json:"playtime"`
		Readers []struct {
			Name string `json:"display_name"`
		} `json:"readers"`
	} `json:"sections"`
}

// Numeric fields arrive as both JSON integers and decimal strings.
func lvInt(raw json.RawMessage) *int64 {
	n, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

func lvLabel(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

func (b libriVoxBook) entry(id string, at time.Time) Entry {
	key := "librivox:" + id
	e := Entry{Source: "librivox", WorkID: key, RecordingID: key, RetrievedAt: at.UTC()}
	e.SourceURL = lvURL(b.CatalogURL)
	if lvHost(e.SourceURL) != "librivox.org" {
		e.SourceURL = libriVoxEndpoint + "id/" + id
	}
	e.TextURL = lvURL(b.TextURL)
	ids := &candidate.SourceIDs{LibriVox: id}
	if m := lvTextPath.FindStringSubmatch(e.TextURL); m != nil {
		ids.Gutenberg = m[1]
	}
	ids.InternetArchive = lvArchiveID(lvURL(b.ArchiveURL))
	title := lvLabel(b.Title)
	if title == "" {
		title = "LibriVox " + id
		e.Warnings = append(e.Warnings, "missing_title")
	}
	work := &candidate.Work{Title: title}
	for _, author := range b.Authors {
		if name := lvLabel(author.First + " " + author.Last); name != "" {
			work.Authors = append(work.Authors, name)
		}
	}
	recording := &candidate.Recording{Title: title, Language: "en", DurationSeconds: lvInt(b.Duration)}
	if n := lvInt(b.Count); n != nil && *n <= 1<<31-1 {
		total := int(*n)
		e.ExpectedSections = &total
	}
	seen := make(map[int]bool)
	incomplete := len(b.Sections) == 0
	for _, section := range b.Sections {
		for _, reader := range section.Readers {
			name := lvLabel(reader.Name)
			if name != "" && !slices.Contains(recording.Narrators, name) {
				recording.Narrators = append(recording.Narrators, name)
			}
		}
		n := lvInt(section.Number)
		if n == nil || *n == 0 || *n > 1<<31-1 || seen[int(*n)] {
			incomplete = true
			continue
		}
		seen[int(*n)] = true
		ch := candidate.Chapter{Position: int(*n), Title: lvLabel(section.Title), DurationSeconds: lvInt(section.Time)}
		if audio := lvURL(section.Audio); strings.EqualFold(path.Ext(audio), ".mp3") {
			ch.MP3URL = audio
			if ids.InternetArchive == "" {
				ids.InternetArchive = lvArchiveID(audio)
			}
		} else {
			incomplete = true
		}
		recording.Chapters = append(recording.Chapters, ch)
	}
	sort.Slice(recording.Chapters, func(i, j int) bool { return recording.Chapters[i].Position < recording.Chapters[j].Position })
	count := len(recording.Chapters)
	if count > 0 && recording.Chapters[count-1].Position != count {
		incomplete = true
	}
	if incomplete || (e.ExpectedSections != nil && *e.ExpectedSections != count) {
		e.Warnings = append(e.Warnings, "incomplete_sections")
	}
	e.Document = candidate.Document{
		Title: title, Author: strings.Join(work.Authors, ", "), Source: "LibriVox", SourceURL: e.SourceURL,
		Candidate: &candidate.Candidate{
			Version: 1, ID: key, Visibility: "private", Work: work, Recording: recording, SourceIDs: ids,
		},
	}
	return e
}

var (
	lvTextPath    = regexp.MustCompile(`^https?://(?:www\.)?gutenberg\.org/(?:ebooks|etext|files)/([1-9][0-9]{0,17})(?:/|$)`)
	lvArchivePath = regexp.MustCompile(`^https?://(?:www\.)?archive\.org/(?:details|download)/([A-Za-z0-9][A-Za-z0-9_.-]{0,127})(?:/|$)`)
)

func lvArchiveID(link string) string {
	if m := lvArchivePath.FindStringSubmatch(link); m != nil && !strings.Contains(m[1], "..") {
		return m[1]
	}
	return ""
}

func lvHost(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func lvURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.Port() != "" || strings.HasSuffix(u.Host, ":") || u.RawQuery != "" || u.ForceQuery {
		return ""
	}
	// A provider ID must identify the same item before and after URL decoding.
	// Reject encoded separators, double escapes and decoded dot segments.
	if strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || strings.ContainsAny(u.Path, "\\%\x00\r\n") {
		return ""
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return ""
		}
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	return u.String()
}
