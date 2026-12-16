package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
)

func discoveryExample(id string) discovery.Entry {
	zero := int64(0)
	return discovery.Entry{
		Source: "librivox", SourceURL: "https://example.org/book",
		RetrievedAt: time.Date(2026, 1, 1, 10, 0, 0, 0, time.FixedZone("SGT", 8*3600)),
		WorkID:      "work:1", EditionID: "edition:1", RecordingID: "audio:" + id,
		Document: candidate.Document{
			Title: "A Reader's Tale\n.quit",
			Candidate: &candidate.Candidate{
				Version: 1, ID: "candidate:" + id, Visibility: "private",
				Work:      &candidate.Work{Title: "A Reader's Tale"},
				Recording: &candidate.Recording{Title: "Reading " + id},
				Popularity: []candidate.Observation{{
					Source: "archive", Metric: "plays", ObservedOn: "2026-01-01", Value: &zero,
				}},
				Assets: []candidate.Asset{{Kind: "audio", Evidence: []candidate.Evidence{{
					URL: "https://example.org/license", Terms: "Private evidence", Reviewer: "Reviewer",
				}}}},
			},
		},
	}
}

func TestDiscoveryRefresh(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	original, other := discoveryExample("11"), discoveryExample("12")
	refresh := discoveryExample("11")
	refresh.RetrievedAt = refresh.RetrievedAt.UTC().Add(time.Nanosecond)
	refresh.Document.Title = "Updated title"
	refresh.Document.Candidate.Assets = nil
	refresh.Document.Candidate.Popularity[0].Value = nil
	// Reorder times and retry both in one batch and across calls.
	for i := 0; i < 2; i++ {
		if err := db.ImportDiscovery(ctx, []discovery.Entry{refresh, original, other, original}); err != nil {
			t.Fatal(err)
		}
	}
	replay := discoveryExample("11")
	replay.RetrievedAt = replay.RetrievedAt.UTC()
	if err := db.ImportDiscovery(ctx, []discovery.Entry{replay}); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reader.Discoveries(ctx, "librivox")
	if err != nil || len(rows) != 2 || rows[0].Document.Title != refresh.Document.Title ||
		rows[0].Document.Candidate.Assets != nil || rows[1].RecordingID != other.RecordingID {
		t.Fatalf("incorrect current observations: %+v %v", rows, err)
	}
	h, err := reader.DiscoveryHistory(ctx, original.Document.Candidate.ID)
	if err != nil || len(h) != 2 || !h[0].RetrievedAt.Equal(refresh.RetrievedAt) ||
		!h[1].RetrievedAt.Equal(original.RetrievedAt) || h[1].Document.Title != original.Document.Title ||
		h[1].Document.Candidate.Assets[0].Evidence[0].Terms != "Private evidence" {
		t.Fatalf("history mismatch: %+v %v", h, err)
	}
	checkSQL(t, db, "SELECT count(*) FROM discovery_works; SELECT count(*) FROM discovery_editions; SELECT count(*) FROM discovery_recordings;", "1\n1\n2")
	checkSQL(t, db, "SELECT first_seen_at,last_seen_at FROM discovery_works;", "2026-01-01T02:00:00.000000000Z|2026-01-01T02:00:00.000000001Z")
	checkSQL(t, db, "SELECT count(*),count(value),sum(value) FROM discovery_metrics;", "3|2|0")
	checkSQL(t, db, "SELECT count(*) FROM discovery_rights; SELECT count(*) FROM approvals; PRAGMA foreign_key_check;", "2\n0")
	for _, source := range []string{"gutenberg", "' OR 1=1 --"} {
		if rows, err := reader.Discoveries(ctx, source); err != nil || len(rows) != 0 {
			t.Fatalf("source filter: %v %v", rows, err)
		}
	}
	if err := reader.ImportDiscovery(ctx, []discovery.Entry{discoveryExample("13")}); err == nil {
		t.Fatal("read-only import succeeded")
	}
}

func TestDiscoveryRollback(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if err := db.ImportDiscovery(ctx, []discovery.Entry{discoveryExample("1")}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*discovery.Entry){
		"conflicting retry": func(e *discovery.Entry) { e.Document.Title = "Private conflict" },
		"remapped candidate": func(e *discovery.Entry) {
			e.RetrievedAt = e.RetrievedAt.Add(time.Hour)
			e.RecordingID = "audio:3"
		},
		"dropped edition": func(e *discovery.Entry) {
			e.RetrievedAt = e.RetrievedAt.Add(time.Hour)
			e.EditionID = ""
		},
		"remapped edition": func(e *discovery.Entry) {
			e.Document.Candidate.ID, e.WorkID, e.RecordingID = "candidate:3", "work:2", "audio:3"
		},
		"remapped recording": func(e *discovery.Entry) {
			e.Document.Candidate.ID, e.WorkID, e.EditionID = "candidate:3", "work:2", "edition:2"
		},
		"invalid metadata": func(e *discovery.Entry) { e.Document.Candidate = nil },
	} {
		t.Run(name, func(t *testing.T) {
			bad := discoveryExample("1")
			change(&bad)
			err := db.ImportDiscovery(ctx, []discovery.Entry{discoveryExample("2"), bad})
			if err == nil || strings.Contains(err.Error(), "Private") {
				t.Fatalf("expected a redacted import error: %v", err)
			}
			checkSQL(t, db, "SELECT count(*) FROM discovery_recordings; SELECT count(*) FROM discovery_history; SELECT count(*) FROM discovery_works;", "1\n1\n1")
		})
	}
	for _, sql := range []string{
		"UPDATE discovery_history SET entry = entry;",
		"DELETE FROM discovery_history;",
		"INSERT OR REPLACE INTO discovery_history SELECT NULL,candidate_id,retrieved_at,enriched_at,json_set(entry,'$.metadata.title','replacement') FROM discovery_history;",
		"INSERT OR REPLACE INTO discovery_history SELECT snapshot_id,candidate_id,'later',enriched_at,entry FROM discovery_history;",
	} {
		if _, err := db.run(ctx, sql); err == nil {
			t.Fatal("rewrote discovery history")
		}
	}
}

