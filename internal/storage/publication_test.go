package storage

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestPublicationSnapshot(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if _, err := db.CatalogAccount(ctx); err == nil {
		t.Fatal("inferred account without a complete catalog")
	}
	b := sample()
	b.CatalogLanguage = "en"
	b.Courses[0] = Course{ID: 10, Language: "en", Title: "Author — Book", Visibility: "private",
		RemoteDate: "2026-01-01", Tags: []string{"A", "B"}, Level: "A2", Author: "Writer", Source: "Owner"}
	b.Courses = append(b.Courses, Course{ID: 12, Language: "en", Title: "Other", Visibility: "shared"})
	first, second, duration := int64(1), int64(2), int64(102)
	b.Lessons[0].ChapterPosition = &second
	b.Lessons = append(b.Lessons,
		Lesson{CourseID: 10, ID: 32, Title: "First", Visibility: "private", RemoteDate: "2026-01-01",
			DurationSeconds: &duration, ChapterPosition: &first},
		Lesson{CourseID: 12, ID: 34, Title: "Other", Visibility: "shared"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	// Other accounts and languages, plus failed retries, cannot leak in.
	for i, other := range []Batch{
		{AccountID: 2, RunID: "older", ObservedAt: b.ObservedAt.Add(-time.Hour), Status: "complete",
			Courses: []Course{{ID: 10, Language: "en", Title: "Wrong account"}}},
		{AccountID: 1, RunID: "failed", ObservedAt: b.ObservedAt.Add(time.Hour), CatalogLanguage: "en", Status: "failed"},
		{AccountID: 2, RunID: "fr", ObservedAt: b.ObservedAt.Add(time.Hour), Status: "complete",
			Courses: []Course{{ID: 14, Language: "fr", Title: "French"}}},
	} {
		if err := db.Import(ctx, other); err != nil {
			t.Fatalf("import %d: %v", i, err)
		}
	}
	reader, err := OpenReadOnly(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int64{-1, 0, 14, 99} {
		if _, _, err := reader.Publication(ctx, bad); err == nil {
			t.Fatalf("accepted publication for course %d", bad)
		}
		if _, err := reader.RightsForCourse(ctx, bad); err == nil {
			t.Fatalf("exported review for course %d", bad)
		}
	}
	got, review, err := reader.Publication(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := b
	want.Courses = b.Courses[:1]
	want.Lessons = []Lesson{b.Lessons[1], b.Lessons[0]}
	want.Transactions = nil
	if !reflect.DeepEqual(got, want) || !review.HasAudio || review.HasCover || review.Decision != "unverified" ||
		review.Scope != courseReview(t, db, 10).Course.Scope || review.SharedLessons != 0 {
		t.Fatalf("unexpected snapshot or review: %+v %+v", got, review)
	}
	// An empty but complete catalog supersedes all previously owned courses.
	if err := db.Import(ctx, Batch{AccountID: 2, RunID: "empty", CatalogLanguage: "en",
		Status: "complete", ObservedAt: b.ObservedAt.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if id, err := reader.CatalogAccount(ctx); err != nil || id != 2 {
		t.Fatalf("wrong account for empty catalog: %v, %v", id, err)
	}
	if _, _, err := reader.Publication(ctx, 10); err == nil {
		t.Fatal("old course still available")
	}
}

func TestPublicationMaterialEvidence(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses = append(b.Courses, Course{ID: 11, Language: "en", Visibility: "private"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, db, `INSERT INTO upload_attempts
	    (account_id,attempt_id,language,course_id,title,visibility,started_at,outcome)
	    VALUES(1,'media','en',10,'Example','private','2026-01-01','running');
	    INSERT INTO upload_materials(account_id,attempt_id,position,kind,sha256) VALUES
	    (1,'media',1,'audio',lower(hex(zeroblob(32)))),
	    (1,'media',0,'cover',lower(hex(zeroblob(32))));`, "")
	for _, id := range []int64{10, 11} {
		_, review, err := db.Publication(ctx, id)
		if err != nil || review.HasAudio != (id == 10) || review.HasCover != (id == 10) {
			t.Fatalf("wrong material evidence for course %d: %+v, %v", id, review, err)
		}
	}
}

func TestScopedPublicationRights(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Courses[0].Visibility = "private"
	b.Courses = append(b.Courses, Course{ID: 12, Language: "en", Title: "Other", Visibility: "external"})
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	register, err := db.RightsForCourse(ctx, 10)
	if err != nil || len(register.Courses) != 1 || register.Courses[0].ID != 10 || register.TotalAssets != 5 {
		t.Fatalf("invalid private export: %+v, %v", register, err)
	}
	c := &register.Courses[0]
	for i := range c.Assets {
		a := &c.Assets[i]
		a.Decision, a.Reviewer, a.ReviewDate = "cleared", "Owner", "2026-01-02"
		a.Territories, a.Source, a.Evidence = []string{"SG"}, "Creator", "Permission"
	}
	encode := func() []byte {
		t.Helper()
		data, err := json.Marshal(register)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if err := db.ImportRights(ctx, encode()); err == nil {
		t.Fatal("ordinary inventory import accepted a private course")
	}
	for _, wrong := range []int64{0, -1, 12} {
		if err := db.ImportCourseRights(ctx, wrong, encode()); err == nil {
			t.Fatalf("accepted course %d", wrong)
		}
	}
	scope := c.Scope
	c.Scope = ""
	if err := db.ImportCourseRights(ctx, 10, encode()); err == nil {
		t.Fatal("accepted missing scope")
	}
	c.Scope = scope
	register.AccountID = 99
	if err := db.ImportCourseRights(ctx, 10, encode()); err == nil {
		t.Fatal("accepted wrong account")
	}
	register.AccountID = b.AccountID
	register.Courses = append(register.Courses, RightsCourse{ID: 12})
	if err := db.ImportCourseRights(ctx, 10, encode()); err == nil {
		t.Fatal("accepted more than one course")
	}
	register.Courses = register.Courses[:1]
	checkSQL(t, db, "SELECT count(*) FROM rights_history;", "0")
	original := encode()
	for i := 0; i < 2; i++ {
		if err := db.ImportCourseRights(ctx, 10, original); err != nil {
			t.Fatal(err)
		}
	}
	if report := readRights(t, db); len(report.Courses) != 0 || report.ClearedCourses != 0 {
		t.Fatal("private clearance changed the shared inventory")
	}
	if _, review, err := db.Publication(ctx, 10); err != nil || review.Decision != "cleared" {
		t.Fatalf("missing reviewed private course: %+v, %v", review, err)
	}
	checkSQL(t, db, "SELECT count(*) FROM rights_history;", "5")
	b.RunID, b.ObservedAt = "updated", b.ObservedAt.Add(time.Hour)
	b.Courses[0].Visibility = "external"
	b.Lessons[0].Title = "Another chapter"
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, review, err := db.Publication(ctx, 10); err != nil || review.Decision != "unverified" ||
		!review.Assets[0].Stale || review.Scope == scope {
		t.Fatalf("stale decision after changes: %+v, %v", review, err)
	}
	if err := db.ImportCourseRights(ctx, 10, original); err == nil {
		t.Fatal("accepted stale course scope")
	}
	external, err := db.RightsForCourse(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	register = external
	register.Courses[0].Assets[0].Decision = "restricted"
	if err := db.ImportCourseRights(ctx, 10, encode()); err != nil {
		t.Fatal(err)
	}
	if _, review, err := db.Publication(ctx, 10); err != nil || review.Decision != "restricted" {
		t.Fatalf("missing restricted review: %+v, %v", review, err)
	}
}
