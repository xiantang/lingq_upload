package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func approvalFixture() Approval {
	snapshot := json.RawMessage(" {\n  \"asset\": \"\\u0041\", \"terms\": \"private-marker\"\n}\n")
	return Approval{
		AccountID: 5, CandidateID: "O'Brien-故事", Decision: "approve",
		Snapshot: snapshot, Revision: fmt.Sprintf("%x", sha256.Sum256(snapshot)),
		Reviewer: "Reviewer", Reason: "private-marker'\n.quit\n--",
	}
}

func TestApprovalHistory(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	a := approvalFixture()
	get := func() []Approval {
		t.Helper()
		events, err := db.ApprovalHistory(ctx, a.AccountID, a.CandidateID)
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	if history := get(); history == nil || len(history) != 0 {
		t.Fatal("expected an empty history")
	}
	a.Decision = "revoke"
	if db.RecordApproval(ctx, a, 0) == nil {
		t.Fatal("accepted revocation without approval")
	}
	a.ID, a.RecordedAt, a.Decision = 32, "fake", "approve"
	if err := db.RecordApproval(ctx, a, 0); err != nil {
		t.Fatal(err)
	}
	first := get()[0]
	if first.ID <= 0 || first.ID == a.ID || first.Decision != a.Decision ||
		first.Reviewer != a.Reviewer || first.Reason != a.Reason || !bytes.Equal(first.Snapshot, a.Snapshot) {
		t.Fatal("decision did not round trip or used supplied ID")
	}
	if _, err := time.Parse(time.RFC3339Nano, first.RecordedAt); err != nil || !strings.HasSuffix(first.RecordedAt, "Z") {
		t.Fatal("expected server-generated UTC timestamp")
	}
	other := a
	other.AccountID++
	if err := db.RecordApproval(ctx, other, 0); err != nil {
		t.Fatal(err)
	}
	other = a
	other.CandidateID += "' OR 1=1 --"
	if err := db.RecordApproval(ctx, other, 0); err != nil {
		t.Fatal(err)
	}
	if len(get()) != 1 {
		t.Fatal("histories mixed across accounts or candidates")
	}
	changed := a
	changed.Snapshot = json.RawMessage(`{"asset":"B"}`)
	changed.Revision = fmt.Sprintf("%x", sha256.Sum256(changed.Snapshot))
	changed.Decision = "revoke"
	if db.RecordApproval(ctx, changed, first.ID) == nil {
		t.Fatal("revoked an unapproved revision")
	}
	a.Decision = "revoke"
	if err := db.RecordApproval(ctx, a, first.ID); err != nil {
		t.Fatal(err)
	}
	second := get()[0]
	if db.RecordApproval(ctx, a, second.ID) == nil {
		t.Fatal("accepted a second revocation")
	}
	changed.Decision = "approve"
	if err := db.RecordApproval(ctx, changed, second.ID); err != nil {
		t.Fatal(err)
	}
	history := get()
	if len(history) != 3 || history[0].Revision != changed.Revision || history[1].Decision != "revoke" ||
		history[2].ID != first.ID || history[2].Decision != "approve" {
		t.Fatal("missing, altered or out-of-order history")
	}
	for _, sql := range []string{
		"UPDATE approvals SET reviewer='changed';",
		"DELETE FROM approvals;",
		"INSERT OR REPLACE INTO approvals SELECT * FROM approvals;",
	} {
		if _, err := db.run(ctx, sql); err == nil {
			t.Fatal("allowed replacement of existing decisions")
		}
	}
}

func TestApprovalPreviousIDRace(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	a := approvalFixture()
	var previousID int64
	for round := 1; round <= 2; round++ {
		start := make(chan struct{})
		results := make(chan error, 6)
		for i := 0; i < cap(results); i++ {
			go func() {
				<-start
				results <- db.RecordApproval(ctx, a, previousID)
			}()
		}
		close(start)
		count := 0
		for i := 0; i < cap(results); i++ {
			if err := <-results; err == nil {
				count++
			} else if strings.Contains(err.Error(), "private-marker") {
				t.Fatal("error exposed review data")
			}
		}
		rows, err := db.ApprovalHistory(ctx, a.AccountID, a.CandidateID)
		if err != nil || count != 1 || len(rows) != round {
			t.Fatalf("round %d: %d winners, %d rows, error %v", round, count, len(rows), err)
		}
		if db.RecordApproval(ctx, a, previousID) == nil {
			t.Fatal("accepted stale event ID")
		}
		previousID = rows[0].ID
		a.Decision = "revoke"
	}
}

func TestApprovalRejectsInvalidOrPrivateErrors(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	check := func(err error) {
		t.Helper()
		if err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("expected a redacted error, got %v", err)
		}
	}
	for _, change := range []func(*Approval){
		func(a *Approval) { a.AccountID = 0 },
		func(a *Approval) { a.CandidateID = "  " },
		func(a *Approval) { a.CandidateID = "private-marker\x00" },
		func(a *Approval) { a.Decision = "grant" },
		func(a *Approval) { a.Reviewer = " \t" },
		func(a *Approval) { a.Reason = "" },
		func(a *Approval) { a.Revision = strings.ToUpper(a.Revision) },
		func(a *Approval) { a.Revision = strings.Repeat("a", 64) },
		func(a *Approval) { a.Snapshot = nil },
		func(a *Approval) { a.Snapshot = json.RawMessage("[]") },
	} {
		a := approvalFixture()
		change(&a)
		check(db.RecordApproval(ctx, a, 0))
	}
	a := approvalFixture()
	check(db.RecordApproval(ctx, a, -1))
	_, err := db.ApprovalHistory(ctx, -1, a.CandidateID)
	check(err)
	checkSQL(t, db, "SELECT count(*) FROM approvals;", "0")
	checkSQL(t, db, `CREATE TRIGGER fail_private BEFORE INSERT ON approvals
        BEGIN SELECT raise(ABORT, 'private-marker'); END;`, "")
	check(db.RecordApproval(ctx, a, 0))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := db.RecordApproval(cancelled, a, 0); !errors.Is(err, context.Canceled) {
		t.Fatal("context cancellation lost")
	}
}
