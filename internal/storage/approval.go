package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Approval records a human decision about a private, immutable candidate snapshot.
type Approval struct {
	ID          int64           `json:"id"`
	AccountID   int64           `json:"account_id"`
	CandidateID string          `json:"candidate_id"`
	Revision    string          `json:"revision"`
	Decision    string          `json:"decision"`
	Reviewer    string          `json:"reviewer"`
	Reason      string          `json:"reason"`
	RecordedAt  string          `json:"recorded_at"`
	Snapshot    json.RawMessage `json:"snapshot"`
}

func validApprovalKey(accountID int64, candidateID string) bool {
	return accountID > 0 && candidateID != "" && strings.TrimSpace(candidateID) == candidateID &&
		utf8.ValidString(candidateID) && strings.IndexFunc(candidateID, unicode.IsControl) < 0
}

func (a Approval) validate() error {
	if !validApprovalKey(a.AccountID, a.CandidateID) {
		return errors.New("invalid approval account or candidate")
	}
	if a.Decision != "approve" && a.Decision != "revoke" {
		return errors.New("invalid approval decision")
	}
	for _, field := range []string{a.Reviewer, a.Reason} {
		if !utf8.ValidString(field) || strings.TrimSpace(field) == "" || strings.ContainsRune(field, 0) {
			return errors.New("approval requires a reviewer and reason")
		}
	}
	if !utf8.Valid(a.Snapshot) || !json.Valid(a.Snapshot) || bytes.TrimSpace(a.Snapshot)[0] != '{' {
		return errors.New("invalid approval snapshot")
	}
	if a.Revision != fmt.Sprintf("%x", sha256.Sum256(a.Snapshot)) {
		return errors.New("approval revision does not match snapshot")
	}
	return nil
}

// RecordApproval appends a decision if previousID is still the latest event
// for the candidate, or zero for its first decision. A revocation uses the
// previously approved snapshot even if the current candidate has changed.
func (db *Store) RecordApproval(ctx context.Context, a Approval, previousID int64) error {
	if previousID < 0 {
		return errors.New("invalid previous approval ID")
	}
	if err := a.validate(); err != nil {
		return err
	}
	// Encode user text as hex so SQL punctuation and SQLite shell commands
	// are inert. Hold the write lock across both the guard and the insert.
	const query = `BEGIN IMMEDIATE;
WITH latest AS (
    SELECT id, decision, revision FROM approvals
    WHERE account_id=%[1]d AND candidate_id=CAST(X'%[2]x' AS TEXT)
    ORDER BY id DESC LIMIT 1
)
INSERT INTO approvals(account_id,candidate_id,revision,decision,reviewer,reason,snapshot)
SELECT %[1]d, CAST(X'%[2]x' AS TEXT), '%[3]s', '%[4]s',
       CAST(X'%[5]x' AS TEXT), CAST(X'%[6]x' AS TEXT), CAST(X'%[7]x' AS TEXT)
WHERE coalesce((SELECT id FROM latest),0)=%[8]d
  AND ('%[4]s'='approve' OR EXISTS (
      SELECT 1 FROM latest WHERE decision='approve' AND revision='%[3]s'
  ));
SELECT changes();
COMMIT;`
	changed, err := db.run(ctx, fmt.Sprintf(query, a.AccountID, a.CandidateID, a.Revision,
		a.Decision, a.Reviewer, a.Reason, a.Snapshot, previousID))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot record private approval")
	}
	if changed != "1" {
		return errors.New("approval changed or no matching approval to revoke, refresh the review")
	}
	return nil
}

// ApprovalHistory returns private decisions newest first. Validate the stored
// digest on read, before callers rely on any decision.
func (db *Store) ApprovalHistory(ctx context.Context, accountID int64, candidateID string) ([]Approval, error) {
	if !validApprovalKey(accountID, candidateID) {
		return nil, errors.New("invalid approval account or candidate")
	}
	// Returning the snapshot as a string preserves its original whitespace
	// and escape sequences through SQLite's JSON encoder.
	const query = `SELECT json_group_array(json_object(
    'id',id,'account_id',account_id,'candidate_id',candidate_id,'revision',revision,
    'decision',decision,'reviewer',reviewer,'reason',reason,'recorded_at',recorded_at,
    'raw_snapshot',snapshot
)) FROM (
    SELECT * FROM approvals WHERE account_id=%d AND candidate_id=CAST(X'%x' AS TEXT)
    ORDER BY id DESC
);`
	raw, err := db.run(ctx, fmt.Sprintf(query, accountID, candidateID))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot read private approval history")
	}
	var rows []struct {
		Approval
		RawSnapshot string `json:"raw_snapshot"`
	}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return nil, errors.New("invalid private approval history")
	}
	history := make([]Approval, len(rows))
	for i, row := range rows {
		a := row.Approval
		a.Snapshot = json.RawMessage(row.RawSnapshot)
		if err := a.validate(); err != nil {
			return nil, err
		}
		history[i] = a
	}
	return history, nil
}
