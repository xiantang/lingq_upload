//go:build e2e

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyticsCLI(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "analytics")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build analytics: %v\n%s", err, out)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("analytics %v: %v\n%s", args, err, out)
		}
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
}
