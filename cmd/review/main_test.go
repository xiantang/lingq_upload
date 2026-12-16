package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/review"
	"lingq_upload/internal/storage"
)

type reviewFixture struct {
	db, file, media, id string
	doc                 candidate.Document
}

func newReviewFixture(t *testing.T) reviewFixture {
	t.Helper()
	dir := t.TempDir()
	db := filepath.Join(dir, "review.sqlite")
	if _, err := storage.Open(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../internal/candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := candidate.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	f := reviewFixture{
		db: db, file: filepath.Join(dir, "metadata.json"), media: filepath.Join(dir, "sample.txt"),
		id: doc.Candidate.ID, doc: doc,
	}
	if err := os.WriteFile(f.media, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	f.save(t)
	return f
}

func (f reviewFixture) save(t *testing.T) {
	t.Helper()
	b, err := json.Marshal(f.doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.file, b, 0600); err != nil {
		t.Fatal(err)
	}
}

// Run the actual command parser, JSON output and SQLite ledger together.
func (f reviewFixture) invoke(command, account string, extra ...string) ([]byte, error) {
	args := []string{command}
	if command != "assess" {
		args = append(args, "-db", f.db, "-account", account)
	}
	if command == "history" || command == "revoke" {
		args = append(args, "-id", f.id)
	} else {
		args = append(args, "-file", f.file)
	}
	if command == "approve" || command == "revoke" {
		args = append(args, "-reviewer", "Synthetic reviewer", "-reason", "Fixture review")
	}
	var out bytes.Buffer
	now := time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC)
	err := run(context.Background(), append(args, extra...), &out, now)
	return out.Bytes(), err
}

func (f reviewFixture) ok(t *testing.T, result any, command, account string, extra ...string) {
	t.Helper()
	b, err := f.invoke(command, account, extra...)
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	if err := json.Unmarshal(b, result); err != nil {
		t.Fatalf("%s output: %v", command, err)
	}
}

func (f reviewFixture) blocked(t *testing.T, command, account string, extra ...string) {
	t.Helper()
	b, err := f.invoke(command, account, extra...)
	if err == nil || len(b) != 0 {
		t.Fatalf("%s for account %s should fail without success output, got %q, %v", command, account, b, err)
	}
}

func (f reviewFixture) preview(t *testing.T) review.Report {
	t.Helper()
	var report review.Report
	f.ok(t, &report, "show", "7")
	if report.AccountID != 7 || report.Status != "missing" || report.Confirmation == "" ||
		len(report.Blockers) != 0 || !report.Rights.Eligible {
		t.Fatalf("unexpected initial preview: %+v", report)
	}
	return report
}

func TestReviewApprovalLifecycle(t *testing.T) {
	f := newReviewFixture(t)
	var rights candidate.Decision
	f.ok(t, &rights, "assess", "")
	if !rights.Eligible || len(rights.Attribution) == 0 {
		t.Fatalf("unexpected assessment: %+v", rights)
	}
	initial := f.preview(t)
	f.blocked(t, "check", "7")
	f.blocked(t, "approve", "8", "-confirm", initial.Confirmation)

	var recorded map[string]string
	f.ok(t, &recorded, "approve", "7", "-confirm", initial.Confirmation)
	if recorded["recorded"] != "approve" {
		t.Fatalf("unexpected approval response: %v", recorded)
	}
	var check map[string]bool
	f.ok(t, &check, "check", "7")
	if !check["approved"] {
		t.Fatal("approved record failed check")
	}

	var history []storage.Approval
	f.ok(t, &history, "history", "7")
	if len(history) != 1 || history[0].ID <= 0 || history[0].Decision != "approve" ||
		history[0].Revision != initial.Revision || history[0].Reviewer != "Synthetic reviewer" ||
		history[0].Reason != "Fixture review" || len(history[0].Snapshot) == 0 {
		t.Fatalf("unexpected approval history: %+v", history)
	}
	event := strconv.FormatInt(history[0].ID, 10)
	f.blocked(t, "check", "8")
	f.blocked(t, "revoke", "8", "-event", event)
	var other []storage.Approval
	f.ok(t, &other, "history", "8")
	if len(other) != 0 {
		t.Fatal("approval history leaked across accounts")
	}

	f.ok(t, &recorded, "revoke", "7", "-event", event)
	if recorded["recorded"] != "revoke" {
		t.Fatalf("unexpected revocation response: %v", recorded)
	}
	f.blocked(t, "check", "7")
	f.blocked(t, "approve", "7", "-confirm", initial.Confirmation)
	var revoked review.Report
	f.ok(t, &revoked, "show", "7")
	if revoked.Status != "revoked" || revoked.Confirmation == "" || revoked.Confirmation == initial.Confirmation {
		t.Fatal("revocation did not invalidate the previous confirmation")
	}
	f.ok(t, &history, "history", "7")
	if len(history) != 2 || history[0].Decision != "revoke" || history[1].Decision != "approve" ||
		history[0].ID != revoked.LastEvent || history[0].Revision != history[1].Revision {
		t.Fatalf("unexpected history after revocation: %+v", history)
	}
}

func TestReviewChangesInvalidateApproval(t *testing.T) {
	for _, change := range []string{"evidence", "media", "private", "duplicate"} {
		t.Run(change, func(t *testing.T) {
			f := newReviewFixture(t)
			initial := f.preview(t)
			var recorded map[string]string
			f.ok(t, &recorded, "approve", "7", "-confirm", initial.Confirmation)
			switch change {
			case "evidence":
				f.doc.Candidate.Assets[0].Evidence[0].Terms = "Different terms"
			case "media":
				if err := os.WriteFile(f.media, []byte("edited"), 0600); err != nil {
					t.Fatal(err)
				}
			case "private":
				f.doc.Candidate.Visibility = "private"
			case "duplicate":
				f.doc.Candidate.Catalog.Status = "duplicate"
			}
			f.save(t)
			f.blocked(t, "check", "7")
			f.blocked(t, "approve", "7", "-confirm", initial.Confirmation)
			var report review.Report
			f.ok(t, &report, "show", "7")
			if report.Status != "stale" {
				t.Fatalf("expected stale approval, got %q", report.Status)
			}
			if change == "evidence" {
				if report.Revision == initial.Revision || report.Confirmation == "" || len(report.Blockers) != 0 {
					t.Fatal("changed evidence needs a fresh review")
				}
			} else if report.Confirmation != "" || len(report.Blockers) == 0 {
				t.Fatal("blocked proposal received a confirmation")
			}
		})
	}
}
