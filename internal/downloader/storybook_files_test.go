package downloader

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lingq_upload/internal/discovery"
)

const (
	storyBase = "https://storybookscanada.ca"
	storyPath = "/stories/en/0006/"
	storyMP3  = "/audio/en/0006/en-0006_rain.mp3"
	storyPage = `<h1><span class="def">Rain &amp; Sun</span><span class="l2">Pluie</span></h1>
<h5>Written by: Pat Lane</h5><h5>Read by: Sam Lee</h5>
<h5>Illustrated by: Joan Reed</h5><h5>Language: English</h5><h5>Level: Level 3</h5>
<source src="/audio/en/0006/en-0006_rain.mp3" type="audio/mpeg">
<a rel="license" href="https://creativecommons.org/licenses/by/4.0/">CC BY</a>`
)

func storyInfo() discovery.StorybookMetadata {
	return discovery.StorybookMetadata{Level: 3, Narrator: "Sam Lee", Illustrator: "Joan Reed",
		LicenseURL: "https://creativecommons.org/licenses/by/4.0/", AudioURL: storyBase + storyMP3}
}

type storyFixture struct {
	t *testing.T
	readerFixture
	hits int
}

func (f *storyFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	f.hits++
	if req.URL.Scheme != "https" || req.URL.Host != "storybookscanada.ca" || req.URL.User != nil ||
		req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
		f.t.Fatal("unexpected request or credentials")
	}
	return f.readerFixture.RoundTrip(req)
}

func TestFetchStorybookFiles(t *testing.T) {
	dir := t.TempDir()
	f := &storyFixture{t: t, readerFixture: readerFixture{storyPath: storyPage, storyMP3: "ID3original"}}
	fetch := func(dir string) error {
		return fetchStorybookFiles(context.Background(), storyBase+storyPath, "Rain & Sun", "Pat Lane", storyInfo(), dir, f)
	}
	if err := fetch(dir); err != nil {
		t.Fatal(err)
	}
	checkReaderFiles(t, dir, map[string]string{"story.html": storyPage, "001.mp3": "ID3original"})
	symlink := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), symlink); err != nil {
		t.Fatal(err)
	}
	if fetch(dir) == nil || fetch(symlink) == nil || f.hits != 2 {
		t.Fatal("expected two public downloads and no requests for unsafe destinations")
	}
}

func TestStorybookRejectsChangedMetadataAndRedirects(t *testing.T) {
	f := &storyFixture{t: t, readerFixture: readerFixture{storyPath: storyPage}}
	fetch := func(link string, info discovery.StorybookMetadata) error {
		return fetchStorybookFiles(context.Background(), link, "Rain & Sun", "Pat Lane", info, t.TempDir(), f)
	}
	if fetch("https://other.invalid"+storyPath, storyInfo()) == nil || f.hits != 0 {
		t.Fatal("unexpected request for a foreign story URL")
	}
	bad := storyInfo()
	bad.AudioURL = "https://other.invalid" + storyMP3
	if fetch(storyBase+storyPath, bad) == nil || f.hits > 1 {
		t.Fatal("followed an unverified recording URL")
	}
	for _, change := range []struct{ from, to string }{
		{"Rain &amp; Sun", "Other"}, {"Pat Lane", "Different"}, {"Sam Lee", "Nobody"}, {"Joan Reed", "Another"},
		{"Level 3", "Level 4"}, {"/by/", "/by-nc/"}, {"_rain.mp3", "_new.mp3"}, {"en-0006", "en-0007"},
		{storyPage, "redirect:https://other.invalid/"},
	} {
		dir := t.TempDir()
		f := &storyFixture{t: t, readerFixture: readerFixture{storyPath: strings.ReplaceAll(storyPage, change.from, change.to)}}
		err := fetchStorybookFiles(context.Background(), storyBase+storyPath, "Rain & Sun", "Pat Lane", storyInfo(), dir, f)
		if err == nil || f.hits != 1 {
			t.Fatalf("unexpected audio request after change to %q", change.to)
		}
		checkReaderFiles(t, dir, nil)
	}
	for _, audio := range []string{"<html>error</html>", "redirect:/audio/en/0007/en-0007_other.mp3"} {
		dir := t.TempDir()
		f := &storyFixture{t: t, readerFixture: readerFixture{storyPath: storyPage, storyMP3: audio}}
		if err := fetchStorybookFiles(context.Background(), storyBase+storyPath, "Rain & Sun", "Pat Lane", storyInfo(), dir, f); err == nil || f.hits != 2 {
			t.Fatal("accepted a redirect or an invalid recording")
		}
		checkReaderFiles(t, dir, nil)
	}
}
