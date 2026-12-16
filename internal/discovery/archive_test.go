package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

// Public short-summary response for LibriVox project 200. Tests are offline.
const archiveFixture = `{"alice_in_wonderland_librivox":{"all_time":24155317,"have_data":true,"last_30day":20039,"last_7day":5216}}`

type archiveTransport func(*http.Request) (*http.Response, error)

func (f archiveTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func archiveClient(t *testing.T, status int, body string) *http.Client {
	t.Helper()
	called := false
	return &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		if called || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
			r.URL.String() != "https://be-api.us.archive.org/views/v1/short/alice_in_wonderland_librivox" {
			t.Fatal("unexpected public views request or retry")
		}
		called = true
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func archiveExample() Entry {
	b := libriVoxBook{Title: "Alice", ArchiveURL: "https://archive.org/details/alice_in_wonderland_librivox"}
	return b.entry("200", lvTestTime)
}

func TestArchiveRefresh(t *testing.T) {
	ctx := context.Background()
	entry := archiveExample()
	entry.Document.Candidate.Popularity = []candidate.Observation{{Source: "other", Metric: "plays", ObservedOn: "2025-12-31"}}
	at := lvTestTime.Add(24 * time.Hour)
	first, err := Archive(ctx, archiveClient(t, 200, archiveFixture), entry, at)
	if err != nil {
		t.Fatal(err)
	}
	const empty = `{"alice_in_wonderland_librivox":{"have_data":false,"all_time":0,"last_30day":0,"last_7day":0}}`
	second, err := Archive(ctx, archiveClient(t, 200, empty), first, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	third, err := Archive(ctx, archiveClient(t, 200, archiveFixture), second, at.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Document.Candidate.Popularity) != 1 || entry.CatalogRetrievedAt != nil {
		t.Fatal("mutated original record")
	}
	for i, e := range []Entry{first, second, third} {
		if e.CatalogRetrievedAt == nil || !e.CatalogRetrievedAt.Equal(lvTestTime) || e.RecordingID != entry.RecordingID ||
			!e.RetrievedAt.Equal(at.Add(time.Duration(i)*time.Hour)) || e.Validate() != nil {
			t.Fatal("recording identity or observation time changed")
		}
		unavailable := i == 1
		if !slices.Contains(e.Warnings, "incomplete_sections") || slices.Contains(e.Warnings, "archive_no_data") != unavailable {
			t.Fatalf("warnings %v", e.Warnings)
		}
		m := e.Document.Candidate.Popularity
		if len(m) != 4 || m[0].Source != "other" || m[1].Metric != "views" || *m[1].WindowDays != 30 ||
			m[2].Metric != "views" || *m[2].WindowDays != 7 || m[3].Metric != "views_all_time" || m[3].WindowDays != nil {
			t.Fatalf("unexpected metrics %+v", m)
		}
		for n, want := range []int64{20039, 5216, 24155317} {
			o := m[n+1]
			if o.Source != "internet_archive" || o.ObservedOn != e.RetrievedAt.UTC().Format(time.DateOnly) ||
				(o.Value == nil) != unavailable || o.Value != nil && *o.Value != want {
				t.Fatalf("unexpected count %+v", o)
			}
		}
	}
}

func TestArchiveIdentity(t *testing.T) {
	e := archiveExample()
	at := lvTestTime.Add(time.Hour)
	c := e.Document.Candidate
	c.SourceIDs.LibriVox = "201"
	if _, err := Archive(context.Background(), nil, e, at); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected mismatching recording identifier error, got %v", err)
	}
	c.SourceIDs.LibriVox = "200"
	c.SourceIDs.InternetArchive = "item:bad"
	if _, err := Archive(context.Background(), nil, e, at); err == nil || !strings.Contains(err.Error(), "identifier") {
		t.Fatalf("expected invalid identifier error, got %v", err)
	}
	c.SourceIDs.InternetArchive = ""
	missing, err := Archive(context.Background(), nil, e, at)
	if err != nil || !slices.Contains(missing.Warnings, "archive_missing_id") || missing.Document.Candidate.Popularity[0].Value != nil {
		t.Fatalf("missing identifier %v %v", missing.Warnings, err)
	}
	c.Recording.Chapters = []candidate.Chapter{{Position: 1, MP3URL: "https://archive.org/download/alice_in_wonderland_librivox/track.mp3"}}
	fromTrack, err := Archive(context.Background(), archiveClient(t, 200, archiveFixture), e, at)
	if err != nil || fromTrack.Document.Candidate.SourceIDs.InternetArchive != "alice_in_wonderland_librivox" || c.SourceIDs.InternetArchive != "" {
		t.Fatalf("track identifier %v", err)
	}
	c.SourceIDs.InternetArchive = "different"
	different, err := Archive(context.Background(), nil, e, at)
	if err != nil || !slices.Contains(different.Warnings, "archive_conflicting_ids") {
		t.Fatalf("catalog vs track mismatch %v %v", different.Warnings, err)
	}
	c.SourceIDs.InternetArchive = ""
	c.Recording.Chapters = append(c.Recording.Chapters, candidate.Chapter{Position: 2, MP3URL: "https://archive.org/download/different/track.mp3"})
	conflict, err := Archive(context.Background(), nil, e, at)
	if err != nil || !slices.Contains(conflict.Warnings, "archive_conflicting_ids") || conflict.Document.Candidate.Popularity[0].Value != nil {
		t.Fatalf("ambiguous identifier %v %v", conflict.Warnings, err)
	}
}

func TestArchiveStatus(t *testing.T) {
	at := lvTestTime.Add(time.Hour)
	for _, tc := range []struct {
		name                   string
		status                 int
		body, warning, failure string
	}{
		{"missing record", 404, "secret", "archive_not_found", ""},
		{"zero and unknown", 200, `{"alice_in_wonderland_librivox":{"have_data":true,"last_30day":0}}`, "archive_partial_data", ""},
		{"rate limit", 429, "secret", "", "429"},
		{"redirect", 302, "secret", "", "redirect"},
		{"wrong item", 200, `{"secret":{"have_data":true,"last_30day":20}}`, "", "invalid"},
		{"unknown provenance", 200, `{"alice_in_wonderland_librivox":{"last_30day":0}}`, "", "invalid"},
		{"negative", 200, `{"alice_in_wonderland_librivox":{"have_data":true,"last_7day":-1}}`, "", "invalid"},
		{"malformed", 200, "secret", "", "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Archive(context.Background(), archiveClient(t, tc.status, tc.body), archiveExample(), at)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) || strings.Contains(err.Error(), "secret") || got.Document.Candidate != nil {
					t.Fatalf("unexpected response %v", err)
				}
				return
			}
			if err != nil || !slices.Contains(got.Warnings, tc.warning) {
				t.Fatalf("expected %s, got %v %v", tc.warning, got.Warnings, err)
			}
			metrics := got.Document.Candidate.Popularity
			if (metrics[0].Value != nil) != (tc.status == 200) || metrics[0].Value != nil && *metrics[0].Value != 0 ||
				metrics[1].Value != nil || metrics[2].Value != nil {
				t.Fatal("lost distinction between unavailable and zero")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Archive(ctx, nil, archiveExample(), at); !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation")
	}
}
