// Package difficulty estimates the reading difficulty of English plain text.
// Its versioned rules are intended for triage before human review.
package difficulty

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lingq_upload/internal/candidate"
)

const sampleLimit = 2000

var (
	token      = regexp.MustCompile(`\p{Latin}+(?:['’]\p{Latin}+)*|[.!?…]+`)
	archaic    = strings.Fields("thou thee thy thine ye hast hath dost doth shalt wilt whence whither ere nay prithee forsooth behold henceforth")
	connectors = strings.Fields("although because unless whereas while whether whom whose which whenever wherever notwithstanding")
	levels     = strings.Fields("A1 A2 B1 B2 C1 C2")
)

// Report preserves the estimate even if a reviewer selects a different range.
type Report struct {
	Method       string              `json:"method"`
	TextSHA256   string              `json:"text_sha256"`
	Words        int                 `json:"words"`
	Sentences    int                 `json:"sentences"`
	LongWords    int                 `json:"long_words"`
	ArchaicWords int                 `json:"archaic_words"`
	Connectors   int                 `json:"connectors"`
	Examples     []string            `json:"examples"`
	Flags        []string            `json:"flags"`
	Confidence   string              `json:"confidence"`
	Estimate     candidate.CEFRRange `json:"estimate"`
	CEFR         candidate.CEFRRange `json:"cefr"`
	Override     *Override           `json:"override,omitempty"`
}

// Override records the reviewer's judgment for one exact input file.
type Override struct {
	TextSHA256 string `json:"text_sha256"`
	Min        string `json:"min"`
	Max        string `json:"max"`
	ReviewedOn string `json:"reviewed_on"`
	Reviewer   string `json:"reviewer"`
	Reason     string `json:"reason"`
}

// Apply checks a manual judgment against the current text and review date.
func (r *Report) Apply(o Override, now time.Time) error {
	lo, hi := slices.Index(levels, o.Min), slices.Index(levels, o.Max)
	date, err := time.Parse(time.DateOnly, o.ReviewedOn)
	today := now.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
	if lo < 0 || hi < lo || err != nil || date.Year() == 0 || now.IsZero() || o.ReviewedOn > today ||
		o.TextSHA256 == "" || o.TextSHA256 != r.TextSHA256 ||
		strings.TrimSpace(o.Reviewer) == "" || strings.TrimSpace(o.Reason) == "" {
		return errors.New("override requires the matching text digest, ordered CEFR levels, reviewer, valid review date and reason")
	}
	r.Override = &o
	r.CEFR = candidate.CEFRRange{Min: o.Min, Max: o.Max}
	return nil
}

// Estimate examines up to the first 2,000 words of the supplied passage.
// Examples contain at most three individual words, never whole sentences.
func Estimate(text []byte) (Report, error) {
	if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
		return Report{}, errors.New("expected UTF-8 plain text")
	}
	r := Report{Method: "english-v1", TextSHA256: fmt.Sprintf("%x", sha256.Sum256(text)),
		Examples: []string{}, Flags: []string{}, Confidence: "moderate"}
	current, short := 0, 0
	finish := func() {
		if current > 0 {
			r.Sentences++
			if current <= 4 {
				short++
			}
			current = 0
		}
	}
	for r.Words < sampleLimit {
		span := token.FindIndex(text)
		if span == nil {
			break
		}
		word := strings.ToLower(string(text[span[0]:span[1]]))
		text = text[span[1]:]
		if strings.ContainsAny(word, ".!?…") {
			finish()
			continue
		}
		r.Words++
		current++
		length := utf8.RuneCountInString(word) - strings.Count(word, "'") - strings.Count(word, "’")
		old := slices.Contains(archaic, word)
		link := slices.Contains(connectors, word)
		if old {
			r.ArchaicWords++
		}
		if link {
			r.Connectors++
		}
		if length >= 8 {
			r.LongWords++
		}
		if (old || link || length >= 8) && length <= 18 && len(r.Examples) < 3 && !slices.Contains(r.Examples, word) {
			r.Examples = append(r.Examples, word)
		}
	}
	finish()
	if r.Words == 0 {
		return Report{}, errors.New("no English words found")
	}
	if r.Words < 100 || r.Sentences < 5 {
		r.Confidence = "low"
		r.Flags = append(r.Flags, "limited_sample")
	}
	if r.Sentences >= 3 && short*2 >= r.Sentences {
		r.Confidence = "low"
		r.Flags = append(r.Flags, "short_turns_or_fragments")
	}

	points := 0
	for _, limit := range []int{8, 15, 23} {
		if r.Words > limit*r.Sentences {
			points++
		}
	}
	if points >= 2 {
		r.Flags = append(r.Flags, "long_sentences")
	}
	for _, limit := range []int{5, 12, 20} {
		if 100*r.LongWords >= limit*r.Words {
			points++
		}
	}
	if 100*r.LongWords >= 12*r.Words {
		r.Flags = append(r.Flags, "dense_vocabulary")
	}
	if 2*r.Connectors >= r.Sentences {
		points++
	}
	if r.ArchaicWords >= 2 && 100*r.ArchaicWords >= r.Words {
		points = max(4, points+2)
		r.Flags = append(r.Flags, "archaic_language")
	}
	// 0, 1, 2–3, 4–5 and 6+ map to consecutive two-level bands.
	band := 0
	for _, threshold := range []int{1, 2, 4, 6} {
		if points >= threshold {
			band++
		}
	}
	r.Estimate = candidate.CEFRRange{Min: levels[band], Max: levels[band+1]}
	r.CEFR = r.Estimate
	return r, nil
}
