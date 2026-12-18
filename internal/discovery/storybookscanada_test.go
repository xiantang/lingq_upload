package discovery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
)

const storybookFixture = `<h1><span class="def">Rain &amp; Sun</span><span class="l2">Pluie</span></h1>
<h5><span>Written by:</span> Pat Lane</h5>
<h5><span>Illustrated by:</span> Taylor Reed</h5>
<h5><span>Read by:</span> Sam Lee</h5>
<h5><span>Language:</span> <a href="/stories/en">English</a></h5>
<h5><span>Level:</span> <a href="/stories/en/level3">Level 3</a></h5>
<source src="/audio/en/0006/en-0006_rain.mp3" type="audio/mpeg">
<a rel="license" href="https://creativecommons.org/licenses/by/4.0/">License</a>
<a rel="license" href="https://creativecommons.org/licenses/by/4.0/">License badge</a>
<footer><a href="https://creativecommons.org/licenses/by/4.0/">Site license</a></footer>`

func TestStorybooksCanadaCatalog(t *testing.T) {
	index := `<a href="/stories/en/0006/">Rain</a><a href="/stories/en/0006/">Duplicate</a>
<a href="https://storybookscanada.ca.evil.invalid/stories/en/9999/">Bad host</a>
<a href="/stories/fr/0006/">French</a><a href="/stories/en/level3/">Level</a>
<a href="/stories/en/0007/">Next</a>`
	calls := []string{}
	client := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("credentials sent")
		}
		var body string
		switch r.URL.String() {
		case storybooksCatalog:
			body = index
		case storybooksCatalog + "0006/":
			body = storybookFixture
		case storybooksCatalog + "0007/":
			body = strings.ReplaceAll(strings.ReplaceAll(storybookFixture, "0006", "0007"), "/by/", "/by-nc/")
		default:
			t.Fatalf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	at := time.Now().UTC()
	rows, err := storybooksCanada(context.Background(), client, 2, at, 0)
	if err != nil || len(rows) != 2 || len(calls) != 3 {
		t.Fatalf("catalog: %v, %v", rows, err)
	}
	e := rows[0]
	if e.EditionID != "storybookscanada:en:0006" || e.Document.Title != "Rain & Sun" || e.Storybook.Level != 3 || e.Storybook.Narrator != "Sam Lee" || e.Storybook.Illustrator != "Taylor Reed" || e.Storybook.AudioURL != storybooksHost+"/audio/en/0006/en-0006_rain.mp3" {
		t.Fatalf("incorrect metadata: %+v", e)
	}
	if rows[1].Storybook.LicenseLabel() != "CC BY-NC 4.0" {
		t.Fatal("NC license lost")
	}
	for _, e := range rows {
		if e.Validate() != nil || candidate.Evaluate(*e.Document.Candidate, at).Eligible || e.Document.Candidate.CEFR != nil {
			t.Fatal("catalog incorrectly treated as review")
		}
	}
	data, _ := json.Marshal(rows)
	if restored, err := ParseEntries(data); err != nil || len(restored) != 2 || restored[0].Storybook.LicenseURL != e.Storybook.LicenseURL {
		t.Fatalf("round trip: %v", err)
	}
	calls = nil
	if rows, err := storybooksCanada(context.Background(), client, 1, at, 0); err != nil || len(rows) != 1 || len(calls) != 2 {
		t.Fatal("limit not respected")
	}
}

func TestStorybookMissingAndConflictingMetadata(t *testing.T) {
	link := storybooksCatalog + "0006/"
	at := time.Now()
	// A footer license is not a story license. Foreign recordings are not the English audio.
	missing := strings.ReplaceAll(storybookFixture, `rel="license"`, `class="footer"`)
	missing = strings.ReplaceAll(missing, "/audio/en/0006/", "/audio/fr/0006/")
	e, err := parseStorybook(link, []byte(missing), at)
	if err != nil || e.Storybook.LicenseURL != "" || e.Storybook.AudioURL != "" || len(e.Warnings) != 2 {
		t.Fatalf("missing evidence: %+v %v", e, err)
	}
	for _, bad := range []string{
		strings.Replace(storybookFixture, "Level 3", "Level 9", 1),
		strings.Replace(storybookFixture, ">English<", ">French<", 1),
		"<h1>Challenge</h1>",
		storybookFixture + `<a rel="license" href="https://creativecommons.org/licenses/by-nc/4.0/">Conflicting</a>`,
		storybookFixture + `<source src="/audio/en/0006/en-0006_other.mp3">`,
	} {
		if _, err := parseStorybook(link, []byte(bad), at); err == nil {
			t.Fatal("accepted ambiguous or invalid metadata")
		}
	}
	for _, mutate := range []func(*Entry){
		func(e *Entry) { e.Storybook.AudioURL = "https://evil.invalid/recording.mp3" },
		func(e *Entry) { e.Storybook.AudioURL = storybooksHost + "/audio/en/0007/en-0007_other.mp3" },
		func(e *Entry) { e.Storybook.LicenseURL = "https://creativecommons.org.evil.invalid/licenses/by/4.0/" },
		func(e *Entry) { e.Document.Candidate.Visibility = "shared" },
		func(e *Entry) { e.Document.Candidate.Policy.Allowed = new(bool) },
		func(e *Entry) { e.Source = "englishereader" },
	} {
		e, _ := parseStorybook(link, []byte(storybookFixture), at)
		mutate(&e)
		if e.Validate() == nil {
			t.Fatal("accepted invalid import")
		}
	}
}

func TestStorybooksCanadaFailureAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	client := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<a href="/stories/en/0006/">Story</a>`))}, nil
		}
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader("rate limited"))}, nil
	})}
	if rows, err := storybooksCanada(ctx, client, 1, time.Now(), 0); err == nil || rows != nil || calls != 2 {
		t.Fatal("partial catalog returned or failure retried")
	}
	cancel()
	if _, err := storybooksCanada(ctx, client, 1, time.Now(), time.Hour); err == nil {
		t.Fatal("cancelled discovery succeeded")
	}
}
