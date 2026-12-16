package storage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func courseReview(t *testing.T, db *Store, id int64) *RightsDetail {
	t.Helper()
	detail, err := db.RightsDetail(context.Background(), id)
	if err != nil || detail == nil {
		t.Fatalf("rights detail for %d: %v", id, err)
	}
	return detail
}

func TestRightsDetailHistory(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	detail := courseReview(t, reader, 10)
	if len(detail.History) != 0 || len(detail.Course.Assets) != 5 ||
		!slices.Equal(detail.Course.Assets[0].Missing, []string{"source", "evidence", "territories", "reviewer", "review_date", "decision"}) {
		t.Fatalf("missing evidence: %+v", detail)
	}
	r := readRights(t, db)
	r.Courses[0].Assets = []RightsAsset{{
		Asset: "text", Source: "Example Press", Evidence: "Private consent", Attribution: "Credit Writer",
		Reviewer: "Reviewer", Territories: []string{"SG"}, Decision: "cleared", ReviewDate: "2026-01-01",
	}}
	for i := 0; i < 2; i++ {
		if err := saveRights(t, db, r); err != nil {
			t.Fatal(err)
		}
	}
	detail = courseReview(t, reader, 10)
	if len(detail.History) != 1 || detail.History[0].Decision != "cleared" ||
		detail.History[0].Attribution != "Credit Writer" || detail.History[0].Evidence != "Private consent" ||
		len(detail.Course.Assets[0].Missing) != 0 || detail.Course.Assets[0].Revision != detail.History[0].Revision {
		t.Fatalf("exact replay or evidence lost: %+v", detail)
	}
	if _, err := time.Parse(time.RFC3339Nano, detail.History[0].RecordedAt); err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(detail); err != nil || string(raw) != "{}" {
		t.Fatal("private detail can be accidentally serialized")
	}

	// Attribution changes produce their own revision, preserving the earlier decision.
	r = readRights(t, db)
	r.Courses[0].Assets = r.Courses[0].Assets[:1]
	r.Courses[0].Assets[0].Attribution = "Credit Writer and Editor"
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	r = readRights(t, db)
	r.Courses[0].Assets = r.Courses[0].Assets[:1]
	r.Courses[0].Assets[0].Decision = "restricted"
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	detail = courseReview(t, reader, 10)
	if len(detail.History) != 3 || detail.History[0].Decision != "restricted" ||
		detail.History[1].Attribution == detail.History[2].Attribution ||
		detail.History[1].Revision == detail.History[2].Revision ||
		!slices.Equal(detail.Course.Assets[0].Missing, []string{"restricted"}) {
		t.Fatalf("missing prior decisions: %+v", detail)
	}
	// A rejected stale batch must roll back the history too.
	r.Courses[0].Assets[0].Decision = "unverified"
	r.Courses[0].Assets = append([]RightsAsset{{Asset: "audio", Source: "Another recording"}}, r.Courses[0].Assets...)
	if err := saveRights(t, db, r); err == nil {
		t.Fatal("stale batch succeeded")
	}
	checkSQL(t, db, "SELECT count(*) FROM rights_history;", "3")
	for _, query := range []string{
		"DELETE FROM rights_history;",
		"UPDATE rights_history SET recorded_at=NULL;",
		`PRAGMA recursive_triggers=OFF;
		INSERT OR REPLACE INTO rights_history(event_id,account_id,course_id,asset,review,recorded_at)
		SELECT event_id,account_id,course_id,asset,json_set(review,'$.evidence','Replaced'),recorded_at
		FROM rights_history ORDER BY event_id LIMIT 1;`,
	} {
		if _, err := db.run(ctx, query); err == nil {
			t.Fatal("history unexpectedly changed")
		}
	}
	if history := courseReview(t, reader, 10).History; len(history) != 3 || history[2].Evidence != "Private consent" {
		t.Fatal("original evidence was overwritten")
	}

	b.RunID = "private"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	b.Courses[0].Visibility = "private"
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	detail = courseReview(t, reader, 10)
	if len(readRights(t, reader).Courses) != 0 || detail.Course.Visibility != "private" ||
		len(detail.History) != 3 || detail.History[0].Decision != "restricted" || !detail.Course.Assets[0].Stale {
		t.Fatalf("private course lost history: %+v", detail)
	}

	b.AccountID++
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if other := courseReview(t, reader, 10); len(other.History) != 0 || other.Course.Assets[0].Evidence != "" {
		t.Fatal("review escaped its account")
	}
	if missing, err := reader.RightsDetail(ctx, 12); err != nil || missing != nil {
		t.Fatal("unexpected missing course response", err)
	}
}

func TestRightsDetailFingerprints(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	before := courseReview(t, db, 10).Course.Scope
	checkSQL(t, db, `INSERT INTO upload_attempts
	    (account_id,attempt_id,language,course_id,title,visibility,started_at,outcome)
	    VALUES(1,'recording','en',10,'Example','private','2026-01-01','running');`, "")
	if before != courseReview(t, db, 10).Course.Scope {
		t.Fatal("empty attempt should not change a scope")
	}
	checkSQL(t, db, `INSERT INTO upload_materials(account_id,attempt_id,position,kind,sha256)
	    VALUES(1,'recording',1,'audio',lower(hex(zeroblob(32))));`, "")
	r := readRights(t, db)
	if before == r.Courses[0].Scope || r.Courses[0].Scope != courseReview(t, db, 10).Course.Scope {
		t.Fatal("missing or inconsistent recorded fingerprint")
	}
	for i := range r.Courses[0].Assets {
		a := &r.Courses[0].Assets[i]
		a.Source, a.Evidence, a.Reviewer, a.ReviewDate = "Recorded work", "Proof", "Owner", "2026-01-02"
		a.Decision, a.Territories = "cleared", []string{"US"}
	}
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, "UPDATE upload_materials SET filename='changed.mp3';", "")
	if courseReview(t, db, 10).Course.Decision != "cleared" {
		t.Fatal("renaming a recording invalidated its unchanged contents")
	}
	checkSQL(t, db, "UPDATE upload_materials SET sha256='"+strings.Repeat("a", 64)+"';", "")
	detail := courseReview(t, db, 10)
	if detail.Course.Decision != "unverified" || !detail.Course.Assets[3].Stale ||
		!slices.Equal(detail.Course.Assets[3].Missing, []string{"stale"}) || detail.Course.Assets[3].Evidence != "Proof" ||
		len(detail.History) != 5 || readRights(t, db).ClearedCourses != 0 {
		t.Fatalf("changed recording kept clearance or lost history: %+v", detail)
	}
	if err := saveRights(t, db, r); err == nil {
		t.Fatal("accepted stale review after a recording changed")
	}
}

func TestRightsHistoryMigration(t *testing.T) {
	ctx := context.Background()
	db := &Store{path: filepath.Join(t.TempDir(), "legacy.sqlite")}
	files, err := scripts.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files[:10] {
		sql, err := scripts.ReadFile("migrations/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		checkSQL(t, db, string(sql), "")
	}
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `PRAGMA user_version=10;
INSERT INTO rights_reviews VALUES(1,10,'audio',
'{"asset":"audio","decision":"unverified","source":"Previous provider","review_date":"2026-01-01"}');`, "")
	db, err = Open(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	review := courseReview(t, db, 10)
	if len(review.History) != 1 || review.History[0].Source != "Previous provider" ||
		review.History[0].ReviewDate != "2026-01-01" || review.History[0].RecordedAt != "" {
		t.Fatal("pre-migration evidence missing or assigned a fabricated timestamp")
	}
}
