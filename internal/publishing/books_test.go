package publishing

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type bookPart struct{ name, content string }

func sampleEPUB(t *testing.T, href string, extra ...bookPart) string {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	files := []bookPart{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OPS/edition.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		{"OPS/edition.opf", `<package xmlns="http://www.idpf.org/2007/opf"><manifest><item href="` + href + `" id="c" media-type="application/xhtml+xml"/></manifest></package>`},
		{"OPS/Chapter 1.xhtml", "<p>Chapter 1</p>"},
	}
	for _, f := range append(files, extra...) {
		out, err := w.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(out, f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func sampleFiles(t *testing.T) []bookPart {
	return []bookPart{
		{"metadata.json", `{"title":"The Lighthouse","tags":["test"]}`},
		{"The Lighthouse.epub", sampleEPUB(t, "Chapter%201.xhtml")},
		{"01 - Arrival.mp3", "track"},
	}
}

func bookForm(t *testing.T, field string, parts []bookPart) *multipart.Reader {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		f, err := w.CreateFormFile(field, p.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, p.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return multipart.NewReader(&b, w.Boundary())
}

func TestReceiveBook(t *testing.T) {
	root := t.TempDir()
	parts := append(sampleFiles(t), bookPart{"cover.jpg", "cover"}, bookPart{"02.mp3", "track"})
	b, err := ReceiveBook(root, bookForm(t, "files", parts))
	if err != nil || b.Title != "The Lighthouse" || b.Tracks != 2 || len(b.ID) != 64 {
		t.Fatalf("received %+v, %v", b, err)
	}
	all, err := Books(root)
	if err != nil || len(all) != 1 || all[0] != b {
		t.Fatalf("listed %+v, %v", all, err)
	}
	dir, err := ResolveBook(root, b.ID)
	if err != nil || !filepath.IsAbs(dir) || filepath.Base(dir) == b.ID {
		t.Fatalf("resolved directory %s, %v", dir, err)
	}
	for _, f := range append(parts, bookPart{"", ""}) {
		info, err := os.Stat(filepath.Join(dir, f.name))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("unsafe file %s", f.name)
		}
	}
	for _, id := range []string{"", "../" + b.ID, filepath.Base(dir), dir, strings.Repeat("a", 64)} {
		if _, err := ResolveBook(root, id); err == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "02.mp3"), []byte("different track"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveBook(root, b.ID); err == nil {
		t.Fatal("stale selection accepted")
	}
}

func TestReceiveBookRejectsAndCleansUp(t *testing.T) {
	root := t.TempDir()
	valid := sampleFiles(t)
	for _, tc := range []struct {
		name  string
		field string
		parts []bookPart
	}{
		{"empty", "files", nil},
		{"different form field", "course", valid},
		{"missing metadata", "files", valid[1:]},
		{"missing tracks", "files", valid[:2]},
		{"sibling", "files", append(valid, bookPart{"../extra.mp3", "x"})},
		{"folder", "files", append(valid, bookPart{"folder/extra.mp3", "x"})},
		{"backslash", "files", append(valid, bookPart{`folder\extra.mp3`, "x"})},
		{"hidden", "files", append(valid, bookPart{".hidden.mp3", "x"})},
		{"empty track", "files", append(valid, bookPart{"extra.mp3", ""})},
		{"wrong type", "files", append(valid, bookPart{"script.py", "x"})},
		{"duplicates", "files", append(valid, valid[2])},
		{"covers", "files", append(valid, bookPart{"cover.jpg", "x"}, bookPart{"cover.png", "y"})},
		{"second EPUB", "files", append(valid, bookPart{"second.epub", valid[1].content})},
		{"blank title", "files", append(valid[1:], bookPart{"metadata.json", `{"title":" "}`})},
		{"large metadata", "files", append(valid[1:], bookPart{"metadata.json", valid[0].content + strings.Repeat(" ", maxMetadata)})},
		{"fake EPUB", "files", []bookPart{valid[0], valid[2], {"broken.epub", "invalid"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReceiveBook(root, bookForm(t, tc.field, tc.parts)); err == nil {
				t.Fatal("invalid upload accepted")
			}
			if files, err := os.ReadDir(root); err != nil || len(files) > 0 {
				t.Fatalf("staging files left behind: %v, %v", files, err)
			}
		})
	}
}

func TestBookRejectsUnsafeEPUB(t *testing.T) {
	root := t.TempDir()
	for i, z := range []string{
		sampleEPUB(t, "https://example.org/book.xhtml"),
		sampleEPUB(t, "file:///outside.xhtml"),
		sampleEPUB(t, "..%2f..%2foutside"),
		sampleEPUB(t, "Chapter%201.xhtml", bookPart{"../escaped", "data"}),
		sampleEPUB(t, "Chapter%201.xhtml", bookPart{"OPS/Chapter 1.xhtml", "duplicate"}),
		sampleEPUB(t, "Chapter%201.xhtml", bookPart{"image.png", strings.Repeat("A", (32<<20)+1)}),
	} {
		file := filepath.Join(root, "book.epub")
		if err := os.WriteFile(file, []byte(z), 0600); err != nil {
			t.Fatal(err)
		}
		if validEPUB(file) {
			t.Fatalf("unsafe archive %d accepted", i)
		}
	}
}

func TestBookSplitTracksAndLinks(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "my-book")
	split := filepath.Join(dir, "my-book_splitted")
	if err := os.MkdirAll(split, 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range append(sampleFiles(t), bookPart{"my-book_splitted/1.mp3", "one"}, bookPart{"my-book_splitted/2.mp3", "two"}, bookPart{"old.zip", "archive"}) {
		if err := os.WriteFile(filepath.Join(dir, p.name), []byte(p.content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := Books(root)
	if err != nil || len(list) != 1 || list[0].Tracks != 2 {
		t.Fatalf("split tracks: %+v, %v", list, err)
	}
	if _, err := ResolveBook(root, list[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{filepath.Join(root, "second"), filepath.Join(dir, "cover.jpg"), filepath.Join(split, "3.mp3")} {
		if err := os.Symlink(dir, entry); err != nil {
			t.Fatal(err)
		}
		current, err := Books(root)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(entry) == root {
			if len(current) != 1 {
				t.Fatal("accepted directory link")
			}
			if _, err := Books(entry); err == nil {
				t.Fatal("accepted a linked root")
			}
		} else {
			if len(current) != 0 {
				t.Fatal("accepted a media symlink")
			}
			if _, err := ResolveBook(root, list[0].ID); err == nil {
				t.Fatal("resolved linked media")
			}
		}
		if err := os.Remove(entry); err != nil {
			t.Fatal(err)
		}
	}
}
