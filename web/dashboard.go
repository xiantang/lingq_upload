// Package web renders local analytics and optional publishing forms.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/publishing"
	"lingq_upload/internal/ranking"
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

type page struct {
	CanPublish bool
	Publishing *publishView
	analysis
	lessonList
	inspection
	jobView
	Discovery discoveryView
	rightsDetailView
	Ops                storage.OperationsReport
	Stale, PendingOnly bool
	Section, Heading   string
	Filters            storage.LibraryFilters
	Sources            []string
	Uploads            []upload
	History            []upload `json:"upload_history"`
	Preview            []entry
	Overview           overview
	Course             entry
	Lessons, Courses   []entry
	Total, Page        int
	PageSize           int `json:"page_size"`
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
	"silentLesson": func(duration *int64) bool { return duration != nil && *duration == 0 },
	"audioRef": func(course, lesson int64) any {
		return struct{ CourseID, ID int64 }{course, lesson}
	},
	"discoveryText": discoveryText, "catalogURL": ranking.PublicURL, "num": number, "local": localTime,
	"outcome": uploadLabel, "failure": failureLabel, "duration": duration,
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
func Handler(db *storage.Store, reviews ...string) http.Handler {
	return HandlerWithPublisher(db, nil, reviews...)
}

// HandlerWithPublisher adds explicit form actions only when a worker is configured.
func HandlerWithPublisher(db *storage.Store, publisher *publishing.Service, reviews ...string) http.Handler {
	mux := http.NewServeMux()
	if publisher != nil {
		h := &publishHandler{db: db, service: publisher, nonces: make(map[string]grant)}
		mux.Handle("/publish", h)
		mux.Handle("/publish/", h)
	}
	mux.Handle("/assets/", http.FileServer(http.FS(files)))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "仅支持读取", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		p := page{Section: r.URL.Path, CanPublish: publisher != nil}
		status := http.StatusOK
		switch p.Section {
		case "/", "/courses", "/uploads":
			status = p.loadLibrary(ctx, db, r.URL.RawQuery)
		case "/discovery", "/discovery/weekly":
			status = p.loadDiscovery(ctx, db, r.URL.RawQuery, reviews, time.Now())
		case "/jobs":
			status = p.loadJobs(ctx, db, r.URL.RawQuery, time.Now())
		case "/lessons":
			status = p.loadLessons(ctx, db, r.URL.RawQuery)
		case "/revenue", "/trending", "/performance", "/chapters":
			status = p.loadReport(ctx, db, r.URL)
		case "/reports":
			status = p.loadOperations(ctx, db, r.URL.RawQuery, time.Now())
		case "/reviews":
			p.Heading = "版权审核"
			p.PendingOnly = r.URL.RawQuery == "status=pending"
			if r.URL.RawQuery != "" && !p.PendingOnly {
				status = http.StatusBadRequest
				break
			}
			var err error
			p.Rights, err = db.Rights(ctx)
			p.Overview.ObservedAt = p.Rights.Sync.ObservedAt
			p.Overview.LastSyncAt = p.Rights.Sync.LastSyncAt
			p.Overview.LastStatus = p.Rights.Sync.LastSyncStatus
			if p.PendingOnly {
				courses := p.Rights.Courses[:0]
				for _, c := range p.Rights.Courses {
					if c.Decision == "unverified" {
						courses = append(courses, c)
					}
				}
				p.Rights.Courses = courses
			}
			if err != nil {
				status = http.StatusInternalServerError
			}
		default:
			if id, ok := strings.CutPrefix(p.Section, "/reviews/"); ok {
				status = p.loadRightsDetail(ctx, db, id, r.URL.RawQuery)
				break
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(p.Section, "/courses/"), 10, 64)
			if !strings.HasPrefix(p.Section, "/courses/") || err != nil || id < 1 {
				http.NotFound(w, r)
				return
			}
			raw, err := db.CourseInspection(ctx, id)
			if err == nil && raw == "" {
				status = http.StatusNotFound
			} else if !decode(raw, err, &p) {
				status = http.StatusInternalServerError
			}
			p.inspect(os.Getenv("LINGQ_MEDIA_ROOT"))
			p.Heading = p.Course.Title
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
