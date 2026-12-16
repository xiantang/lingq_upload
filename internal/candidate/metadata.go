// Package candidate reads versioned discovery records embedded in book metadata.
package candidate

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Document keeps the fields consumed by the existing book uploader.
type Document struct {
	Title       string     `json:"title"`
	Author      string     `json:"author,omitempty"`
	Description string     `json:"description,omitempty"`
	Level       string     `json:"level,omitempty"`
	Tags        []string   `json:"tags,omitempty"`
	Source      string     `json:"source,omitempty"`
	SourceURL   string     `json:"sourceURL,omitempty"`
	LegacyURL   string     `json:"source_url,omitempty"`
	Candidate   *Candidate `json:"candidate,omitempty"`
}

// Candidate identifies one proposed edition and recording. A partial record
// represents missing observations and grants no publishing permission.
type Candidate struct {
	Version     int           `json:"version"`
	ID          string        `json:"id"`
	Visibility  string        `json:"visibility"`
	Territories []string      `json:"territories,omitempty"`
	Work        *Work         `json:"work,omitempty"`
	Edition     *Edition      `json:"edition,omitempty"`
	Recording   *Recording    `json:"recording,omitempty"`
	SourceIDs   *SourceIDs    `json:"source_ids,omitempty"`
	Popularity  []Observation `json:"popularity,omitempty"`
	CEFR        *CEFRRange    `json:"cefr,omitempty"`
	Quality     *Quality      `json:"quality,omitempty"`
	Catalog     Catalog       `json:"catalog"`
	Assets      []Asset       `json:"assets,omitempty"`
	Policy      Policy        `json:"policy"`
}

// Work describes the original, independently of editions and translations.
type Work struct {
	Title       string   `json:"title,omitempty"`
	Authors     []string `json:"authors,omitempty"`
	Language    string   `json:"language,omitempty"`
	PublishedOn string   `json:"published_on,omitempty"`
}

// Edition describes the specific text proposed for use.
type Edition struct {
	Title       string `json:"title,omitempty"`
	Language    string `json:"language,omitempty"`
	PublishedOn string `json:"published_on,omitempty"`
	EPUBURL     string `json:"epub_url,omitempty"`
	TXTURL      string `json:"txt_url,omitempty"`
}

// Recording describes the audiobook, optionally with individual tracks.
type Recording struct {
	Title           string    `json:"title,omitempty"`
	Language        string    `json:"language,omitempty"`
	PublishedOn     string    `json:"published_on,omitempty"`
	Narrators       []string  `json:"narrators,omitempty"`
	DurationSeconds *int64    `json:"duration_seconds,omitempty"`
	Chapters        []Chapter `json:"chapters,omitempty"`
}

// Chapter positions are one-based. A partial list may have gaps.
type Chapter struct {
	Position        int    `json:"position"`
	Title           string `json:"title,omitempty"`
	DurationSeconds *int64 `json:"duration_seconds,omitempty"`
	MP3URL          string `json:"mp3_url,omitempty"`
}

// SourceIDs stores provider identifiers as strings to preserve leading zeroes.
type SourceIDs struct {
	Gutenberg       string `json:"gutenberg,omitempty"`
	LibriVox        string `json:"librivox,omitempty"`
	InternetArchive string `json:"internet_archive,omitempty"`
}

// Observation is a dated provider count. A missing value is unknown.
type Observation struct {
	Source     string `json:"source"`
	Metric     string `json:"metric"`
	ObservedOn string `json:"observed_on"`
	WindowDays *int   `json:"window_days,omitempty"`
	Value      *int64 `json:"value,omitempty"`
}

// CEFRRange holds an inclusive estimate of reading difficulty.
type CEFRRange struct {
	Min string `json:"min"`
	Max string `json:"max"`
}

// Quality holds independent text and audio scores from zero to 100.
type Quality struct {
	Text  *int `json:"text,omitempty"`
	Audio *int `json:"audio,omitempty"`
}

var (
	idPattern       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)
	languagePattern = regexp.MustCompile(`^[a-z]{2,3}(-[a-zA-Z0-9]{2,8})*$`)
	fieldPattern    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ISO 3166-1 alpha-2 codes from the public domain tzdb iso3166.tab.
// https://data.iana.org/time-zones/tzdb/iso3166.tab
var territoryCodes = strings.Fields(`
AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN
BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ
DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL
GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM
JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME
MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP
NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD
SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO
TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW
`)

func validID(id string) bool {
	return idPattern.MatchString(id) && !strings.Contains(id, "..")
}

func validTerritories(territories []string) bool {
	seen := make(map[string]bool)
	for _, t := range territories {
		if !slices.Contains(territoryCodes, t) || seen[t] {
			return false
		}
		seen[t] = true
	}
	return true
}

func validURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(s, " ?#\\") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && port > 0
	}
	return true
}

