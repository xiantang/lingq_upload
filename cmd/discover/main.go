// Command discover collects public catalog metadata for private review.
// It does not request lesson data, download media or publish to LingQ.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"lingq_upload/internal/discovery"
	"lingq_upload/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, &http.Client{}, time.Now().UTC()); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

const usage = "usage: discover gutenberg|librivox|englishereader|storybookscanada|archive|import|list|history|metadata|match|pair|rank [flags]"

func run(ctx context.Context, args []string, out io.Writer, client *http.Client, now time.Time) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	command := args[0]
	flags := flag.NewFlagSet("discover "+command, flag.ContinueOnError)
	var dbPath, file, title, source, id, retrieved string
	var edition, recording string
	var reviews []string
	var all bool
	var limit, days int
	var offline bool
	switch command {
	case "gutenberg":
		flags.StringVar(&file, "file", "", "saved Top 100 HTML page (omit to use the public OPDS feed)")
		flags.IntVar(&days, "days", 0, "saved chart window in days (1, 7 or 30)")
		flags.BoolVar(&offline, "offline", false, "read the saved chart without network enrichment")
		flags.StringVar(&retrieved, "retrieved", "", "saved chart retrieval time in RFC3339 (default file modification time)")
		flags.IntVar(&limit, "limit", 0, "maximum books, 1-100 (default 5 online or 100 offline)")
	case "storybookscanada":
		flags.IntVar(&limit, "limit", 40, "maximum English stories, 1-100")
	case "englishereader":
		flags.StringVar(&file, "file", "", "read a saved English e-Reader sitemap XML offline")
		flags.IntVar(&limit, "limit", 100, "maximum graded books, 1-100")
	case "librivox":
		flags.StringVar(&title, "title", "", "English audiobook title prefix")
		flags.IntVar(&limit, "limit", 10, "maximum English recordings, 1-100")
	case "import":
		flags.StringVar(&file, "file", "", "JSON array from a prior discovery command")
	case "list":
		flags.StringVar(&source, "source", "", "gutenberg, librivox, englishereader or storybookscanada (default all)")
	case "history", "metadata":
		flags.StringVar(&id, "id", "", "stable candidate ID")
	case "archive":
		flags.StringVar(&id, "id", "", "LibriVox candidate ID")
		flags.BoolVar(&all, "all", false, "refresh all saved LibriVox projects")
	case "match":
	case "pair":
		flags.StringVar(&edition, "edition", "", "Gutenberg edition ID")
		flags.StringVar(&recording, "recording", "", "LibriVox recording ID")
	case "rank":
		flags.Func("review", "path to a reviewed pair document (repeatable)", func(path string) error {
			reviews = append(reviews, path)
			return nil
		})
	default:
		return errors.New(usage)
	}
	fetching := command == "gutenberg" || command == "librivox" || discovery.IsGradedSource(command)
	if fetching {
		flags.StringVar(&dbPath, "db", "", "also save results to this SQLite database")
	} else {
		flags.StringVar(&dbPath, "db", ".lingq/analytics.sqlite", "local SQLite database")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if fetching {
		limitSet := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "limit" {
				limitSet = true
			}
		})
		if !limitSet && command == "gutenberg" {
			limit = 5
			if offline {
				limit = 100
			}
		}
		if limit < 1 || limit > 100 {
			return errors.New("-limit must be between 1 and 100")
		}
	} else if dbPath == "" {
		return errors.New("empty database path")
	}

	var entries []discovery.Entry
	var err error
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	switch command {
	case "gutenberg":
		var html []byte
		at := now.UTC()
		if file == "" {
			if days != 0 || offline || retrieved != "" {
				return errors.New("-days, -retrieved and -offline require a saved -file")
			}
		} else {
			if days != 1 && days != 7 && days != 30 {
				return errors.New("choose -days 1, 7 or 30 for a saved chart")
			}
			html, at, err = readFile(file)
			if err != nil {
				return err
			}
			if retrieved != "" {
				at, err = time.Parse(time.RFC3339, retrieved)
				if err != nil || at.IsZero() {
					return errors.New("invalid -retrieved time, expected RFC3339")
				}
			}
			if offline {
				client = nil
			} else if at.After(now) {
				return errors.New("saved chart time is in the future")
			}
		}
		entries, err = discovery.Gutenberg(ctx, client, html, days, limit, at.UTC())
		if file != "" && !offline {
			enriched := now.UTC()
			for i := range entries {
				entries[i].EnrichedAt = &enriched
			}
		}
	case "storybookscanada":
		entries, err = discovery.StorybooksCanada(ctx, client, limit, now.UTC())
	case "englishereader":
		var xmlData []byte
		at := now.UTC()
		if file != "" {
			xmlData, at, err = readFile(file)
			if err != nil {
				return err
			}
			client = nil
		}
		entries, err = discovery.EnglishEReader(ctx, client, xmlData, limit, at.UTC())
	case "librivox":
		if strings.TrimSpace(title) == "" {
			return errors.New("provide a -title prefix")
		}
		entries, err = discovery.SearchLibriVox(ctx, client, title, limit, now.UTC())
	case "import":
		if file == "" {
			return errors.New("import requires -file")
		}
		data, _, readErr := readFile(file)
		if readErr != nil {
			return readErr
		}
		entries, err = discovery.ParseEntries(data)
	case "archive":
		entries, err = refreshArchive(ctx, dbPath, id, all, client, now)
	case "match", "pair", "rank":
		db, err := storage.OpenReadOnly(ctx, dbPath)
		if err != nil {
			return err
		}
		rows, err := db.Discoveries(ctx, "")
		if err != nil {
			return err
		}
		return report(enc, command, rows, edition, recording, reviews, now)
	default:
		if command != "list" && strings.TrimSpace(id) == "" {
			return errors.New("provide an -id")
		}
		if source != "" && source != "gutenberg" && source != "librivox" && !discovery.IsGradedSource(source) {
			return errors.New("unknown source")
		}
		db, openErr := storage.OpenReadOnly(ctx, dbPath)
		if openErr != nil {
			return openErr
		}
		if command == "list" {
			entries, err = db.Discoveries(ctx, source)
		} else {
			entries, err = db.DiscoveryHistory(ctx, id)
			if err == nil && command == "metadata" {
				if len(entries) == 0 {
					return errors.New("unknown candidate")
				}
				return enc.Encode(entries[0].Document)
			}
		}
	}
	if err != nil {
		return err
	}
	if entries == nil {
		entries = []discovery.Entry{}
	}
	if fetching || command == "import" || command == "archive" {
		for i := range entries {
			if err := entries[i].Validate(); err != nil {
				return fmt.Errorf("invalid result %d: %w", i+1, err)
			}
		}
		if dbPath != "" && len(entries) > 0 {
			db, err := storage.Open(ctx, dbPath)
			if err != nil {
				return err
			}
			if err := db.ImportDiscovery(ctx, entries); err != nil {
				return err
			}
		}
	}
	if command == "import" || command == "archive" {
		return enc.Encode(map[string]int{"processed": len(entries)})
	}
	return enc.Encode(entries)
}

