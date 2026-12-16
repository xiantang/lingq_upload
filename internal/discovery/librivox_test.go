package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

var lvTestTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("SGT", 8*3600))

func TestLibriVoxReadings(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/catalog" || q.Get("title") != "^Lantern & Sea" || q.Get("format") != "json" ||
			q.Get("extended") != "1" || q.Get("sort_order") != "asc" || q.Get("limit") != "2" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected catalog request %s", r.URL)
		}
		switch q.Get("offset") {
		case "0":
			fmt.Fprint(w, `{"books":[
				{"id":"1","language":"French"},
				{"id":"2","language":"English","title":"Lantern &amp; Sea",
				"url_text_source":"https://www.gutenberg.org/etext/123",
				"url_librivox":"https://librivox.org/lantern-sea/",
				"url_iarchive":"https://www.archive.org/details/test_solo",
				"authors":[{"first_name":"A.","last_name":"Writer"}],
				"num_sections":"1","totaltimesecs":720,
				"sections":[{"title":"The Shore","section_number":"1","playtime":"720",
					"listen_url":"https://archive.org/download/test_solo/01.mp3",
					"readers":[{"display_name":"Reader One"}]}]}
			]}`)
		case "2":
			fmt.Fprint(w, `{"books":[
				{"id":2,"language":"English","title":"Repeat"},
				{"id":3,"language":"English","title":"Lantern &amp; Sea (abridged)",
				"url_text_source":"https://www.gutenberg.org/ebooks/123",
				"authors":[{"last_name":"Various"},{"first_name":"Other","last_name":"Author"}],
				"num_sections":2,"totaltimesecs":"360",
				"sections":[{"section_number":2,"title":"At sea","playtime":260,
					"listen_url":"https://archive.org/download/test_collab/02.mp3",
					"readers":[{"display_name":"Reader One"},{"display_name":"Reader Two"}]},
					{"section_number":1,"title":"Depart","playtime":100,
					"listen_url":"https://archive.org/download/test_collab/01.mp3",
					"readers":[{"display_name":"Reader One"}]}]}
			]}`)
		default:
			t.Errorf("unexpected page %s", r.URL)
			w.WriteHeader(500)
		}
	}))
	defer s.Close()
	got, err := searchLibriVox(context.Background(), s.Client(), s.URL+"/catalog", " Lantern & Sea ", 2, lvTestTime, 0)
	if err != nil || len(got) != 2 {
		t.Fatalf("unexpected readings %v %v", got, err)
	}
	for i, e := range got {
		id := fmt.Sprintf("librivox:%d", i+2)
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
		c := e.Document.Candidate
		if e.Source != "librivox" || e.WorkID != id || e.RecordingID != id || c.ID != id || c.Visibility != "private" ||
			c.SourceIDs.Gutenberg != "123" || !e.RetrievedAt.Equal(lvTestTime) || len(e.Warnings) != 0 ||
			e.ExpectedSections == nil || *e.ExpectedSections != i+1 || c.Recording.Language != "en" || len(c.Assets) != 0 {
			t.Fatalf("unexpected observation: %+v", e)
		}
	}
	solo := got[0].Document.Candidate
	if got[0].SourceURL != "https://librivox.org/lantern-sea/" || got[0].TextURL != "https://www.gutenberg.org/etext/123" ||
		solo.SourceIDs.InternetArchive != "test_solo" || solo.Work.Title != "Lantern & Sea" ||
		!slices.Equal(solo.Work.Authors, []string{"A. Writer"}) || !slices.Equal(solo.Recording.Narrators, []string{"Reader One"}) ||
		solo.Recording.DurationSeconds == nil || *solo.Recording.DurationSeconds != 720 || len(solo.Recording.Chapters) != 1 ||
		solo.Recording.Chapters[0].MP3URL != "https://archive.org/download/test_solo/01.mp3" {
		t.Fatalf("solo reading: %+v", solo)
	}
	other := got[1].Document.Candidate
	if !slices.Equal(other.Work.Authors, []string{"Various", "Other Author"}) ||
		other.SourceIDs.InternetArchive != "test_collab" || other.Recording.Title != "Lantern & Sea (abridged)" ||
		!slices.Equal(other.Recording.Narrators, []string{"Reader One", "Reader Two"}) ||
		len(other.Recording.Chapters) != 2 || other.Recording.Chapters[0].Title != "Depart" ||
		other.Recording.Chapters[0].DurationSeconds == nil || *other.Recording.Chapters[0].DurationSeconds != 100 {
		t.Fatalf("collaboration: %+v", other.Recording)
	}
}