// Parse checks metadata syntax and values offline. It never fetches URLs,
// reads local assets, evaluates eligibility or changes course visibility.
func Parse(data []byte) (Document, error) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return Document{}, errors.New("invalid metadata JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := checkKeys(dec, 0, false); err != nil {
		return Document{}, err
	}
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return Document{}, errors.New("invalid metadata field or type")
	}
	if strings.TrimSpace(doc.Title) == "" {
		return Document{}, errors.New("metadata requires a title")
	}
	if doc.Candidate != nil {
		for _, ref := range []string{doc.SourceURL, doc.LegacyURL} {
			if ref != "" && !validURL(ref) {
				return Document{}, errors.New("invalid source URL for candidate review")
			}
		}
		if strings.Contains(doc.Source, "://") && !validURL(doc.Source) {
			return Document{}, errors.New("invalid candidate source reference")
		}
		if err := doc.Candidate.validate(); err != nil {
			return Document{}, err
		}
	}
	return doc, nil
}

// UnmarshalJSON rejects unknown candidate fields without imposing a closed
// schema on unrelated top-level metadata from existing providers.
func (c *Candidate) UnmarshalJSON(data []byte) error {
	type record Candidate
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode((*record)(c))
}

// encoding/json accepts repeated object keys and case-insensitive field names.
// Check keys before decoding so a second value cannot replace review data.
func checkKeys(dec *json.Decoder, depth int, strict bool) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if strict && depth == 1 && tok != json.Delim('{') {
		return errors.New("candidate must be an object")
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return nil
	}
	seen := make(map[string]bool)
	for dec.More() {
		childStrict := strict
		if tok == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := key.(string) // json.Valid guarantees string object keys
			if seen[name] {
				return errors.New("duplicate metadata field")
			}
			seen[name] = true
			if strict && !fieldPattern.MatchString(name) {
				return errors.New("invalid candidate field name")
			}
			if depth == 0 {
				for _, field := range []string{"title", "author", "level", "description", "tags", "source", "sourceURL", "source_url", "candidate"} {
					if name != field && strings.EqualFold(name, field) {
						return errors.New("invalid metadata field name")
					}
				}
				childStrict = name == "candidate"
			}
		}
		if err := checkKeys(dec, depth+1, childStrict); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func validPublication(title, language, published string, names []string) bool {
	if (title != "" && strings.TrimSpace(title) == "") ||
		(language != "" && !languagePattern.MatchString(language)) {
		return false
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return false
		}
	}
	if published == "" {
		return true
	}
	layout := time.DateOnly
	if len(published) == 4 {
		layout = "2006"
	}
	t, err := time.Parse(layout, published)
	return err == nil && t.Year() > 0
}

func (c Candidate) validate() error {
	if c.Version != 1 || !validID(c.ID) || (c.Visibility != "private" && c.Visibility != "shared") ||
		!validTerritories(c.Territories) {
		return errors.New("invalid candidate version, id, visibility or territories")
	}
	if w := c.Work; w != nil && !validPublication(w.Title, w.Language, w.PublishedOn, w.Authors) {
		return errors.New("invalid work metadata")
	}
	if e := c.Edition; e != nil && (!validPublication(e.Title, e.Language, e.PublishedOn, nil) ||
		(e.EPUBURL != "" && !validURL(e.EPUBURL)) || (e.TXTURL != "" && !validURL(e.TXTURL))) {
		return errors.New("invalid edition metadata")
	}
	if r := c.Recording; r != nil {
		if !validPublication(r.Title, r.Language, r.PublishedOn, r.Narrators) ||
			(r.DurationSeconds != nil && *r.DurationSeconds < 0) {
			return errors.New("invalid recording metadata")
		}
		last := 0
		for _, ch := range r.Chapters {
			if ch.Position <= last || (ch.DurationSeconds != nil && *ch.DurationSeconds < 0) ||
				(ch.MP3URL != "" && !validURL(ch.MP3URL)) {
				return errors.New("invalid recording chapter or order")
			}
			last = ch.Position
		}
	}
	if ids := c.SourceIDs; ids != nil {
		for _, id := range []string{ids.Gutenberg, ids.LibriVox, ids.InternetArchive} {
			if id != "" && !validID(id) {
				return errors.New("invalid provider id")
			}
		}
	}
	for _, obs := range c.Popularity {
		date, err := time.Parse(time.DateOnly, obs.ObservedOn)
		if err != nil || date.Year() == 0 || !validID(obs.Source) || !validID(obs.Metric) ||
			(obs.Value != nil && *obs.Value < 0) || (obs.WindowDays != nil && *obs.WindowDays <= 0) {
			return errors.New("invalid popularity observation")
		}
	}
	if r := c.CEFR; r != nil {
		levels := map[string]int{"A1": 1, "A2": 2, "B1": 3, "B2": 4, "C1": 5, "C2": 6}
		if levels[r.Min] == 0 || levels[r.Max] < levels[r.Min] {
			return errors.New("invalid CEFR range")
		}
	}
	if q := c.Quality; q != nil {
		for _, score := range []*int{q.Text, q.Audio} {
			if score != nil && (*score < 0 || *score > 100) {
				return errors.New("invalid quality score")
			}
		}
	}
	return validateRights(c)
}
