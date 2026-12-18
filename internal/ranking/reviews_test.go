package ranking

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReviews(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, "private-name-"+name+".json")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var paths, ids []string
	for _, recording := range []string{"102", "101"} {
		_, _, review := reviewedPair(t, "11", recording)
		data, err := json.Marshal(review)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, write(recording, data))
		ids = append(ids, review.Candidate.ID)
	}
	got, err := LoadReviews(paths)
	if err != nil || len(got) != 2 || got[0].Candidate.ID != ids[0] || got[1].Candidate.ID != ids[1] {
		t.Fatalf("reviews missing or reordered: %v", err)
	}
	if got, err := LoadReviews(nil); err != nil || len(got) != 0 {
		t.Fatalf("unexpected result for empty selection: %v", err)
	}

	link := filepath.Join(dir, "private-name-link.json")
	if err := os.Symlink(paths[0], link); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		dir, link, filepath.Join(dir, "private-name-missing.json"),
		write("empty", nil),
		write("malformed", []byte("private-content")),
		write("missing-candidate", []byte(`{"title":"private-content"}`)),
		write("bad-candidate", []byte(`{"title":"book","candidate":{"private-content":true}}`)),
	} {
		// A bad file must invalidate the entire selection without disclosing private inputs.
		got, err := LoadReviews([]string{paths[0], invalid})
		if err == nil || len(got) != 0 {
			t.Errorf("accepted a partial review batch for %s", filepath.Base(invalid))
			continue
		}
		for _, secret := range []string{dir, "private-name", "private-content"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("private input in review error for %s", filepath.Base(invalid))
			}
		}
	}
}

func TestPublicURL(t *testing.T) {
	for _, raw := range []string{
		"https://gutenberg.org/ebooks/12",
		"https://www.gutenberg.org/ebooks/12",
		"https://librivox.org/lantern/",
		"https://www.librivox.org/lantern/",
		"https://archive.org/details/lantern_123",
		"https://english-e-reader.net/book/lantern--taylor-reed",
	} {
		if got := PublicURL(raw); got != raw {
			t.Errorf("PublicURL(%q) = %q", raw, got)
		}
	}
	for _, raw := range []string{
		"", "javascript:alert(1)", "file:///tmp/data", "//archive.org/details/1",
		"http://librivox.org/book", "https://127.0.0.1/book",
		"https://gutenberg.org.example.net/ebooks/1", "https://archive.org:443/details/1",
		"https://private@archive.org/details/1", "https://archive.org@example.net/details/1",
		"https://librivox.org/book?token=private", "https://librivox.org/book?",
		"https://archive.org/details/1#private", "https://archive.org/details/1#",
		"https://archive.org/details/../private", "https://archive.org/details/%2e%2e/private",
		"https://archive.org/details/%252e%252e/private", "https://archive.org/details/%5Cprivate",
		"https://archive.org/details/%3Fprivate", "https://archive.org/details/%0Aprivate",
		"https://english-e-reader.net/download", "https://english-e-reader.net/book/",
		"https://english-e-reader.net/book/test/extra", "https://english-e-reader.net/book/test?key=x",
		"https://english-e-reader.net.example.org/book/test",
	} {
		if got := PublicURL(raw); got != "" {
			t.Errorf("accepted unsafe link %q", raw)
		}
	}
}