func TestLibriVoxIncompleteSections(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "10" {
			t.Error("wrong default page size")
		}
		fmt.Fprint(w, `{"books":[
			{"id":"7","language":"English","title":"Lantern",
			"url_librivox":"https://user:secret@librivox.org/book/",
			"url_text_source":"https://gutenberg.org/ebooks/1?token=secret",
			"url_iarchive":"https://archive.org.example.org/details/fake",
			"num_sections":"3","sections":[
			{"section_number":"1","title":"A","playtime":"0","listen_url":"https://example.org/1.mp3?token=secret"},
			{"section_number":"3","title":"B","listen_url":"https://example.org/3.mp3"},
			{"section_number":"3","title":"Repeated"},{}]},
			{"id":"8","language":"English","sections":null},
			{"id":"9","language":"Multilingual"},
			{"id":"10"}
		]}`)
	}))
	defer s.Close()
	got, err := searchLibriVox(context.Background(), s.Client(), s.URL, "^Lantern", 0, lvTestTime, 0)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v %v", got, err)
	}
	for _, e := range got {
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
		c := e.Document.Candidate
		if !slices.Contains(e.Warnings, "incomplete_sections") || c.Recording.DurationSeconds != nil ||
			c.SourceIDs.InternetArchive != "" || c.SourceIDs.Gutenberg != "" || e.TextURL != "" || strings.Contains(e.SourceURL, "secret") {
			t.Fatalf("unknown data lost: %+v", e)
		}
	}
	chs := got[0].Document.Candidate.Recording.Chapters
	if len(chs) != 2 || chs[0].MP3URL != "" || chs[0].DurationSeconds == nil || *chs[0].DurationSeconds != 0 ||
		chs[1].Position != 3 || chs[1].DurationSeconds != nil || got[1].ExpectedSections != nil {
		t.Fatalf("unexpected chapters: %+v", chs)
	}
}

func TestLibriVoxUnambiguousSourcePaths(t *testing.T) {
	for _, suffix := range []string{
		"../../ebooks/456", "./track.mp3", "%2e%2E/456", ".%2e/456",
		"part%2Fother", "part%2fother", "%5Cother", "%252e%252e/456",
	} {
		b := libriVoxBook{
			TextURL:    "https://www.gutenberg.org/ebooks/123/" + suffix,
			ArchiveURL: "https://archive.org/details/item/" + suffix,
		}
		e := b.entry("1", lvTestTime)
		ids := e.Document.Candidate.SourceIDs
		if e.TextURL != "" || ids.Gutenberg != "" || ids.InternetArchive != "" {
			t.Errorf("derived a source from ambiguous path %q", suffix)
		}
	}
	b := libriVoxBook{TextURL: "https://www.gutenberg.org/files/123/book%20name.txt"}
	ids := b.entry("1", lvTestTime).Document.Candidate.SourceIDs
	if ids.Gutenberg != "123" || ids.InternetArchive != "" {
		t.Fatalf("unexpected IDs for a valid source with no archive: %+v", ids)
	}
}

func TestLibriVoxErrorsAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  int
		body  string
		empty bool
	}{
		{"empty", 200, `{"books":[]}`, true},
		{"no hits", 404, `{"error":"Audiobooks could not be found"}`, true},
		{"bad route", 404, `{"error":"unexpected secret"}`, false},
		{"throttled", 429, "secret", false},
		{"missing data", 200, `{"wrong_key":[]}`, false},
		{"malformed", 200, "secret", false},
		{"missing id", 200, `{"books":[{"language":"English"}]}`, false},
		{"repeated page", 200, `{"books":[{"id":"1","language":"French"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			got, err := searchLibriVox(context.Background(), s.Client(), s.URL, "test", 1, lvTestTime, 0)
			if len(got) != 0 || (err == nil) != tc.empty || (err != nil && strings.Contains(err.Error(), "secret")) {
				t.Fatalf("unexpected result %v %v", got, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SearchLibriVox(ctx, http.DefaultClient, "Example", 3, lvTestTime); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search: %v", err)
	}
}
