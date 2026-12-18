package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
	"lingq_upload/internal/weekly"
)

func TestWeeklyCLI(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "private.sqlite")
	now := time.Date(2026, 3, 14, 1, 37, 55, 1234, time.UTC)
	var out bytes.Buffer
	invoke := func(args ...string) error {
		out.Reset()
		return run(ctx, append([]string{"-db", path}, args...), &out, now)
	}
	if err := invoke(); err == nil || strings.Contains(err.Error(), path) {
		t.Fatal("expected a private error for missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("report created missing database")
	}
	if _, err := storage.Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := invoke(); err != nil {
		t.Fatal(err)
	}
	var latest weekly.Report
	if err := json.Unmarshal(out.Bytes(), &latest); err != nil || !latest.WindowEnd.Equal(now) || latest.Timezone != "Asia/Singapore" {
		t.Fatalf("wrong default report time: %+v %v", latest, err)
	}
	if err := invoke("-timezone", "UTC", "-until", "2026-03-07T07:30:00Z"); err != nil {
		t.Fatal(err)
	}
	var past weekly.Report
	if err := json.Unmarshal(out.Bytes(), &past); err != nil || past.WindowStart.Format(time.RFC3339) != "2026-02-28T07:30:00Z" ||
		past.Eligible == nil || past.Unresolved == nil || past.Graded == nil || past.FailedJobs == nil {
		t.Fatalf("invalid historical report: %+v %v", past, err)
	}
	for _, args := range [][]string{{"-until", "invalid"}, {"-until", "2026-03-15T07:30:00Z"}, {"-timezone", "Unknown/Unknown"}, {"-review", path}, {"unrecognized"}} {
		if err := invoke(args...); err == nil || strings.Contains(err.Error(), path) || out.Len() > 0 {
			t.Fatalf("bad flags accepted or emitted sensitive data %v", args)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("weekly command changed database")
	}
}

func TestMeasureWeeklyReview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.json")
	if err := os.WriteFile(path, []byte(`{"window_end":"2026-02-07T07:30:00+08:00","eligible":[],"unresolved":[],"graded":[{"title":"private title"},{"title":"second private title"}],"failed_jobs":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, prompt bytes.Buffer
	now := time.Unix(0, 0)
	clock := func() time.Time { now = now.Add(15 * time.Second); return now }
	if err := measure(path, strings.NewReader("\n"), &prompt, &out, clock); err == nil || out.Len() != 0 {
		t.Fatal("partial review recorded")
	}
	if err := measure(path, strings.NewReader("\n\n"), &prompt, &out, clock); err != nil || out.String() != "2026-02-07,15.0\n" ||
		!strings.Contains(prompt.String(), "2 graded titles") || strings.Contains(prompt.String(), "private title") {
		t.Fatalf("unexpected timing %q: %v", out.String(), err)
	}
}