func TestDiscoveryWindows(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	entries := []discovery.Entry{}
	for _, days := range []int{1, 30, 0, 7} {
		days := days
		e := discoveryExample("1")
		e.Source, e.RecordingID, e.Document.Candidate.Recording = "gutenberg", "", nil
		if days > 0 {
			e.WindowDays = &days
			e.Document.Candidate.Popularity[0].WindowDays = &days
		}
		entries = append(entries, e)
	}
	if err := db.ImportDiscovery(ctx, entries); err != nil {
		t.Fatal(err)
	}
	current, err := db.Discoveries(ctx, "")
	if err != nil || len(current) != 1 || *current[0].WindowDays != 30 {
		t.Fatalf("latest window: %v %v", current, err)
	}
	history, err := db.DiscoveryHistory(ctx, "candidate:1")
	if err != nil || len(history) != 4 || *history[0].WindowDays != 30 || *history[1].WindowDays != 7 ||
		*history[2].WindowDays != 1 || history[3].WindowDays != nil {
		t.Fatalf("window order: %v %v", history, err)
	}
	entries[1].Document.Title = "Conflict"
	if err = db.ImportDiscovery(ctx, entries); err == nil {
		t.Fatal("conflicting chart replay accepted")
	}
}

func TestDiscoveryEnrichment(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	days, rank := 7, 3
	count := int64(20)
	chart := func() discovery.Entry {
		e := discoveryExample("1")
		e.Source, e.RecordingID, e.Document.Candidate.Recording = "gutenberg", "", nil
		e.Rank, e.WindowDays, e.Downloads = &rank, &days, &count
		e.Document.Candidate.Popularity[0] = candidate.Observation{
			Source: "gutenberg", Metric: "downloads", ObservedOn: "2026-01-01", WindowDays: &days, Value: &count,
		}
		return e
	}
	original, first, latest := chart(), chart(), chart()
	a := original.RetrievedAt.Add(time.Hour)
	b := a.Add(time.Nanosecond)
	first.EnrichedAt, latest.EnrichedAt = &a, &b
	first.Document.Title, latest.Document.Title = "First", "Latest"
	for _, e := range []discovery.Entry{original, latest, first, latest, original} {
		if err := db.ImportDiscovery(ctx, []discovery.Entry{e}); err != nil {
			t.Fatal(err)
		}
	}
	history, err := db.DiscoveryHistory(ctx, original.Document.Candidate.ID)
	if err != nil || len(history) != 3 || history[0].Document.Title != "Latest" ||
		history[1].Document.Title != "First" || history[2].EnrichedAt != nil {
		t.Fatalf("unexpected enriched history: %+v %v", history, err)
	}
	current, err := db.Discoveries(ctx, "")
	if err != nil || len(current) != 1 || current[0].Document.Title != "Latest" {
		t.Fatalf("latest missing: %+v %v", current, err)
	}
	for _, change := range []func(*discovery.Entry){
		func(e *discovery.Entry) { e.Rank = nil },
		func(e *discovery.Entry) { e.Downloads, e.Document.Candidate.Popularity[0].Value = nil, nil },
		func(e *discovery.Entry) { e.Document.Candidate.Popularity = nil },
	} {
		bad := chart()
		at := b.Add(time.Hour)
		bad.EnrichedAt = &at
		change(&bad)
		if err := db.ImportDiscovery(ctx, []discovery.Entry{bad}); err == nil {
			t.Fatal("enrichment changed a chart measurement")
		}
	}
	checkSQL(t, db, "SELECT count(*),sum(value) FROM discovery_metrics; SELECT count(*) FROM discovery_history;", "1|20\n3")
}

func TestDiscoveryUpgrade(t *testing.T) {
	ctx := context.Background()
	db := &Store{path: filepath.Join(t.TempDir(), "legacy.sqlite")}
	files, err := scripts.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files[:14] {
		sql, err := scripts.ReadFile("migrations/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		checkSQL(t, db, string(sql), "")
	}
	checkSQL(t, db, "PRAGMA user_version=14;", "")
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		db, err = Open(ctx, db.path)
		if err != nil {
			t.Fatal(err)
		}
		e := discoveryExample("1")
		e.Source, e.RecordingID, e.Document.Candidate.Recording = "gutenberg", "", nil
		if err := db.ImportDiscovery(ctx, []discovery.Entry{e}); err != nil {
			t.Fatal(err)
		}
	}
	checkSQL(t, db, "SELECT count(*) FROM courses; SELECT count(*) FROM discovery_history; SELECT count(*) FROM discovery_recordings; PRAGMA integrity_check;", "1\n1\n0\nok")
}
