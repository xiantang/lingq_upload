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
		// Only the opt-in publisher can accept form submissions. The API
		// and all ordinary dashboard routes remain read-only.
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/publish/") {
			assets.ServeHTTP(w, r)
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
		case path == "/api/revenue", path == "/api/overview", path == "/api/sync":
			if r.URL.RawQuery != "" {
				fail(http.StatusBadRequest)
				return
			}
			switch path {
			case "/api/revenue":
				writeReport(db.Revenue(r.Context(), 0))
				return
			case "/api/sync":
				result, err = db.DashboardSync(r.Context())
			default:
				result, err = db.DashboardOverview(r.Context())
			}
		case path == "/api/courses", path == "/api/uploads":
			filters, filterErr := LibraryFilters(r.URL.RawQuery)
			if filterErr != nil {
				fail(http.StatusBadRequest)
				return
			}
			if path == "/api/uploads" {
				result, err = db.Uploads(r.Context(), filters)
			} else {
				result, err = db.Library(r.Context(), filters)
			}
		case strings.HasPrefix(path, "/api/courses/"), strings.HasPrefix(path, "/api/lessons/"):
			resource, rawID, _ := strings.Cut(strings.TrimPrefix(path, "/api/"), "/")
			id, parseErr := strconv.ParseUint(rawID, 10, 63)
			if parseErr != nil || id == 0 || r.URL.RawQuery != "" {
				fail(http.StatusBadRequest)
				return
			}
			if resource == "lessons" {
				result, err = db.DashboardLesson(r.Context(), int64(id))
			} else {
				result, err = db.DashboardCourse(r.Context(), int64(id))
			}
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

// LibraryFilters parses a course or upload list query for both HTML and JSON.
func LibraryFilters(rawQuery string) (storage.LibraryFilters, error) {
	f := storage.LibraryFilters{Page: 1, PageSize: 25}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return f, err
	}
	for name, args := range values {
		if len(args) != 1 {
			return f, errors.New("repeated library filter")
		}
		value := args[0]
		switch name {
		case "q":
			f.Query = strings.TrimSpace(value)
		case "visibility":
			f.Visibility = value
		case "from":
			f.From = value
		case "to":
			f.To = value
		case "source":
			f.Source = value
		case "outcome":
			f.Outcome = value
		case "page", "page_size":
			n, err := strconv.ParseUint(value, 10, 31)
			if err != nil {
				return f, errors.New("invalid pagination")
			}
			if name == "page" {
				f.Page = int(n)
			} else {
				f.PageSize = int(n)
			}
		default:
			return f, errors.New("unsupported library filter")
		}
	}
	return f, f.Validate()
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
