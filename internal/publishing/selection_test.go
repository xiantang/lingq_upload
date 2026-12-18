package publishing

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreparedBySource(t *testing.T) {
	root := t.TempDir()
	add := func(folder, fields string) {
		t.Helper()
		dir := filepath.Join(root, folder)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		files := sampleFiles(t)
		files[0].content = `{"title":"The Lighthouse",` + fields + `}`
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.content), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	const book = "https://english-e-reader.net/book/"
	const recording = "https://librivox.org/the-lighthouse-by-example/"
	add("renamed", `"sourceURL":"`+book+`light"`)
	add("recording", `"source_url":"`+recording+`"`)
	add("old--light", `"source":"English-e-reader"`)
	add("unknown", `"author":"Test"`)
	add("bad-url", `"source":"English-e-reader","sourceURL":"`+book+`light?token=bad"`)
	add("conflict", `"sourceURL":"`+book+`light","source_url":"`+recording+`"`)
	add("wrong", `"source":"LibriVox","source_url":"`+book+`light"`)
	add("repeated", `"sourceURL":"`+recording+`","sourceURL":"`+book+`light"`)
	add("nested", `"sourceURL":"https://librivox.org/api/books/"`)
	books, err := preparedReaders(root)
	if err != nil || len(books) != 2 {
		t.Fatalf("unexpected selection: %+v, %v", books, err)
	}
	for url, folder := range map[string]string{book + "light": "renamed", book + "old--light": "old--light"} {
		dir, err := ResolveBook(root, books[url].ID)
		if err != nil || filepath.Base(dir) != folder {
			t.Fatalf("wrong book for %s: %s, %v", url, dir, err)
		}
	}
	add("copy", `"source_url":"`+book+`light"`)
	add("third", `"sourceURL":"`+book+`light"`)
	books, err = preparedReaders(root)
	if b, found := books[book+"light"]; err != nil || !found || b.ID != "" {
		t.Fatalf("ambiguous source selected: %+v, %v", books, err)
	}
}
