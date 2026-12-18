package publishing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/downloader"
	"lingq_upload/internal/storage"
)

// Reader binds a discovery row to one current, unambiguous local selection.
type Reader struct {
	ID, Slug, URL, Title, Author string
	Check                        storage.GradedCheck
	Book                         Book
	Headings                     []string
	AudioGap, Conflict           bool
	Storybook                    *discovery.StorybookMetadata
}

// Step returns the only action permitted from this preview.
func (r Reader) Step() string {
	switch {
	case r.Storybook != nil && (r.Storybook.AudioURL == "" || r.Storybook.LicenseURL == "" || r.Storybook.Narrator == ""):
		return ""
	case r.Conflict || r.AudioGap || r.Check.PrivateCourseID > 0 || r.Check.Result == "match":
		return ""
	case r.Book.ID == "":
		return "prepare"
	default:
		return "upload"
	}
}

// Revision binds a single-use form to the reviewed source, check and files.
func (r Reader) Revision() string {
	data, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

const storyPrefix = "storybookscanada-"

func readerSource(slug string) (string, string) {
	if id, story := strings.CutPrefix(slug, storyPrefix); story {
		url := "https://storybookscanada.ca/stories/en/" + id + "/"
		if discovery.IsStorybooksCanadaURL(url) {
			return "storybookscanada", url
		}
	} else if url := "https://english-e-reader.net/book/" + slug; discovery.IsEnglishEReaderBookURL(url) {
		return "englishereader", url
	}
	return "", ""
}

// Reader accepts only an exact graded catalog entry. It never downloads
// media on GET, and never selects a folder using a fuzzy match on its title.
func (s *Service) Reader(ctx context.Context, slug string) (Reader, error) {
	source, url := readerSource(slug)
	if source == "" {
		return Reader{}, os.ErrNotExist
	}
	entries, err := s.db.Discoveries(ctx, source)
	if err != nil {
		return Reader{}, err
	}
	var row Reader
	for _, e := range entries {
		if e.SourceURL == url {
			row = Reader{ID: e.WorkID, Slug: slug, URL: url, Title: e.Document.Title, Author: e.Document.Author, Storybook: e.Storybook}
			break
		}
	}
	if row.ID == "" {
		return Reader{}, os.ErrNotExist
	}
	checks, err := s.db.GradedChecks(ctx)
	if err != nil {
		return Reader{}, err
	}
	if check := checks[url]; check.Title == row.Title {
		row.Check = check
	}
	if row.Step() == "" {
		return row, nil
	}
	books, err := preparedReaders(s.root)
	if err != nil {
		return Reader{}, err
	}
	var found bool
	row.Book, found = books[url]
	if row.Book.ID == "" {
		// Never replace a partial, ambiguous or unrelated local download.
		_, err := os.Lstat(filepath.Join(s.root, slug))
		row.Conflict = found || !os.IsNotExist(err)
		return row, nil
	}
	label := strings.TrimSuffix(row.Book.Title, " - English-e-reader")
	if label != row.Title && label != row.Title+" - "+row.Author {
		row.Conflict = true
		return row, nil
	}
	dir, err := ResolveBook(s.root, row.Book.ID)
	if err != nil {
		row.Conflict = true
		return row, nil
	}
	var meta struct {
		Author    string                       `json:"author"`
		Headings  []string                     `json:"lesson_headings"`
		Storybook *discovery.StorybookMetadata `json:"storybook"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil || len(data) > maxMetadata || json.Unmarshal(data, &meta) != nil ||
		(meta.Author != "" && meta.Author != row.Author) ||
		(row.Storybook != nil && (meta.Storybook == nil || *meta.Storybook != *row.Storybook ||
			row.Book.Tracks != 1 || row.Book.Title != row.Title || meta.Author != row.Author)) {
		row.Conflict = true
		return row, nil
	}
	if err := s.checkTracks(ctx, dir, row.Book.ID); errors.Is(err, ErrAudioGap) {
		row.AudioGap = true
	} else if err != nil {
		return Reader{}, err
	}
	if meta.Headings == nil {
		meta.Headings = make([]string, row.Book.Tracks)
	} else if len(meta.Headings) != row.Book.Tracks {
		row.Conflict = true
		return row, nil
	}
	for i, title := range meta.Headings {
		if title == "" {
			meta.Headings[i] = fmt.Sprintf("Chapter %d", i+1)
		}
	}
	row.Headings = meta.Headings
	return row, nil
}

// StartReader runs either local preparation or an explicitly confirmed private
// upload. The worker revalidates the selection before touching the network.
func (s *Service) StartReader(account int64, row Reader) error {
	target := row.Step()
	if source, url := readerSource(row.Slug); target == "" || source == "" || url != row.URL {
		return errInvalidBook
	}
	if target == "upload" {
		target = "private"
	}
	return s.start(Job{AccountID: account, Target: target, Reader: row.Slug}, row.Book.ID, row.Revision())
}

func (s *Service) prepareReader(ctx context.Context, row Reader) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tmp, err := os.MkdirTemp(s.root, ".incoming-")
	if err != nil {
		return "prepare_failed"
	}
	defer os.RemoveAll(tmp)
	if err := s.prepare(ctx, row, tmp); err != nil {
		return "prepare_failed"
	}
	b, err := inspectBook(tmp, true)
	if err != nil || b.Title != row.Title {
		return "invalid"
	}
	target := filepath.Join(s.root, row.Slug)
	if _, err := os.Lstat(target); !os.IsNotExist(err) || ctx.Err() != nil {
		return "changed"
	}
	if err := os.Rename(tmp, target); err != nil {
		return "prepare_failed"
	}
	return "ready"
}

func (s *Service) downloadReader(ctx context.Context, row Reader, dir string) error {
	script := "prepare_reader.py"
	meta := struct {
		candidate.Document
		Headings  []string                     `json:"lesson_headings,omitempty"`
		Storybook *discovery.StorybookMetadata `json:"storybook,omitempty"`
	}{Document: candidate.Document{Title: row.Title, Author: row.Author, Source: "English-e-reader", SourceURL: row.URL,
		Description: row.Title + " — " + row.Author, Tags: []string{"graded reader"}}}
	if story := row.Storybook; story != nil {
		if err := downloader.FetchStorybookFiles(ctx, row.URL, row.Title, row.Author, *story, dir); err != nil {
			return err
		}
		script = "prepare_storybook.py"
		meta.Storybook = story
		meta.Source = "Storybooks Canada"
		meta.Description += "\nStorybooks Canada · " + row.URL
		if story.Narrator != "" {
			meta.Description += "\nRead by " + story.Narrator
		}
		meta.Description += "\n" + story.LicenseLabel() + " · " + story.LicenseURL
		meta.Tags = []string{"Storybooks Canada", fmt.Sprintf("Storybooks Canada Level %d", story.Level)}
	} else {
		if err := downloader.FetchReaderFiles(ctx, row.URL, dir); err != nil {
			return err
		}
		if !validEPUB(filepath.Join(dir, "book.epub")) {
			return errInvalidBook
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "level.json")); err == nil {
		var level struct {
			Level string `json:"level"`
		}
		if json.Unmarshal(data, &level) != nil {
			return errInvalidBook
		}
		meta.Level = level.Level
	} else if !os.IsNotExist(err) {
		return err
	}
	writeMeta := func() error {
		data, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "metadata.json"), data, 0600)
	}
	if err := writeMeta(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(s.runtime, "venv/bin/python"), "-B", filepath.Join(s.runtime, script), dir)
	cmd.Dir = s.runtime
	cmd.Env = []string{"PATH=/opt/homebrew/bin:/usr/bin:/bin", "PYTHONNOUSERSITE=1", "PYTHON_DOTENV_DISABLED=1", "PYTHONUTF8=1"}
	out, err := cmd.Output()
	var plan struct {
		Chapters int      `json:"chapters"`
		Headings []string `json:"headings"`
	}
	if err != nil || json.Unmarshal(out, &plan) != nil || plan.Chapters != len(plan.Headings) {
		return errInvalidBook
	}
	if row.Storybook != nil {
		if plan.Chapters != 1 || plan.Headings[0] != row.Title {
			return errInvalidBook
		}
		if err := os.Remove(filepath.Join(dir, "story.html")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	b, err := inspectBook(dir, false)
	if err != nil || b.Tracks != plan.Chapters {
		return errInvalidBook
	}
	meta.Headings = plan.Headings
	return writeMeta()
}
