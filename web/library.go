package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

type entry struct {
	ID                       int64
	Title, Visibility, Level string
	Author, Source, Outcome  string
	RemoteDate               string `json:"remote_date"`
	LastSyncAt               string `json:"last_sync_at"`
	UploadedAt               string `json:"uploaded_at"`
	Lessons                  int
	Views                    *int64
	Duration                 *int64 `json:"duration_seconds"`
	Position                 *int64 `json:"chapter_position"`
}

type upload struct {
	Title, Author, Source, Visibility, Outcome string
	ID                                         string  `json:"attempt_id"`
	CourseID                                   int64   `json:"course_id"`
	StartedAt                                  string  `json:"started_at"`
	FinishedAt                                 string  `json:"finished_at"`
	LastSyncAt                                 string  `json:"last_sync_at"`
	LessonIDs                                  []int64 `json:"lesson_ids"`
	Lessons                                    *int64
	ErrorCode                                  string `json:"error_code"`
}

func (p *page) loadLibrary(ctx context.Context, db *storage.Store, rawQuery string) int {
	f, err := dashboard.LibraryFilters(rawQuery)
	if err != nil {
		return http.StatusBadRequest
	}
	p.Filters = f
	if p.Section != "/uploads" {
		p.Heading = "课程库"
		raw, err := db.Library(ctx, f)
		if !decode(raw, err, p) {
			return http.StatusInternalServerError
		}
	} else {
		p.Heading = "上传记录"
		raw, err := db.Uploads(ctx, f)
		if !decode(raw, err, p) {
			return http.StatusInternalServerError
		}
	}
	// Preserve a bookmarked filter even if a later sync lost that source.
	if f.Source != "" && f.Source != "unknown" && !slices.Contains(p.Sources, f.Source) {
		p.Sources = append(p.Sources, f.Source)
	}
	return http.StatusOK
}

func (p page) ListPath() string {
	if p.Section == "/lessons" {
		return "/lessons"
	}
	if p.Section == "/uploads" {
		return "/uploads"
	}
	return "/courses"
}

func (p page) PageURL(n int) string {
	q := url.Values{"page": {strconv.Itoa(n)}, "page_size": {strconv.Itoa(p.PageSize)}}
	if p.Section == "/lessons" && p.MissingAudioOnly {
		q.Set("audio", "missing")
	}
	f := p.Filters
	for k, v := range map[string]string{"q": f.Query, "visibility": f.Visibility, "source": f.Source,
		"outcome": f.Outcome, "from": f.From, "to": f.To} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return p.ListPath() + "?" + q.Encode()
}

func uploadLabel(s string) string {
	switch s {
	case "running":
		return "进行中"
	case "succeeded":
		return "成功"
	case "failed":
		return "失败"
	case "uncertain":
		return "需核对"
	default:
		return "无记录"
	}
}

func failureLabel(s string) string {
	return map[string]string{
		"rejected": "服务拒绝请求", "validation": "输入无效", "transport": "连接中断",
		"remote": "远端错误", "invalid_response": "响应无法确认", "interrupted": "操作中断", "internal": "本地错误",
	}[s]
}

func duration(value *int64) string {
	if value == nil {
		return "—"
	}
	n := *value
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n%3600/60, n%60)
	}
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}
