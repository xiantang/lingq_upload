package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func readRights(t *testing.T, db *Store) RightsReport {
	t.Helper()
	r, err := db.Rights(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func saveRights(t *testing.T, db *Store, r RightsReport) error {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return db.ImportRights(context.Background(), data)
}

func TestRightsScope(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if r := readRights(t, db); r.AccountID != 0 || len(r.Courses) > 0 {
		t.Fatal(r)
	}
	b := sample()
	b.Courses = append(b.Courses,
		Course{ID: 11, Language: "en", Title: "One shared lesson", Visibility: "private"},
		Course{ID: 12, Language: "en", Title: "Invisible", Visibility: "private"},
		Course{ID: 13, Language: "fr", Title: "French", Visibility: "shared"},
		Course{ID: 14, Language: "en", Title: "Empty", Visibility: "shared"})
	b.Lessons = append(b.Lessons, Lesson{ID: 21, CourseID: 11, Title: "Visible", Visibility: "shared"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	b.RunID, b.Status, b.CatalogLanguage = "partial", "partial", "en"
	b.Courses, b.Lessons = nil, nil
	b.ObservedAt = b.ObservedAt.Add(24 * time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	r := readRights(t, db)
	if r.AccountID != 1 || r.AsOf != "2026-01-02" || r.TotalAssets != 15 ||
		r.ReviewedAssets != 0 || r.PendingCourses != 3 || len(r.Courses) != 3 ||
		r.Courses[0].ID != 14 || r.Courses[1].ID != 10 || r.Courses[2].ID != 11 ||
		r.Courses[2].SharedLessons != 1 {
		t.Fatal(r)
	}
	b.RunID, b.Status = "empty", "complete"
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if r := readRights(t, db); r.TotalAssets != 0 || r.AccountID != 1 {
		t.Fatal(r)
	}
}

func TestRightsReview(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	if err := db.ImportRights(ctx, []byte(`{"account_id":1,"courses":[{"id":10,"assets":[
		{"asset":"text","source":"Fictional Reader"}]}]}`)); err != nil {
		t.Fatal(err)
	}
	r := readRights(t, db)
	if r.TotalAssets != 5 || r.ReviewedAssets != 0 || r.PendingCourses != 1 ||
		r.Courses[0].Assets[0].Source != "Fictional Reader" || r.Courses[0].Decision != "unverified" {
		t.Fatal(r)
	}
	for i := range r.Courses[0].Assets {
		a := &r.Courses[0].Assets[i]
		a.Source, a.Evidence = "Author's edition", "Owner's note\n.quit"
		a.Territories, a.Decision = []string{"SG", "US"}, "cleared"
		a.Reviewer, a.ReviewDate = "Owner", "2026-01-02"
		if a.Asset == "translation" {
			a.Decision = "not_applicable"
		}
	}
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	if err := saveRights(t, db, r); err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	stale := readRights(t, db)
	if stale.ClearedCourses != 1 || stale.ReviewedAssets != 5 || stale.Courses[0].Assets[0].Evidence != "Owner's note\n.quit" {
		t.Fatal(stale)
	}
	r = readRights(t, db)
	r.Courses[0].Assets = r.Courses[0].Assets[4:]
	r.Courses[0].Assets[0].Territories = []string{"SG"}
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	r = readRights(t, db)
	if r.PendingCourses != 1 || r.ReviewedAssets != 5 || !strings.Contains(r.Courses[0].Remediation, "territories") {
		t.Fatal(r)
	}
	r.Courses[0].Assets[4].Decision = "restricted"
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	stale.Courses[0].Assets[0].Decision = "unverified"
	if err := saveRights(t, db, stale); err == nil {
		t.Fatal("accepted stale review")
	}
	r = readRights(t, db)
	if r.RestrictedCourses != 1 || r.ReviewedAssets != 5 || r.Courses[0].Decision != "restricted" {
		t.Fatal(r)
	}
}

func TestRightsCatalogChangesRequireNewReview(t *testing.T) {
	db := openTestStore(t)
	b := sample()
	b.Lessons = append(b.Lessons, Lesson{ID: 21, CourseID: 10, Title: "Two", Visibility: "shared"})
	observe := func(runID string) RightsReport {
		t.Helper()
		b.RunID = runID
		b.ObservedAt = b.ObservedAt.Add(time.Hour)
		if err := db.Import(context.Background(), b); err != nil {
			t.Fatal(err)
		}
		return readRights(t, db)
	}
	r := observe("initial")
	for i := range r.Courses[0].Assets {
		a := &r.Courses[0].Assets[i]
		a.Source, a.Evidence = "Example", "Permission record"
		a.Decision, a.Territories = "cleared", []string{"SG"}
		a.Reviewer, a.ReviewDate = "Test", "2026-01-02"
	}
	scope := r.Courses[0].Scope
	r.Courses[0].Scope = ""
	if err := saveRights(t, db, r); err == nil {
		t.Fatal("accepted a review without the exported scope")
	}
	r.Courses[0].Scope = scope
	if err := saveRights(t, db, r); err != nil {
		t.Fatal(err)
	}
	*b.Lessons[0].Views += 3
	b.Lessons[0], b.Lessons[1] = b.Lessons[1], b.Lessons[0]
	old := observe("more views")
	if old.ClearedCourses != 1 || old.Courses[0].Scope != scope {
		t.Fatal("view count or import order invalidated a review")
	}
	duration := int64(90)
	b.Lessons[0].DurationSeconds = &duration
	changed := observe("new duration")
	if changed.PendingCourses != 1 || changed.ReviewedAssets != 0 ||
		changed.Courses[0].Scope == scope || changed.Courses[0].Assets[0].Decision != "unverified" ||
		changed.Courses[0].Assets[0].Evidence != "Permission record" {
		t.Fatal(changed)
	}
	if err := saveRights(t, db, old); err == nil {
		t.Fatal("accepted stale inventory")
	}
	if err := saveRights(t, db, changed); err != nil {
		t.Fatal(err)
	}
	if got := readRights(t, db); got.PendingCourses != 1 || got.ReviewedAssets != 0 {
		t.Fatal("round trip restored old clearance")
	}
	b.Lessons = append(b.Lessons, Lesson{ID: 22, CourseID: 10, Title: "Three", Visibility: "shared"})
	if next := observe("new chapter"); next.Courses[0].Scope == changed.Courses[0].Scope {
		t.Fatal("a newly shared lesson did not change the scope")
	}
}

func TestRightsRejectInvalidEdits(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if err := db.Import(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	const prefix = `{"account_id":1,"courses":[{"id":10,"assets":[{"asset":"text",`
	const suffix = `}]}]}`
	for _, data := range []string{
		prefix + `"decision":"cleared"` + suffix,
		prefix + `"decision":"public_domain"` + suffix,
		prefix + `"decision":"not_applicable"` + suffix,
		prefix + `"decision":"restricted","evidence":"private"` + suffix,
		prefix + `"review_date":"2026-02-30"` + suffix,
		prefix + `"decision":"cleared","evidence":"  ","source":"private","territories":["SG"],"reviewer":"R","review_date":"2026-01-02"` + suffix,
		prefix + `"territories":["  "]` + suffix,
		prefix + `"source":"private"},{"asset":"text"` + suffix,
		prefix + `"source":"private"}]},{"id":99,"assets":[{"asset":"audio"` + suffix,
		prefix + `"typo":"private"` + suffix,
		`{"account_id":2,"courses":[{"id":10,"assets":[{"asset":"text"}]}]}`,
		`{"account_id":1,"courses":[{"id":10,"assets":[{"asset":"movie"}]}]}`,
	} {
		if err := db.ImportRights(ctx, []byte(data)); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("expected sanitized rejection: %v", err)
		}
	}
	checkSQL(t, db, "SELECT count(*) FROM rights_reviews;", "0")
}
