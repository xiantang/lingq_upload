package web

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/storage"
)

func TestStorybooksDiscoverySelection(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	discoveryFixture(t, db, dir)
	e := storybooksBrowserEntry()
	if err := db.ImportDiscovery(context.Background(), []discovery.Entry{e}); err != nil {
		t.Fatal(err)
	}
	h := Handler(db, dir)
	body := discoveryGET(t, h, "?state=graded&source=storybookscanada", 200)
	for _, want := range []string{"New Story", "CC BY-NC 3.0", "含使用限制", "非 CEFR", "Reader &lt;script&gt;", e.Storybook.AudioURL, "尚未核查"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(body, "Rain at Sea") || strings.Contains(body, "Reader <script>") {
		t.Fatal("source filtering or escaping failed")
	}
	if strings.Contains(discoveryGET(t, h, "?state=graded&source=englishereader", 200), "New Story") {
		t.Fatal("Storybooks leaked into English e-Reader selection")
	}
	if !strings.Contains(discoveryGET(t, h, "?source=storybookscanada&q=Reader", 200), "New Story") {
		t.Fatal("narrator search failed")
	}
	if strings.Contains(discoveryGET(t, h, "?source=storybookscanada&q=absent", 200), "New Story") {
		t.Fatal("search filter failed")
	}
	discoveryGET(t, h, "?source=unknown", 400)
}

func storybooksBrowserEntry() discovery.Entry {
	const link = "https://storybookscanada.ca/stories/en/0006/"
	const id = "storybookscanada:en:0006"
	return discovery.Entry{Source: "storybookscanada", SourceURL: link, WorkID: id, EditionID: id, RetrievedAt: time.Now().UTC(),
		Storybook: &discovery.StorybookMetadata{Level: 3, LicenseURL: "https://creativecommons.org/licenses/by-nc/3.0/", AudioURL: "https://storybookscanada.ca/audio/en/0006/en-0006_story.mp3", Narrator: "Reader <script>"},
		Document:  candidate.Document{Title: "New Story", Author: "Story Author", Source: "Storybooks Canada", SourceURL: link, Level: "Storybooks Canada Level 3", Candidate: &candidate.Candidate{Version: 1, ID: id, Visibility: "private"}}}
}
