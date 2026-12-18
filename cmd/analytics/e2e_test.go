//go:build e2e

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"lingq_upload/internal/storage"
)

func TestAnalyticsCLI(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "analytics")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build analytics: %v\n%s", err, out)
	}

	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("analytics %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	query := func(db, sql string) string {
		t.Helper()
		cmd := exec.Command("sqlite3", "-batch", "-bail", "-init", os.DevNull, db, sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("inspect %s: %v\n%s", db, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run()
	db := filepath.Join(dir, ".lingq", "analytics.sqlite")
	version := query(db, "PRAGMA user_version;")
	if version == "0" || version == "" {
		t.Fatal("default database was not initialized")
	}
	query(db, "INSERT INTO courses VALUES (1, 42, 'en', '2026-01-01');")
	run()
	if got := query(db, "SELECT course_id FROM courses; PRAGMA integrity_check;"); got != "42\nok" {
		t.Fatalf("unexpected database after second run: %q", got)
	}

	// Upgrade an existing catalog through the public -db flag.
	legacy := filepath.Join(dir, "old catalog.sqlite")
	schema, err := os.ReadFile("../../internal/storage/migrations/001_catalog.sql")
	if err != nil {
		t.Fatal(err)
	}
	query(legacy, string(schema)+"\nPRAGMA user_version=1; INSERT INTO courses VALUES (1, 7, 'fr', '2025-01-01');")
	run("-db", legacy)
	got := query(legacy, `PRAGMA user_version;
		SELECT course_id, language FROM courses;
		SELECT count(*) FROM point_transactions;
		PRAGMA foreign_key_check;
		PRAGMA integrity_check;`)
	if want := version + "\n7|fr\n0\nok"; got != want {
		t.Fatalf("upgraded catalog: got %q, want %q", got, want)
	}

	query(legacy, "PRAGMA user_version=999;")
	cmd := exec.Command(binary, "-db", legacy)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "unsupported schema version") {
		t.Fatalf("expected rejection of newer database, got %v\n%s", err, out)
	}
	if got := query(legacy, "PRAGMA user_version; SELECT course_id FROM courses;"); got != "999\n7" {
		t.Fatalf("newer database was changed: %q", got)
	}

	// Use only synthetic data. The offline path must never require credentials.
	t.Setenv("APIKey", "")
	catalog := filepath.Join(dir, "catalog.sqlite")
	input := filepath.Join(dir, "batch.json")
	for _, payload := range []string{
		`{"AccountID":1,"RunID":"first","Status":"complete","ObservedAt":"2026-01-01T15:00:00Z",
		  "Courses":[{"ID":42,"Language":"en","Title":"Book","Visibility":"shared"}],
		  "Lessons":[{"ID":9,"CourseID":42,"Views":320,"Visibility":"private"}]}`,
		`{"AccountID":1,"RunID":"second","Status":"complete","ObservedAt":"2026-01-02T15:00:00Z",
		  "Courses":[{"ID":42,"Language":"en","Title":"Book","Visibility":"shared"}],
		  "Lessons":[{"ID":9,"CourseID":42,"Views":327,"Visibility":"shared"}],
          "ExpectedBalanceHundredths":100,
          "Transactions":[{"ID":33,"Kind":"RW","AmountHundredths":500,"OccurredAt":"2026-01-01"},
                          {"ID":34,"Kind":"MA","AmountHundredths":-400,"OccurredAt":"2026-01-02"}]}`,
	} {
		if err := os.WriteFile(input, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
		run("import", "-file", input, "-db", catalog)
		run("import", "-file", input, "-db", catalog)
	}
	if got := query(catalog, "SELECT count(*) FROM sync_runs;"); got != "2" {
		t.Fatalf("unexpected run count: %s", got)
	}
	if err := os.WriteFile(input, []byte(`{"entries":[{"id":34,"kind":"cashout","currency":"USD","gross":4,"fees":1}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	run("reconcile", "-account", "1", "-file", input, "-db", catalog)

	// Edit an exported register offline and include the review in the backup.
	original := []byte(run("rights", "-db", catalog))
	var register storage.RightsReport
	if err := json.Unmarshal(original, &register); err != nil || register.AccountID != 1 ||
		register.PendingCourses != 1 || register.ReviewedAssets != 0 || register.TotalAssets != 5 ||
		len(register.Courses) != 1 || register.Courses[0].ID != 42 || len(register.Courses[0].Assets) != 5 {
		t.Fatalf("unexpected initial rights inventory: %s", original)
	}
	for i := range register.Courses[0].Assets {
		a := &register.Courses[0].Assets[i]
		if a.Asset == "audio" {
			a.Source, a.Evidence = "Example recording", "Private restriction record"
			a.Territories, a.Decision = []string{"SG"}, "restricted"
			a.Reviewer, a.ReviewDate = "Owner", "2026-01-03"
		}
	}
	edits, err := json.Marshal(register)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, edits, 0600); err != nil {
		t.Fatal(err)
	}
	if out := run("review-rights", "-db", catalog, "-file", input); out != "" {
		t.Fatal("private review import should be silent")
	}
	backup := filepath.Join(dir, "backup.sqlite")
	restored := filepath.Join(dir, "restored.sqlite")
	run("backup", "-db", catalog, "-file", backup)
	run("restore", "-file", backup, "-db", restored)
	if !json.Valid([]byte(run("validate", "-db", restored))) {
		t.Fatal("invalid validation report")
	}
	if err := os.WriteFile(input, original, 0600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(binary, "review-rights", "-db", restored, "-file", input)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "revision") {
		t.Fatalf("expected stale review rejection, got %v\n%s", err, out)
	}
	var reviewed storage.RightsReport
	after := run("rights", "-db", restored)
	if err := json.Unmarshal([]byte(after), &reviewed); err != nil || reviewed.ReviewedAssets != 1 ||
		reviewed.RestrictedCourses != 1 || reviewed.PendingCourses != 0 ||
		!strings.Contains(after, "Private restriction record") {
		t.Fatalf("unexpected restored rights inventory: %s", after)
	}
	var ledger struct {
		Reconciled bool
		Total      struct {
			Closing int
			Cash    []struct{ Net int }
		}
	}
	raw := run("revenue", "-db", restored)
	if err := json.Unmarshal([]byte(raw), &ledger); err != nil || !ledger.Reconciled || ledger.Total.Closing != 100 || len(ledger.Total.Cash) != 1 || ledger.Total.Cash[0].Net != 3 {
		t.Fatalf("incorrect restored ledger: %s", raw)
	}
	var days []struct {
		Delta   *int `json:"view_delta"`
		Changed int  `json:"visibility_changed"`
	}
	report := run("daily", "-db", restored, "-account", "1")
	if err := json.Unmarshal([]byte(report), &days); err != nil || len(days) != 2 ||
		days[0].Delta != nil || days[1].Delta == nil || *days[1].Delta != 7 || days[1].Changed != 1 {
		t.Fatalf("unexpected restored history: %s", report)
	}

	// A private course can be reviewed explicitly without joining the shared audit.
	payload := `{"AccountID":1,"RunID":"private","Status":"complete","ObservedAt":"2026-01-03T15:00:00Z",
	  "Courses":[{"ID":43,"Language":"en","Title":"Second book","Visibility":"private"}]}`
	if err := os.WriteFile(input, []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	run("import", "-db", restored, "-file", input)
	var private storage.RightsReport
	single := run("rights", "-db", restored, "-course", "43")
	if err := json.Unmarshal([]byte(single), &private); err != nil || len(private.Courses) != 1 ||
		private.Courses[0].ID != 43 || private.Courses[0].Scope == "" || len(private.Courses[0].Assets) != 5 {
		t.Fatalf("unexpected scoped export: %s", single)
	}
	private.Courses[0].Assets[0].Source = "Private work"
	data, err := json.Marshal(private)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	run("review-rights", "-db", restored, "-course", "43", "-file", input)
	if !strings.Contains(run("rights", "-db", restored, "-course", "43"), "Private work") ||
		strings.Contains(run("rights", "-db", restored), "Second book") {
		t.Fatal("private review missing or exposed in public inventory")
	}
}
