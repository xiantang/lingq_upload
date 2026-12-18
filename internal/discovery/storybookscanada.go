package discovery

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

const storybooksHost = "https://storybookscanada.ca"
const storybooksCatalog = storybooksHost + "/stories/en/"

// StorybookMetadata records source declarations, not a rights review or CEFR assessment.
type StorybookMetadata struct {
	Level       int    `json:"level"`
	LicenseURL  string `json:"license_url,omitempty"`
	AudioURL    string `json:"audio_url,omitempty"`
	Narrator    string `json:"narrator,omitempty"`
	Illustrator string `json:"illustrator,omitempty"`
}

var (
	storybookURL     = regexp.MustCompile(`^https://storybookscanada\.ca/stories/en/([0-9]{4})/$`)
	storybookAudio   = regexp.MustCompile(`^https://storybookscanada\.ca/audio/en/([0-9]{4})/en-([0-9]{4})_[a-z0-9_-]+\.mp3$`)
	storybookLicense = regexp.MustCompile(`^https://creativecommons\.org/licenses/(by|by-sa|by-nc|by-nc-sa|by-nd|by-nc-nd)/(3\.0|4\.0)/$`)
	storybookTags    = regexp.MustCompile(`(?is)<(?:a|source)\b(?:[^'">]|"[^"]*"|'[^']*')*>`)
	storybookAttrs   = regexp.MustCompile(`(?i)\s([a-z][a-z0-9_-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	storybookHeading = regexp.MustCompile(`(?is)<h1\b[^>]*>(.*?)</h1\s*>`)
	storybookCredits = regexp.MustCompile(`(?is)<h5\b[^>]*>(.*?)</h5\s*>`)
	storybookIgnored = regexp.MustCompile(`(?is)<!--.*?-->|<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>`)
)

// IsStorybooksCanadaURL accepts only English story pages, preserving leading zeroes.
func IsStorybooksCanadaURL(raw string) bool { return storybookURL.MatchString(raw) }

// VerifiedStorybookPage rechecks a selected story using the same parser and
// URL restrictions as discovery. The caller must never render the raw HTML.
func VerifiedStorybookPage(ctx context.Context, client *http.Client, link, title, author string, expected StorybookMetadata) ([]byte, error) {
	if !IsStorybooksCanadaURL(link) || expected.LicenseURL == "" || expected.AudioURL == "" || expected.Narrator == "" {
		return nil, errors.New("incomplete Storybooks Canada selection")
	}
	data, status, err := fetch(ctx, client, link)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("Storybooks Canada returned HTTP %d", status)
	}
	entry, err := parseStorybook(link, data, time.Now())
	if err != nil || entry.Document.Title != title || entry.Document.Author != author ||
		entry.Storybook == nil || *entry.Storybook != expected {
		return nil, errors.New("Storybooks Canada metadata changed")
	}
	return data, nil
}

// IsGradedSource identifies catalogs kept separate from original-book/audio ranking.
func IsGradedSource(source string) bool {
	return source == "englishereader" || source == "storybookscanada"
}

// LicenseLabel describes the source license without implying publication clearance.
func (s StorybookMetadata) LicenseLabel() string {
	m := storybookLicense.FindStringSubmatch(s.LicenseURL)
	if m == nil {
		return "License unknown"
	}
	return "CC " + strings.ToUpper(m[1]) + " " + m[2]
}

func storybookAttributes(tag string) map[string]string {
	attrs := map[string]string{}
	for _, m := range storybookAttrs.FindAllStringSubmatch(tag, -1) {
		key := strings.ToLower(m[1])
		if _, ok := attrs[key]; ok {
			return nil
		}
		attrs[key] = html.UnescapeString(m[2] + m[3])
	}
	return attrs
}

// StorybooksCanada reads the English index and up to limit story metadata pages.
// It fetches neither audio nor images and commits no partial catalog on failure.
func StorybooksCanada(ctx context.Context, client *http.Client, limit int, at time.Time) ([]Entry, error) {
	return storybooksCanada(ctx, client, limit, at, time.Second)
}

func storybooksCanada(ctx context.Context, client *http.Client, limit int, at time.Time, pause time.Duration) ([]Entry, error) {
	if limit < 1 || limit > 100 || at.IsZero() {
		return nil, errors.New("Storybooks Canada requires a limit of 1 to 100 and a retrieval time")
	}
	get := func(address string) ([]byte, error) {
		data, status, err := fetch(ctx, client, address)
		if err != nil {
			return nil, fmt.Errorf("Storybooks Canada: %w", err)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("Storybooks Canada returned HTTP %d", status)
		}
		return data, nil
	}
	index, err := get(storybooksCatalog)
	if err != nil {
		return nil, err
	}
	var links []string
	seen := map[string]bool{}
	for _, tag := range storybookTags.FindAllString(storybookIgnored.ReplaceAllString(string(index), ""), -1) {
		link := storybookAttributes(tag)["href"]
		if strings.HasPrefix(link, "/stories/en/") {
			link = storybooksHost + link
		}
		if !IsStorybooksCanadaURL(link) || seen[link] {
			continue
		}
		seen[link] = true
		links = append(links, link)
		if len(links) == limit {
			break
		}
	}
	if len(links) == 0 {
		return nil, errors.New("no English stories in Storybooks Canada index")
	}
	var entries []Entry
	for _, link := range links {
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		data, err := get(link)
		if err != nil {
			return nil, err
		}
		e, err := parseStorybook(link, data, at)
		if err != nil {
			return nil, fmt.Errorf("Storybooks Canada %s: %w", link, err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func parseStorybook(link string, data []byte, at time.Time) (Entry, error) {
	if !IsStorybooksCanadaURL(link) || len(data) > maxResponseSize {
		return Entry{}, errors.New("invalid story page")
	}
	body := storybookIgnored.ReplaceAllString(string(data), "")
	headings := storybookHeading.FindAllStringSubmatch(body, -1)
	if len(headings) != 1 {
		return Entry{}, errors.New("missing or ambiguous story title")
	}
	// The h1 includes alternate-language spans; the default span is the English title.
	title := pgText(headings[0][1])
	if m := regexp.MustCompile(`(?is)<span\s+class="def">(.*?)</span>`).FindStringSubmatch(headings[0][1]); m != nil {
		title = pgText(m[1])
	}
	credits := map[string]string{}
	for _, h := range storybookCredits.FindAllStringSubmatch(body, -1) {
		key, value, ok := strings.Cut(pgText(h[1]), ":")
		if !ok {
			continue
		}
		if _, exists := credits[key]; exists {
			return Entry{}, errors.New("ambiguous story credits")
		}
		credits[key] = strings.TrimSpace(value)
	}
	level, _ := strconv.Atoi(strings.TrimPrefix(credits["Level"], "Level "))
	if title == "" || credits["Written by"] == "" || credits["Language"] != "English" || level < 1 || level > 5 {
		return Entry{}, errors.New("incomplete English story metadata")
	}
	s := &StorybookMetadata{Level: level, Narrator: credits["Read by"], Illustrator: credits["Illustrated by"]}
	for _, tag := range storybookTags.FindAllString(body, -1) {
		a := storybookAttributes(tag)
		if strings.HasPrefix(strings.ToLower(tag), "<source") {
			audio := a["src"]
			if strings.HasPrefix(audio, "/audio/en/") {
				audio = storybooksHost + audio
			}
			// Only accept the full English recording for this story, not page snippets.
			id := storybookURL.FindStringSubmatch(link)[1]
			if m := storybookAudio.FindStringSubmatch(audio); m != nil && m[1] == id && m[2] == id {
				if s.AudioURL != "" && s.AudioURL != audio {
					return Entry{}, errors.New("conflicting story recordings")
				}
				s.AudioURL = audio
			}
		}
		if a["rel"] == "license" && storybookLicense.MatchString(a["href"]) {
			if s.LicenseURL != "" && s.LicenseURL != a["href"] {
				return Entry{}, errors.New("conflicting story licenses")
			}
			s.LicenseURL = a["href"]
		}
	}
	key := "storybookscanada:en:" + storybookURL.FindStringSubmatch(link)[1]
	doc := candidate.Document{Title: title, Author: credits["Written by"], Source: "Storybooks Canada", SourceURL: link,
		Level: fmt.Sprintf("Storybooks Canada Level %d", level),
		Candidate: &candidate.Candidate{Version: 1, ID: key, Visibility: "private",
			Work:    &candidate.Work{Title: title, Authors: []string{credits["Written by"]}, Language: "en"},
			Edition: &candidate.Edition{Title: title, Language: "en"}},
	}
	e := Entry{Source: "storybookscanada", SourceURL: link, RetrievedAt: at.UTC(), WorkID: key, EditionID: key, Storybook: s, Document: doc}
	if s.LicenseURL == "" {
		e.Warnings = append(e.Warnings, "missing_source_license")
	}
	if s.AudioURL == "" {
		e.Warnings = append(e.Warnings, "missing_source_audio")
	}
	return e, e.Validate()
}

func (e Entry) validateStorybook() error {
	c, s := e.Document.Candidate, e.Storybook
	m := storybookURL.FindStringSubmatch(e.SourceURL)
	if m == nil || s == nil || s.Level < 1 || s.Level > 5 {
		return errors.New("invalid Storybooks Canada metadata")
	}
	id := "storybookscanada:en:" + m[1]
	if c.ID != id || e.WorkID != id || e.EditionID != id || e.RecordingID != "" || e.Document.SourceURL != e.SourceURL || e.TextURL != "" || e.Document.LegacyURL != "" {
		return errors.New("invalid Storybooks Canada identity or link")
	}
	if s.LicenseURL != "" && !storybookLicense.MatchString(s.LicenseURL) {
		return errors.New("invalid story license link")
	}
	if s.AudioURL != "" {
		a := storybookAudio.FindStringSubmatch(s.AudioURL)
		if a == nil || a[1] != m[1] || a[2] != m[1] {
			return errors.New("invalid story audio link")
		}
	}
	if c.Visibility != "private" || c.Policy.Allowed != nil || len(c.Assets) != 0 || c.CEFR != nil || c.Recording != nil ||
		e.Rank != nil || e.Downloads != nil || e.WindowDays != nil || len(c.Popularity) != 0 ||
		(c.Edition != nil && (c.Edition.EPUBURL != "" || c.Edition.TXTURL != "")) {
		return errors.New("Storybooks Canada discovery accepts private catalog metadata only")
	}
	return nil
}
