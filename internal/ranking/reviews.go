package ranking

import (
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"unicode"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

// LoadReviews reads private pair documents from local operator-selected files.
// Errors intentionally leave filenames and review contents out of diagnostics.
func LoadReviews(paths []string) ([]candidate.Document, error) {
	var reviews []candidate.Document
	for _, name := range paths {
		doc, err := readReview(name)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, doc)
	}
	return reviews, nil
}

func readReview(name string) (candidate.Document, error) {
	const maximum = 64 << 20
	invalid := errors.New("cannot read private pair review")
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maximum {
		return candidate.Document{}, invalid
	}
	f, err := os.Open(name)
	if err != nil {
		return candidate.Document{}, invalid
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return candidate.Document{}, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maximum+1))
	if err != nil || int64(len(data)) != info.Size() {
		return candidate.Document{}, invalid
	}
	doc, err := candidate.Parse(data)
	if err != nil || doc.Candidate == nil {
		return candidate.Document{}, errors.New("invalid pair review metadata")
	}
	return doc, nil
}

// PublicURL restricts clickable report links to public HTTPS catalog pages.
// An imported document can contain other valid URLs, including local sites.
func PublicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") ||
		strings.ContainsAny(u.Path, "\\%?#") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 ||
		strings.TrimSuffix(u.Path, "/") != path.Clean(u.Path) {
		return ""
	}
	if discovery.IsEnglishEReaderBookURL(raw) || discovery.IsStorybooksCanadaURL(raw) {
		return raw
	}
	switch u.Host {
	case "gutenberg.org", "www.gutenberg.org", "librivox.org", "www.librivox.org", "archive.org":
		return raw
	}
	return ""
}
