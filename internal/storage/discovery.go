package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"lingq_upload/internal/discovery"
)

// ImportDiscovery appends a batch atomically. Candidate, retrieval time,
// measurement window and optional enrichment time identify a snapshot.
func (db *Store) ImportDiscovery(ctx context.Context, entries []discovery.Entry) error {
	if len(entries) == 0 {
		return errors.New("empty discovery batch")
	}
	var sql strings.Builder
	sql.WriteString("BEGIN IMMEDIATE;\n")
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.RetrievedAt = e.RetrievedAt.UTC()
		const format = "2006-01-02T15:04:05.000000000Z"
		enriched := ""
		if e.EnrichedAt != nil {
			utc := e.EnrichedAt.UTC()
			e.EnrichedAt = &utc
			enriched = utc.Format(format)
		}
		if err := e.Validate(); err != nil {
			return fmt.Errorf("invalid discovery entry %d", i+1)
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return fmt.Errorf("cannot encode discovery entry %d", i+1)
		}
		// Fixed precision preserves chronological order across whole and
		// fractional seconds. Send private JSON as hex on stdin, never argv.
		fmt.Fprintf(&sql, "INSERT INTO discovery_history(candidate_id,retrieved_at,enriched_at,entry) "+
			"VALUES(CAST(X'%x' AS TEXT),'%s','%s',CAST(X'%x' AS TEXT));\n",
			e.Document.Candidate.ID, e.RetrievedAt.Format(format), enriched, raw)
	}
	sql.WriteString("COMMIT;")
	if _, err := db.run(ctx, sql.String()); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot import discovery batch, check stable identifiers, retrieval conflicts and database access")
	}
	return nil
}

// Discoveries lists the latest private observation of each candidate, preferring
// the longest window at the same instant. An empty source includes every provider.
func (db *Store) Discoveries(ctx context.Context, source string) ([]discovery.Entry, error) {
	const query = `SELECT entry FROM discovery_history h
WHERE (%[1]d = 0 OR h.source = CAST(X'%[2]x' AS TEXT))
  AND h.snapshot_id = (SELECT snapshot_id FROM discovery_history WHERE candidate_id = h.candidate_id
                       ORDER BY retrieved_at DESC, window_key DESC, enriched_at DESC LIMIT 1)
ORDER BY source, retrieved_at DESC, entry ->> '$.rank' NULLS LAST, candidate_id;`
	return db.discoveryRows(ctx, fmt.Sprintf(query, len(source), source))
}

// DiscoveryHistory returns one candidate's private snapshots, newest first.
func (db *Store) DiscoveryHistory(ctx context.Context, candidateID string) ([]discovery.Entry, error) {
	if candidateID == "" {
		return nil, errors.New("missing discovery candidate ID")
	}
	return db.discoveryRows(ctx, fmt.Sprintf(`SELECT entry FROM discovery_history
WHERE candidate_id=CAST(X'%x' AS TEXT) ORDER BY retrieved_at DESC, window_key DESC, enriched_at DESC;`, candidateID))
}

func (db *Store) discoveryRows(ctx context.Context, sql string) ([]discovery.Entry, error) {
	out, err := db.run(ctx, sql)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot read private discovery records")
	}
	rows := []discovery.Entry{}
	// json.Marshal writes one compact document per line, even for multiline titles.
	if out != "" {
		for _, line := range strings.Split(out, "\n") {
			var e discovery.Entry
			if json.Unmarshal([]byte(line), &e) != nil || e.Validate() != nil {
				return nil, errors.New("invalid private discovery record")
			}
			rows = append(rows, e)
		}
	}
	return rows, nil
}