// Refresh from one snapshot and commit only after every requested lookup succeeds.
func refreshArchive(ctx context.Context, path, id string, all bool, client *http.Client, now time.Time) ([]discovery.Entry, error) {
	if all == (id != "") {
		return nil, errors.New("choose one of -id or -all")
	}
	db, err := storage.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	rows, err := db.Discoveries(ctx, "librivox")
	if err != nil {
		return nil, err
	}
	var updates []discovery.Entry
	for _, row := range rows {
		if row.RecordingID == "" || row.EditionID != "" || (!all && row.Document.Candidate.ID != id) {
			continue
		}
		if len(updates) > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		// A later LibriVox sync must supersede this batch even when it
		// commits during a rate-limit delay between lookups.
		fresh, err := discovery.Archive(ctx, client, row, now)
		if err != nil {
			return nil, err
		}
		updates = append(updates, fresh)
	}
	if len(updates) == 0 {
		return nil, errors.New("no matching LibriVox recording")
	}
	return updates, nil
}

func readFile(path string) ([]byte, time.Time, error) {
	const maximum = 64 << 20
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, errors.New("cannot open discovery input")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > maximum {
		return nil, time.Time{}, errors.New("expected a nonempty discovery file up to 64 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, maximum+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, time.Time{}, errors.New("incomplete discovery input")
	}
	return data, st.ModTime().UTC(), nil
}
