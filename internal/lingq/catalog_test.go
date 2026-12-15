package lingq

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	profile = "/v2/profiles/me/"
	mine    = "/v3/en/collections/my/"
	detail  = "/v3/en/collections/10/"
	lessons = detail + "lessons/"
)

func catalogServer(t *testing.T, pages map[string]string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Token fake-key" {
			t.Error("unexpected method or authorization")
		}
		key := r.URL.Path + r.URL.Query().Get("page")
		switch body, ok := pages[key]; {
		case !ok:
			t.Errorf("unexpected request %s", key)
			w.WriteHeader(404)
		case body == "interrupt":
			http.Error(w, "fake-key: private response", 503)
		default:
			fmt.Fprint(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestCatalogOwnershipAndPagination(t *testing.T) {
	base := catalogServer(t, map[string]string{
		profile:                  `{"id":1}`,
		mine + "1":               `{"count":3,"next":"https://example.invalid","results":[{"id":10},{"id":11}]}`,
		mine + "2":               `{"count":3,"next":null,"results":[{"id":12}]}`,
		detail:                   `{"id":10,"sharedById":1,"title":"Story","status":"shared","lessonsCount":3,"date":"2021-01-01","author":"A. Reader","source":{"name":"english-e-reader.net","url":"https://private.invalid/"}}`,
		"/v3/en/collections/11/": `{"id":11,"sharedById":2,"lessonsCount":10}`,
		"/v3/en/collections/12/": `{"id":12,"sharedById":1,"title":"Story","lessonsCount":0}`,
		lessons + "1":            `{"count":3,"next":"page2","results":[{"id":5,"collectionId":10,"viewsCount":0,"status":"private","sharedById":1}]}`,
		lessons + "2":            `{"count":3,"results":[{"id":7,"collectionId":10,"sharedById":2},{"id":6,"collectionId":10}]}`,
	})
	b, err := fetchCatalog(context.Background(), base, "Token fake-key", "en")
	if err != nil {
		t.Fatal(err)
	}
	if b.AccountID != 1 || len(b.Courses) != 2 || b.Courses[1].ID != 12 || len(b.Lessons) != 2 {
		t.Fatalf("unexpected catalog: %+v", b)
	}
	c, l := b.Courses[0], b.Lessons[0]
	if c.Author != "A. Reader" || c.Source != "English-e-reader" || b.Courses[1].Source != "" {
		t.Fatalf("unexpected source or author: %+v", c)
	}
	if c.Visibility != "shared" || c.RemoteDate != "2021-01-01" || l.Visibility != "private" || l.Views == nil || *l.Views != 0 {
		t.Fatalf("inconsistent observations: %+v %+v", c, l)
	}
	if b.Lessons[1].Views != nil || b.Lessons[1].Visibility != "" {
		t.Fatal("missing fields must stay unknown")
	}
	if l.ChapterPosition == nil || *l.ChapterPosition != 1 ||
		b.Lessons[1].ChapterPosition == nil || *b.Lessons[1].ChapterPosition != 3 {
		t.Fatal("positions must preserve pagination and gaps from other owners")
	}
	again, err := fetchCatalog(context.Background(), base, "fake-key", "en")
	if err != nil || !reflect.DeepEqual(b, again) {
		t.Fatalf("rerun changed catalog: %v", err)
	}
}

func TestFilteredFinalChapter(t *testing.T) {
	base := catalogServer(t, map[string]string{
		profile:       `{"id":1}`,
		mine + "1":    `{"count":1,"results":[{"id":10}]}`,
		detail:        `{"id":10,"sharedById":1,"lessonsCount":2}`,
		lessons + "1": `{"count":2,"results":[{"id":5,"collectionId":10},{"id":6,"collectionId":10,"sharedById":2}]}`,
	})
	b, err := fetchCatalog(context.Background(), base, "fake-key", "en")
	if err != nil || len(b.Lessons) != 1 || b.Lessons[0].ChapterPosition != nil {
		t.Fatalf("filtered tail must disable endpoint comparisons: %+v, %v", b, err)
	}
}

func TestRejectPartialCatalog(t *testing.T) {
	for name, tc := range map[string]struct{ key, body string }{
		"unknown owner":   {detail, `{"id":10}`},
		"interrupted":     {lessons + "2", "interrupt"},
		"bad JSON":        {lessons + "2", `{"error":"fake-key"`},
		"repeated":        {lessons + "2", `{"count":2,"results":[{"id":5,"collectionId":10}]}`},
		"missing id":      {lessons + "2", `{"count":2,"results":[{"collectionId":10}]}`},
		"wrong parent":    {lessons + "2", `{"count":2,"results":[{"id":6,"collectionId":99}]}`},
		"missing page":    {lessons + "1", `{"count":2,"results":[{"id":5,"collectionId":10}]}`},
		"count changed":   {lessons + "2", `{"count":1,"results":[]}`},
		"missing results": {mine + "1", `{"count":0}`},
	} {
		t.Run(name, func(t *testing.T) {
			pages := map[string]string{
				profile:       `{"id":1}`,
				mine + "1":    `{"count":1,"results":[{"id":10}]}`,
				detail:        `{"id":10,"sharedById":1,"lessonsCount":2}`,
				lessons + "1": `{"count":2,"next":"next","results":[{"id":5,"collectionId":10}]}`,
			}
			pages[tc.key] = tc.body
			b, err := fetchCatalog(context.Background(), catalogServer(t, pages), "fake-key", "en")
			if err == nil || strings.Contains(err.Error(), "fake-key") || b.AccountID != 1 || len(b.Courses)+len(b.Lessons) != 0 {
				t.Fatalf("expected redacted failure without partial observations, got %+v %v", b, err)
			}
		})
	}
}

func TestRateLimitsAndRedirects(t *testing.T) {
	for name, tc := range map[string]struct {
		code  int
		retry string
		calls int32
	}{
		"retry":        {429, "0", 3},
		"long delay":   {429, "600", 1},
		"redirect":     {302, "", 1},
		"unauthorized": {401, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/bad")
				w.Header().Set("Retry-After", tc.retry)
				http.Error(w, "fake-key", tc.code)
			}))
			defer srv.Close()
			_, err := fetchCatalog(context.Background(), srv.URL, "fake-key", "en")
			if err == nil || strings.Contains(err.Error(), "fake-key") || calls.Load() != tc.calls {
				t.Fatalf("unexpected response: %v, requests %d", err, calls.Load())
			}
		})
	}
}

