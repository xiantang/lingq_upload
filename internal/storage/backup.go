package storage

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Validate checks SQLite integrity and summarizes the latest complete catalog
// for each account and language. Missing IDs can indicate remote deletions.
func (db *Store) Validate(ctx context.Context) (string, error) {
	// Keep integrity checks and counts in the same read transaction.
	const sql = `
BEGIN;
CREATE TEMP TABLE checks (
    integrity TEXT CHECK (integrity = 'ok'),
    foreign_key_errors INTEGER CHECK (foreign_key_errors = 0)
);
INSERT INTO checks SELECT integrity_check, (SELECT count(*) FROM pragma_foreign_key_check)
FROM pragma_integrity_check;

WITH ranked AS (
    SELECT account_id, language, run_id, row_number() OVER (
        PARTITION BY account_id, language ORDER BY observed_at DESC, run_id DESC
    ) AS position
    FROM sync_runs JOIN run_languages USING (account_id, run_id)
    WHERE status = 'complete'
), current_courses AS (
    SELECT account_id, run_id, course_id, coalesce(visibility, 'unknown') AS visibility
    FROM ranked JOIN courses USING (account_id, language)
                JOIN course_observations USING (account_id, course_id, run_id)
    WHERE position = 1
), current_lessons AS (
    SELECT account_id, lesson_id, coalesce(l.visibility, 'unknown') AS visibility
    FROM lesson_observations l JOIN current_courses USING (account_id, course_id, run_id)
)
SELECT json_object(
    'integrity', (SELECT integrity FROM checks),
    'courses', (SELECT json_group_object(visibility, n)
        FROM (SELECT visibility, count(*) n FROM current_courses GROUP BY visibility)),
    'lessons', (SELECT json_group_object(visibility, n)
        FROM (SELECT visibility, count(*) n FROM current_lessons GROUP BY visibility)),
    'missing_courses', (SELECT json_group_array(json_object('account_id', account_id, 'course_id', course_id))
        FROM (SELECT account_id, course_id FROM courses EXCEPT SELECT account_id, course_id FROM current_courses)),
    'missing_lessons', (SELECT json_group_array(json_object('account_id', account_id, 'lesson_id', lesson_id))
        FROM (SELECT account_id, lesson_id FROM lessons EXCEPT SELECT account_id, lesson_id FROM current_lessons)),
    'transactions', (SELECT count(*) FROM point_transactions),
    'balance_hundredths', (SELECT coalesce(sum(amount_hundredths), 0) FROM point_transactions)
);
COMMIT;`
	return db.run(ctx, sql)
}

// Backup writes a verified, private SQLite snapshot to a new file.
func (db *Store) Backup(ctx context.Context, destination string) error {
	return Restore(ctx, db.path, destination)
}

// Restore copies an existing analytics database, migrating and validating a
// private staging copy before publishing it without overwriting another file.
func Restore(ctx context.Context, source, destination string) error {
	if source == "" || destination == "" {
		return fmt.Errorf("source and destination paths are required")
	}
	input, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("resolve source: %w", err)
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("resolve destination: %w", err)
	}
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	dir, err := os.MkdirTemp(parent, ".analytics-*")
	if err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(dir)

	// The backup API includes committed WAL data. Use a fixed relative name
	// so user-supplied paths never become SQLite shell commands.
	cmd := exec.CommandContext(ctx, "sqlite3", "-batch", "-bail", "-init", os.DevNull,
		"-readonly", input, ".timeout 5000", ".backup snapshot.sqlite")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("copy SQLite snapshot from %q: %w", source, err)
	}
	stage := &Store{path: filepath.Join(dir, "snapshot.sqlite")}
	if err := os.Chmod(stage.path, 0600); err != nil {
		return fmt.Errorf("restrict snapshot permissions: %w", err)
	}
	version, err := stage.run(ctx, "PRAGMA user_version;")
	if err != nil {
		return fmt.Errorf("read snapshot schema: %w", err)
	}
	if version == "0" {
		return fmt.Errorf("source has no analytics schema")
	}
	if err := stage.migrate(ctx); err != nil {
		return fmt.Errorf("migrate snapshot: %w", err)
	}
	if _, err := stage.Validate(ctx); err != nil {
		return fmt.Errorf("validate snapshot: %w", err)
	}
	// An abandoned journal can modify the new database when SQLite opens it.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(destination + suffix); !os.IsNotExist(err) {
			return fmt.Errorf("cannot use destination with a possible %s sidecar", suffix)
		}
	}
	if err := os.Link(stage.path, destination); err != nil {
		return fmt.Errorf("publish snapshot: %w", err)
	}
	return nil
}
