package web

import (
	"context"
	"net/http"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

type lessonList struct {
	LessonRows []struct {
		entry
		CourseID    int64  `json:"course_id"`
		CourseTitle string `json:"course_title"`
	} `json:"lesson_rows"`
}

func (p *page) loadLessons(ctx context.Context, db *storage.Store, rawQuery string) int {
	f, err := dashboard.LibraryFilters(rawQuery)
	if err != nil || f.ValidateLessons() != nil {
		return http.StatusBadRequest
	}
	p.Heading, p.Filters = "课时库", f
	raw, err := db.DashboardLessons(ctx, f)
	if !decode(raw, err, p) {
		return http.StatusInternalServerError
	}
	return http.StatusOK
}
