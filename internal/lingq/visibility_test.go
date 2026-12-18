package lingq

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"lingq_upload/internal/storage"
)

func visibilitySnapshot() storage.Batch {
	one, two, seconds := int64(1), int64(2), int64(12)
	return storage.Batch{
		AccountID: 1, CatalogLanguage: "en", Status: "complete",
		Courses: []storage.Course{{
			ID: 10, Language: "en", Title: "Book", Visibility: "private", Level: "2",
			RemoteDate: "2026-01-01", Tags: []string{"test"}, Author: "Writer", Source: "Press",
		}},
		Lessons: []storage.Lesson{
			{ID: 31, CourseID: 10, Title: "First", Visibility: "private", ChapterPosition: &one, DurationSeconds: &seconds},
			{ID: 27, CourseID: 10, Title: "Second", Visibility: "private", ChapterPosition: &two, RemoteDate: "2026-01-02"},
		},
	}
}

type visibilityFixture struct {
	target, result string
	code           int
	change         func(path string, page int, after bool, fields map[string]any)
}

func (f visibilityFixture) run(t *testing.T, expected storage.Batch, wantWrites int32) (string, error) {
	t.Helper()
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token fake-key" {
			t.Error("invalid authorization")
		}
		if r.Method == http.MethodPost {
			writes.Add(1)
			want := map[string]any{"ids": []any{float64(31), float64(27)}, "status": f.target}
			var body map[string]any
			if r.URL.Path != lessons || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body, want) {
				t.Errorf("unexpected write: %s %+v", r.URL, body)
			}
			if f.code != 0 {
				w.Header().Set("Location", "/do-not-follow")
				http.Error(w, "secret payload", f.code)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method: %s", r.Method)
			http.Error(w, "secret payload", 405)
			return
		}
		after := writes.Load() > 0
		status := "private"
		if after {
			status = f.result
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var body map[string]any
		switch r.URL.Path {
		case profile:
			body = map[string]any{"id": 1}
		case detail:
			body = map[string]any{
				"id": 10, "sharedById": 1, "title": "Book", "status": status, "lessonsCount": 2,
				"level": "2", "tags": []string{"test"}, "date": "2026-01-01",
				"source": map[string]any{"name": "Press"}, "author": "Writer",
			}
		case lessons:
			if page < 1 || page > 2 || r.URL.Query().Get("page_size") != "100" {
				t.Errorf("unexpected page: %s", r.URL)
				http.Error(w, "secret payload", 404)
				return
			}
			lesson := visibilitySnapshot().Lessons[page-1]
			body = map[string]any{
				"id": lesson.ID, "collectionId": 10, "sharedById": 1, "canEdit": true, "title": lesson.Title,
				"status": status, "duration": lesson.DurationSeconds, "date": lesson.RemoteDate, "viewsCount": 40,
				"audio": nil, "sourceUrl": "https://media.example.org/story", "videoUrl": "",
			}
		default:
			t.Errorf("unexpected path: %s", r.URL)
			http.Error(w, "secret payload", 404)
			return
		}
		if f.change != nil {
			f.change(r.URL.Path, page, after, body)
		}
		if r.URL.Path == lessons {
			body = map[string]any{"count": 2, "results": []any{body}}
			if page == 1 {
				body["next"] = "https://do-not-follow.invalid/"
			}
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	c, err := newClient(srv.URL, "fake-key")
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.setVisibility(context.Background(), expected, f.target)
	if n := writes.Load(); n != wantWrites {
		t.Errorf("got %d writes, want %d", n, wantWrites)
	}
	if err != nil && (strings.Contains(err.Error(), "fake-key") || strings.Contains(err.Error(), "secret")) {
		t.Fatal("unsafe error text")
	}
	return got, err
}

func TestSetVisibilityConfirmsRemoteState(t *testing.T) {
	for _, tt := range []struct {
		target, result string
		writes         int32
	}{
		{"private", "private", 0},
		{"external", "external", 1},
		{"shared", "pending", 1},
		{"shared", "shared", 1},
	} {
		t.Run(tt.result, func(t *testing.T) {
			f := visibilityFixture{target: tt.target, result: tt.result}
			if got, err := f.run(t, visibilitySnapshot(), tt.writes); err != nil || got != tt.result {
				t.Fatalf("unexpected state %q, %v", got, err)
			}
		})
	}
	b := visibilitySnapshot()
	b.Courses[0].Visibility, b.Lessons[0].Visibility = "shared", "shared"
	f := visibilityFixture{target: "private", result: "private", change: func(path string, page int, after bool, v map[string]any) {
		if !after && (path == detail || page == 1) {
			v["status"] = "shared"
		}
	}}
	if got, err := f.run(t, b, 1); err != nil || got != "private" {
		t.Fatalf("mixed course unable to return to private: %q, %v", got, err)
	}
}

func TestSetVisibilityRejectsChangedInventory(t *testing.T) {
	for _, tt := range []struct {
		path, key string
		value     any
	}{
		{profile, "id", 7}, {detail, "id", 99}, {detail, "sharedById", 4},
		{detail, "lessonsCount", 3}, {detail, "author", "Other"}, {detail, "status", "pending"},
		{lessons, "id", 31}, {lessons, "collectionId", 42}, {lessons, "sharedById", nil},
		{lessons, "canEdit", false}, {lessons, "date", "changed"}, {lessons, "title", "Changed"},
		{lessons, "status", "shared"}, {lessons, "duration", 54},
	} {
		t.Run(tt.path+tt.key, func(t *testing.T) {
			f := visibilityFixture{target: "shared", change: func(path string, page int, after bool, v map[string]any) {
				if path == tt.path && page != 1 {
					v[tt.key] = tt.value
				}
			}}
			if got, err := f.run(t, visibilitySnapshot(), 0); got != "" || !errors.Is(err, ErrVisibilityChanged) {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestSetVisibilityRejectsInvalidSnapshot(t *testing.T) {
	for _, change := range []func(*storage.Batch){
		func(b *storage.Batch) { b.Status = "failed" },
		func(b *storage.Batch) { b.Courses = nil },
		func(b *storage.Batch) { b.CatalogLanguage = "fr" },
		func(b *storage.Batch) { b.Lessons = nil },
		func(b *storage.Batch) { b.Lessons[1].ID = b.Lessons[0].ID },
		func(b *storage.Batch) { b.Lessons[1].ChapterPosition = nil },
		func(b *storage.Batch) { b.Lessons[1].Visibility = "" },
	} {
		b := visibilitySnapshot()
		change(&b)
		if _, err := (client{}).setVisibility(context.Background(), b, "shared"); err != ErrVisibilityChanged {
			t.Errorf("expected invalid snapshot, got %v", err)
		}
	}
	for _, target := range []string{"", "Shared", "pending", "shared "} {
		if _, err := (client{}).setVisibility(context.Background(), visibilitySnapshot(), target); err != ErrVisibilityChanged {
			t.Errorf("accepted invalid target %q", target)
		}
	}
}

func TestSetVisibilityExternalRejectsHostedOrUnknownMedia(t *testing.T) {
	for _, change := range []func(map[string]any){
		func(v map[string]any) { v["audio"] = "https://lingq.com/hosted.mp3" },
		func(v map[string]any) { delete(v, "audio") },
		func(v map[string]any) { v["sourceUrl"] = "" },
		func(v map[string]any) { v["sourceUrl"] = "https://www.lingq.com/lesson" },
		func(v map[string]any) { v["sourceUrl"] = "javascript:alert(1)" },
		func(v map[string]any) { v["sourceUrl"] = "https://user:secret@example.org/" },
	} {
		f := visibilityFixture{target: "external", change: func(_ string, page int, _ bool, v map[string]any) {
			if page == 2 {
				change(v)
			}
		}}
		if _, err := f.run(t, visibilitySnapshot(), 0); err != ErrExternalSource {
			t.Errorf("expected external media error, got %v", err)
		}
	}
}

func TestSetVisibilityDoesNotRetryUncertainWrites(t *testing.T) {
	for _, code := range []int{0, 307, 429, 503} {
		f := visibilityFixture{target: "shared", code: code, result: "shared", change: func(_ string, page int, after bool, v map[string]any) {
			if after && page == 2 {
				v["status"] = "private"
			}
		}}
		if got, err := f.run(t, visibilitySnapshot(), 1); got != "" || err != ErrVisibilityUncertain {
			t.Errorf("HTTP %d yielded %q, %v", code, got, err)
		}
	}
}