func TestCancelledCatalog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := fetchCatalog(ctx, catalogServer(t, nil), "fake-key", "en")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("missing cancellation: %v", err)
	}
}

func TestRetryAfterRateLimit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		switch r.URL.Path {
		case profile:
			fmt.Fprint(w, `{"id":8}`)
		case mine:
			fmt.Fprint(w, `{"count":0,"results":[]}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer srv.Close()
	b, err := fetchCatalog(context.Background(), srv.URL, "fake-key", "en")
	if err != nil || b.AccountID != 8 || calls.Load() != 3 {
		t.Fatalf("catalog retry: %v, account %d, requests %d", err, b.AccountID, calls.Load())
	}
}

func TestRejectInvalidInputsBeforeNetwork(t *testing.T) {
	for _, tc := range []struct{ key, lang string }{
		{"", "en"}, {"Token ", "en"}, {"fake-key", "../en"},
	} {
		if _, err := FetchCatalog(context.Background(), tc.key, tc.lang); err == nil {
			t.Fatal("expected input validation error")
		}
	}
}

func TestCatalogTagsAndDuration(t *testing.T) {
	base := catalogServer(t, map[string]string{
		profile:    `{"id":1}`,
		mine + "1": `{"count":1,"results":[{"id":10}]}`,
		detail:     `{"id":10,"sharedById":1,"tags":["adventure","经典"]}`,
		lessons + "1": `{"count":3,"results":[
			{"id":1,"collectionId":10,"duration":3702},
			{"id":2,"collectionId":10,"duration":0},
			{"id":3,"collectionId":10,"duration":null}
		]}`,
	})
	b, err := fetchCatalog(context.Background(), base, "fake-key", "en")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.Courses[0].Tags, []string{"adventure", "经典"}) {
		t.Fatalf("missing course tags: %+v", b.Courses[0])
	}
	for i, want := range []int64{3702, 0} {
		if got := b.Lessons[i].DurationSeconds; got == nil || *got != want {
			t.Errorf("incorrect audio duration on lesson %d", i)
		}
	}
	if b.Lessons[2].DurationSeconds != nil {
		t.Fatal("unknown duration became a number")
	}
}
