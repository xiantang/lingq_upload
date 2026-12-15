// Package dashboard exposes a loopback-only view of the local LingQ catalog.
package dashboard

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"lingq_upload/internal/storage"
)

// New serves the read-only analytics API and passes other paths to assets.
func New(db *storage.Store, assets http.Handler) http.Handler {
	if assets == nil {
		assets = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
			http.Error(w, "local access only", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		path := r.URL.Path
		if path != "/api" && !strings.HasPrefix(path, "/api/") {
			assets.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fail := func(status int) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
		}
		writeReport := func(report any, err error) {
			if err != nil {
				fail(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(report)
		}
		var result string
		var err error
		switch {
		case path == "/api/trending" || path == "/api/performance" || path == "/api/chapters":
			days, err := ReportDays(r.URL.RawQuery)
			if err != nil {
				fail(http.StatusBadRequest)
				return
			}
			switch path {
			case "/api/chapters":
				writeReport(db.Chapters(r.Context(), days))
			case "/api/trending":
				writeReport(db.Trending(r.Context(), days))
			default:
				writeReport(db.Performance(r.Context(), days))
			}
			return
		case path == "/api/revenue":
			if r.URL.RawQuery != "" {
				fail(http.StatusBadRequest)
				return
			}
			writeReport(db.Revenue(r.Context(), 0))
			return
		case path == "/api/overview":
			result, err = db.DashboardOverview(r.Context())
		case path == "/api/courses":
			values, parseErr := url.ParseQuery(r.URL.RawQuery)
			q, visibility, page, size, filterErr := ParseFilters(values)
			if parseErr != nil || filterErr != nil {
				fail(http.StatusBadRequest)
				return
			}
			result, err = db.DashboardCourses(r.Context(), q, visibility, page, size)
		case strings.HasPrefix(path, "/api/courses/"):
			id, parseErr := strconv.ParseInt(strings.TrimPrefix(path, "/api/courses/"), 10, 64)
			if parseErr != nil || id <= 0 {
				fail(http.StatusBadRequest)
				return
			}
			result, err = db.DashboardCourse(r.Context(), id)
		default:
			fail(http.StatusNotFound)
			return
		}
		switch {
		case err != nil:
			fail(http.StatusInternalServerError)
		case result == "":
			fail(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, result)
		}
	})
}

// ParseFilters validates URL parameters shared by the HTML and JSON course lists.
func ParseFilters(values url.Values) (query, visibility string, page, pageSize int, err error) {
	query = strings.TrimSpace(values.Get("q"))
	visibility = values.Get("visibility")
	page, pageSize = 1, 25
	if values.Has("page") {
		page, _ = strconv.Atoi(values.Get("page"))
	}
	if values.Has("page_size") {
		pageSize, _ = strconv.Atoi(values.Get("page_size"))
	}
	if len(query) > 512 || !utf8.ValidString(query) || page < 1 || page > 1000000 || pageSize < 1 || pageSize > 100 {
		err = errors.New("invalid course filters")
	}
	switch visibility {
	case "", "private", "shared", "unknown", "other":
	default:
		err = errors.New("invalid visibility")
	}
	return
}

// ReportDays parses a report window. An omitted window defaults to lifetime.
func ReportDays(rawQuery string) (int, error) {
	q, err := url.ParseQuery(rawQuery)
	if err == nil && !q.Has("days") {
		return 0, nil
	}
	if err == nil && len(q["days"]) == 1 {
		switch q.Get("days") {
		case "0", "1", "7", "30", "90":
			return strconv.Atoi(q.Get("days"))
		}
	}
	return 0, errors.New("expected one report window of 0, 1, 7, 30 or 90 days")
}
