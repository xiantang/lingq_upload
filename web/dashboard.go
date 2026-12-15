// Package web renders the local read-only analytics dashboard.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

//go:embed templates/*.html assets/*
var files embed.FS

type overview struct {
	Courses, Lessons int
	SharedCourses    int `json:"shared_courses"`
	PrivateCourses   int `json:"private_courses"`
	SharedLessons    int `json:"shared_lessons"`
	Views            *int64
	ObservedAt       string `json:"observed_at"`
	LastSyncAt       string `json:"last_sync_at"`
	LastStatus       string `json:"last_sync_status"`
}

type entry struct {
	ID                       int64
	Title, Visibility, Level string
	RemoteDate               string `json:"remote_date"`
	Lessons                  int
	Views                    *int64
}

type page struct {
	analysis
	Section, Heading, Query, Visibility string
	Overview                            overview
	Course                              entry
	Lessons, Courses                    []entry
	Total, Page                         int
	PageSize                            int `json:"page_size"`
}

func (p page) PageURL(n int) string {
	q := url.Values{"page": {strconv.Itoa(n)}, "page_size": {strconv.Itoa(p.PageSize)}}
	if p.Query != "" {
		q.Set("q", p.Query)
	}
	if p.Visibility != "" {
		q.Set("visibility", p.Visibility)
	}
	return "/courses?" + q.Encode()
}

func number(value any) string {
	if n, ok := value.(*int64); ok {
		if n == nil {
			return "—"
		}
		value = *n
	}
	s := fmt.Sprint(value)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

func localTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "暂无记录"
	}
	return t.In(time.FixedZone("SGT", 8*3600)).Format("2006-01-02 15:04")
}

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"num": number, "local": localTime,
	"ratio": ratio, "warning": func(s string) string { return chapterWarnings[s] },
	"decision":  func(s string) string { return rightsDecisions[s] },
	"endpoints": endpoints,
	"percent":   percent, "decimal": decimal, "fixed": fixed, "points": points, "height": height, "goal": goal, "newest": newest, "label": label,
	"trend":    func(s string) string { return trendLabels[s] },
	"windows":  func() []int { return []int{0, 1, 7, 30, 90} },
	"statuses": func() []string { return []string{"rising", "declining", "inactive", "steady", "active", "unavailable"} },
	"rank":     func(p page, i int) int { return (p.Page-1)*p.PageSize + i + 1 },
	"prev":     func(n int) int { return n - 1 }, "next": func(n int) int { return n + 1 },
	"more": func(p page) bool { return p.Page*p.PageSize < p.Total },
	"visibility": func(v string) string {
		switch v {
		case "shared":
			return "已分享"
		case "private":
			return "私密"
		case "pending":
			return "待审核"
		case "external":
			return "外部"
		case "", "unknown":
			return "未知"
		default:
			return v
		}
	},
}).ParseFS(files, "templates/*.html"))

func decode(raw string, err error, dest any) bool {
	return err == nil && json.Unmarshal([]byte(raw), dest) == nil
}

// Handler serves embedded assets and dashboard pages. The enclosing dashboard
// handler supplies host validation and security headers for every request.
func Handler(db *storage.Store) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/assets/", http.FileServer(http.FS(files)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "仅支持读取", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		p := page{Section: r.URL.Path}
		status := http.StatusOK
		switch p.Section {
		case "/", "/courses":
			p.Heading = "课程库"
			query, visibility, n, size, err := dashboard.ParseFilters(r.URL.Query())
			if err != nil {
				status = http.StatusBadRequest
				break
			}
			p.Query, p.Visibility = query, visibility
			raw, err := db.DashboardCourses(ctx, query, visibility, n, size)
			if !decode(raw, err, &p) {
				status = http.StatusInternalServerError
			}
		case "/revenue", "/trending", "/performance", "/chapters":
			status = p.loadReport(ctx, db, r.URL)
		case "/reports":
			p.Heading = "学习报告"
		case "/reviews":
			p.Heading = "版权审核"
			var err error
			p.Rights, err = db.Rights(ctx)
			if err != nil {
				status = http.StatusInternalServerError
			}
		case "/uploads":
			p.Heading = "上传记录"
		default:
			id, err := strconv.ParseInt(strings.TrimPrefix(p.Section, "/courses/"), 10, 64)
			if !strings.HasPrefix(p.Section, "/courses/") || err != nil || id < 1 {
				http.NotFound(w, r)
				return
			}
			raw, err := db.DashboardCourse(ctx, id)
			if err == nil && raw == "" {
				status = http.StatusNotFound
			} else if !decode(raw, err, &p) {
				status = http.StatusInternalServerError
			}
			p.Heading = p.Course.Title
		}
		if status == http.StatusOK && p.Course.ID == 0 && p.Section != "/revenue" && p.Section != "/performance" && p.Section != "/trending" && p.Section != "/chapters" {
			raw, err := db.DashboardOverview(ctx)
			if !decode(raw, err, &p.Overview) {
				status = http.StatusInternalServerError
			}
		}
		if status != http.StatusOK {
			p = page{Section: "error", Heading: map[int]string{400: "筛选条件无效", 404: "找不到这门课程", 500: "暂时无法读取本地数据"}[status]}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		var html bytes.Buffer
		if err := pages.ExecuteTemplate(&html, "layout", p); err != nil {
			http.Error(w, "页面暂时无法显示", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(status)
		_, _ = html.WriteTo(w)
	})
	return mux
}
