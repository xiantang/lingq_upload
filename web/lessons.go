package web

import (
	"context"
	"net/http"
	"net/url"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

type lessonList struct {
	MissingAudioOnly bool `json:"-"`
	LessonRows       []struct {
		entry
		CourseID     int64  `json:"course_id"`
		CourseTitle  string `json:"course_title"`
		MissingAudio int    `json:"missing_audio"`
	} `json:"lesson_rows"`
}

func (p *page) loadLessons(ctx context.Context, db *storage.Store, rawQuery string) int {
	q, err := url.ParseQuery(rawQuery)
	if err != nil || len(q["audio"]) > 1 || (q.Get("audio") != "" && q.Get("audio") != "missing") {
		return http.StatusBadRequest
	}
	p.MissingAudioOnly = q.Get("audio") == "missing"
	q.Del("audio")
	f, err := dashboard.LibraryFilters(q.Encode())
	if err != nil || f.ValidateLessons() != nil {
		return http.StatusBadRequest
	}
	p.Heading, p.Filters = "课时库", f
	list := db.DashboardLessons
	if p.MissingAudioOnly {
		list = db.MissingAudioLessons
	}
	raw, err := list(ctx, f)
	if !decode(raw, err, p) {
		return http.StatusInternalServerError
	}
	return http.StatusOK
}
