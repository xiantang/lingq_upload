package discovery

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Match explains a proposed edition and recording pair. Confidence describes
// catalog agreement only. It never certifies alignment or redistribution rights.
type Match struct {
	EditionID   string   `json:"edition_id"`
	RecordingID string   `json:"recording_id"`
	Confidence  string   `json:"confidence"`
	Reasons     []string `json:"reasons"`
	Review      bool     `json:"review"`
}

// Matches compares current provider observations offline. An explicit Gutenberg
// reference takes precedence over all title matches, even if its edition is absent.
func Matches(entries []Entry) []Match {
	byID, byTitle := map[string][]matchInfo{}, map[string][]matchInfo{}
	seen := make(map[string]int)
	for _, e := range entries {
		if e.Source == "librivox" && e.EditionID == "" {
			seen[e.RecordingID]++
		}
		if e.Source != "gutenberg" || e.EditionID == "" || e.RecordingID != "" || e.Document.Candidate == nil {
			continue
		}
		seen[e.EditionID]++
		book := describeForMatch(e)
		if book.gutenberg != "" {
			byID[book.gutenberg] = append(byID[book.gutenberg], book)
		}
		if book.title != "" {
			byTitle[book.title] = append(byTitle[book.title], book)
		}
	}
	out := []Match{}
	for _, e := range entries {
		if e.Source != "librivox" || e.RecordingID == "" || e.EditionID != "" || e.Document.Candidate == nil {
			continue
		}
		audio := describeForMatch(e)
		books := byTitle[audio.title]
		if audio.gutenberg != "" {
			books = byID[audio.gutenberg]
		}
		for _, book := range books {
			// An exact title alone cannot overcome conflicting known authors.
			if audio.gutenberg == "" && len(book.authors) > 0 && len(audio.authors) > 0 &&
				!slices.Equal(book.authors, audio.authors) {
				continue
			}
			// A private import may reuse a provider ID across candidate IDs.
			// Never select an arbitrary observation for that asset.
			if seen[book.id] > 1 || seen[audio.id] > 1 {
				out = append(out, Match{EditionID: book.id, RecordingID: audio.id,
					Confidence: "low", Reasons: []string{"duplicate_provider_id"}, Review: true})
				continue
			}
			out = append(out, comparePair(book, audio, len(books) > 1))
		}
	}
	slices.SortFunc(out, func(a, b Match) int {
		if a.EditionID != b.EditionID {
			return strings.Compare(a.EditionID, b.EditionID)
		}
		return strings.Compare(a.RecordingID, b.RecordingID)
	})
	return slices.CompactFunc(out, func(a, b Match) bool {
		return a.EditionID == b.EditionID && a.RecordingID == b.RecordingID
	})
}

var (
	readingNumber    = regexp.MustCompile(`(?i)\s*\(version\s+[0-9]+\)\s*$`)
	editionSuffix    = regexp.MustCompile(`(?i)\s*(?:\([^()]*\)|\[[^\[\]]*\]|\band other stories)\s*$`)
	shortened        = regexp.MustCompile(`\b(abridged|abridge?ment|adapted|adaptation|retold|retelling|excerpts?|selections?|condensed)\b`)
	translated       = regexp.MustCompile(`\b(translated|translation|translator|trans)\b`)
	collection       = regexp.MustCompile(`\b(collection|anthology|collected|other stories|complete works)\b`)
	editionNote      = regexp.MustCompile(`\b(edition|vol|volume|part|revised|illustrated)\b`)
	matchPunctuation = strings.NewReplacer("’", "", "'", "", "&", " and ")
)

type matchInfo struct {
	id, gutenberg, title, language     string
	authors                            []string
	shortened, translation, collection bool
	notes, uncertain, conflictingID    bool
}

