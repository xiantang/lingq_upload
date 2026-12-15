package storage

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestDashboardLessons(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	pos := int64(2)
	b := sample()
	b.CatalogLanguage = "en"
	b.Courses = []Course{
		{ID: 10, Language: "en", Title: "Reader's Book", Visibility: "shared"},
		{ID: 11, Language: "en", Title: "Reader's Book", Visibility: "private"},
	}
	b.Lessons = []Lesson{
		{ID: 20, CourseID: 10, Title: "Intro", Visibility: "private"},
		{ID: 21, CourseID: 10, Title: "End", ChapterPosition: &pos},
		{ID: 22, CourseID: 10, Title: "End", Visibility: "pending", ChapterPosition: &pos},
		{ID: 16, CourseID: 11, Title: "Intro", Visibility: "shared"},
	}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, Batch{AccountID: 1, RunID: "retry", CatalogLanguage: "en", Status: "failed",
		ObservedAt: b.ObservedAt.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		f     LibraryFilters
		total int
		ids   []int
	}{
		{LibraryFilters{}, 4, []int{21, 22, 20, 16}},
		{LibraryFilters{Query: "READer's", PageSize: 1, Page: 2}, 4, []int{22}},
		{LibraryFilters{Query: "INTRO"}, 2, []int{20, 16}},
		{LibraryFilters{Query: "10", Visibility: "other"}, 2, []int{21, 22}},
		{LibraryFilters{Query: "16"}, 1, []int{16}},
		{LibraryFilters{Visibility: "private"}, 1, []int{20}},
		{LibraryFilters{Visibility: "shared"}, 1, []int{16}},
		{LibraryFilters{PageSize: 2, Page: 3}, 4, nil},
		{LibraryFilters{Query: "' OR 1=1 --\n.quit"}, 0, nil},
	} {
		f := tc.f
		if f.PageSize == 0 {
			f.Page, f.PageSize = 1, 25
		}
		raw, err := db.DashboardLessons(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Overview struct {
				Status string `json:"last_sync_status"`
			}
			Total int
			Rows  []struct{ ID int } `json:"lesson_rows"`
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		var ids []int
		for _, row := range result.Rows {
			ids = append(ids, row.ID)
		}
		if result.Total != tc.total || result.Overview.Status != "failed" || !slices.Equal(ids, tc.ids) {
			t.Errorf("%+v = %s", f, raw)
		}
	}
}