func matchWords(s string) string {
	s = strings.ToLower(matchPunctuation.Replace(s))
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

// Catalogs sometimes expand a given name in parentheses. Discard that
// expansion only when every word agrees with the displayed name or initial.
func authorName(raw string) string {
	if last, first, ok := strings.Cut(raw, ","); ok {
		if short, expanded, ok := strings.Cut(first, " ("); ok && strings.HasSuffix(expanded, ")") {
			a, b := strings.Fields(matchWords(short)), strings.Fields(matchWords(expanded))
			agree := len(a) > 0 && len(a) == len(b)
			for i := 0; agree && i < len(a); i++ {
				agree = a[i] == b[i] || (len(a[i]) == 1 && strings.HasPrefix(b[i], a[i]))
			}
			if agree {
				first = short
			}
		}
		raw = first + " " + last
	}
	name := matchWords(raw)
	if strings.Count(name, " ") >= 2 {
		name = strings.TrimPrefix(name, "sir ")
	}
	return name
}

func describeForMatch(e Entry) matchInfo {
	c := e.Document.Candidate
	info := matchInfo{id: e.EditionID}
	if c.SourceIDs != nil {
		info.gutenberg = c.SourceIDs.Gutenberg
	}
	title := e.Document.Title
	if c.Work != nil {
		if c.Work.Title != "" {
			title = c.Work.Title
		}
		for _, author := range c.Work.Authors {
			name := authorName(author)
			switch name {
			case "", "anonymous", "unknown", "various", "various authors":
				info.uncertain = true
			default:
				info.authors = append(info.authors, name)
			}
		}
		slices.Sort(info.authors)
	}
	var specific, language string
	if e.Source == "librivox" {
		info.id = e.RecordingID
		if m := lvTextPath.FindStringSubmatch(lvURL(e.TextURL)); m != nil {
			info.conflictingID = info.gutenberg != "" && info.gutenberg != m[1]
			info.gutenberg = m[1]
		}
		if id, ok := strings.CutPrefix(e.RecordingID, "librivox:"); ok && c.SourceIDs != nil &&
			c.SourceIDs.LibriVox != "" && c.SourceIDs.LibriVox != id {
			info.conflictingID = true
		}
		if c.Recording != nil {
			specific, language = c.Recording.Title, c.Recording.Language
		}
	} else {
		if id, ok := strings.CutPrefix(e.EditionID, "gutenberg:"); ok {
			info.conflictingID = info.gutenberg != "" && info.gutenberg != id
			info.gutenberg = id
		}
		if c.Edition != nil {
			specific, language = c.Edition.Title, c.Edition.Language
		}
	}
	if specific == "" {
		specific = title
	}
	// A LibriVox project number identifies an alternate reading. Other
	// qualifiers may identify a different edition, translator or selection.
	if e.Source == "librivox" {
		specific = readingNumber.ReplaceAllString(specific, "")
		title = readingNumber.ReplaceAllString(title, "")
	}
	info.language, _, _ = strings.Cut(language, "-")
	if c.Work != nil && c.Work.Language != "" && info.language != "" {
		base, _, _ := strings.Cut(c.Work.Language, "-")
		info.translation = base != info.language
	}
	base := editionSuffix.ReplaceAllString(specific, "")
	info.title = matchWords(base)
	details := matchWords(title + " " + specific + " " + e.Document.Title + " " +
		e.Document.Description + " " + strings.Join(e.Document.Tags, " "))
	info.shortened = shortened.MatchString(details)
	info.translation = info.translation || translated.MatchString(details)
	info.collection = collection.MatchString(details)
	info.notes = base != specific || info.title != matchWords(title) || editionNote.MatchString(details)
	info.uncertain = info.uncertain || slices.Contains(e.Warnings, pgUnverified) || slices.Contains(e.Warnings, "missing_title")
	return info
}

func comparePair(book, audio matchInfo, ambiguous bool) Match {
	m := Match{EditionID: book.id, RecordingID: audio.id, Confidence: "high"}
	if audio.gutenberg != "" {
		m.Reasons = append(m.Reasons, "gutenberg_reference")
	} else {
		m.Confidence = "medium"
		m.Reasons = append(m.Reasons, "no_gutenberg_reference")
	}
	flag := func(reason string) {
		m.Confidence = "low"
		m.Reasons = append(m.Reasons, reason)
	}
	if audio.conflictingID || book.conflictingID {
		flag("conflicting_reference")
	}
	if ambiguous {
		flag("multiple_editions")
	}
	// LibriVox omits leading articles for some English projects. Only
	// accept that difference when the recording cites this exact book.
	if audio.gutenberg != "" && book.language == "en" && audio.language == "en" && audio.title != "" &&
		(book.title == "the "+audio.title || book.title == "an "+audio.title || book.title == "a "+audio.title) {
		m.Reasons = append(m.Reasons, "leading_article_omitted")
	} else if book.title == "" || book.title != audio.title {
		flag("title_mismatch")
	} else {
		m.Reasons = append(m.Reasons, "title_match")
	}
	switch {
	case len(book.authors) == 0 || len(audio.authors) == 0:
		flag("authors_unknown")
	case !slices.Equal(book.authors, audio.authors):
		flag("authors_mismatch")
	default:
		m.Reasons = append(m.Reasons, "authors_match")
	}
	switch {
	case book.language == "" || audio.language == "":
		flag("language_unknown")
	case book.language != audio.language:
		flag("language_mismatch")
	default:
		m.Reasons = append(m.Reasons, "language_match")
	}
	if book.uncertain || audio.uncertain {
		flag("unverified_metadata")
	}
	if book.shortened || audio.shortened {
		flag("abridgment_or_adaptation")
	}
	if book.translation || audio.translation {
		flag("translation")
	}
	if book.collection || audio.collection {
		flag("collection")
	}
	if book.notes || audio.notes {
		flag("edition_notes")
	}
	m.Review = m.Confidence != "high"
	return m
}
