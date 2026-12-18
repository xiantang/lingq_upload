package downloader

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	readerTestURL  = englishEReaderBaseURL + "/book/my--book"
	readerDownload = "/download?link=my--book&format="
	readerTestPage = `<a data-value="epub">EPUB</a><a onclick="downloadFileByFormat('mp3zip')">Audio</a>`
)

type readerFixture map[string]string

func (f readerFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
		return nil, fmt.Errorf("unexpected reader request")
	}
	data, ok := f[r.URL.RequestURI()]
	status := http.StatusOK
	h := make(http.Header)
	if !ok {
		status = http.StatusNotFound
	} else if strings.HasPrefix(data, "redirect:") {
		h.Set("Location", strings.TrimPrefix(data, "redirect:"))
		status = http.StatusFound
	}
	return &http.Response{Request: r, StatusCode: status, Header: h,
		Body: io.NopCloser(strings.NewReader(data)), ContentLength: -1}, nil
}

func readerZip(t *testing.T, names ...string) string {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range names {
		h := &zip.FileHeader{Name: name}
		if name == "link.mp3" {
			h.SetMode(os.ModeSymlink | 0600)
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := io.WriteString(w, "ID3"+name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func checkReaderFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != len(want) {
		t.Fatalf("files = %v, expected %d files, error %v", files, len(want), err)
	}
	for name, value := range want {
		filename := filepath.Join(dir, name)
		b, err := os.ReadFile(filename)
		if err != nil || string(b) != value {
			t.Errorf("%s = %q (%v), want %q", name, b, err, value)
		}
		if info, err := os.Stat(filename); err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("wrong permissions for %s", name)
		}
	}
}

func TestFetchReaderFilesZip(t *testing.T) {
	dir := t.TempDir()
	f := readerFixture{
		"/book/my--book": readerTestPage + `<li><a href="/level/starter">A1 starter</a></li>
			<h3><p><a href="/level/elementary">A2 Elementary</a></p></h3>
			<meta property="og:image" content="https://english-e-reader.net/covers/My_Book.jpg">`,
		readerDownload + "epub": "redirect:/booklink/book.epub",
		"/booklink/book.epub":   "PK\x03\x04sample",
		readerDownload + "mp3zip": readerZip(t, "Book/", "Book/3.mp3", "Book/02.MP3", "Book/1.mp3",
			"Book/cover.jpg", "Book/notes.txt", "Book/book.cue", "__MACOSX/._book.mp3"),
		"/covers/My_Book.jpg": "\xff\xd8\xffcover",
	}
	if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err != nil {
		t.Fatal(err)
	}
	checkReaderFiles(t, dir, map[string]string{
		"book.epub": "PK\x03\x04sample", "cover.jpg": "\xff\xd8\xffcover", "level.json": `{"level":"Beginner 2"}`,
		"001.mp3": "ID3Book/1.mp3", "002.mp3": "ID3Book/02.MP3", "003.mp3": "ID3Book/3.mp3",
	})
}

func TestFetchReaderFilesSingle(t *testing.T) {
	dir := t.TempDir()
	f := readerFixture{
		"/book/my--book": `<a href="/download?link=my--book&amp;format=epub">EPUB</a>
			<a onclick="downloadFileByFormat('mp3')">MP3</a><a onclick="downloadFileByFormat('cue')">CUE</a>`,
		readerDownload + "epub": "PK\x03\x04sample",
		readerDownload + "mp3":  "ID3audio",
		readerDownload + "cue":  "FILE \"other.mp3\" MP3\n TRACK 01 AUDIO\n",
	}
	if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"book.epub": "PK\x03\x04sample", "001.mp3": "ID3audio",
		"001.cue": "FILE \"001.mp3\" MP3\n TRACK 01 AUDIO\n"}
	checkReaderFiles(t, dir, want)
	if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err == nil {
		t.Fatal("accepted populated directory")
	}
	checkReaderFiles(t, dir, want)
}

func TestFetchReaderFilesRejectsArchive(t *testing.T) {
	tooMany := make([]string, maxReaderTracks+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("%d.mp3", i)
	}
	for _, names := range [][]string{
		{"../a.mp3"}, {"/tmp/b.mp3"}, {"c:/file.mp3"}, {`..\a.mp3`}, {"link.mp3"}, {"folder/sub/a.mp3"},
		{"a/1.mp3", "b/2.mp3"}, {"1.mp3", "1.MP3"}, {"a.mp3", "../bad.txt"}, {"notes.txt"}, tooMany,
		{"1.mp3", "3.mp3"}, {"1.mp3", "01.mp3"}, {"one.mp3", "two.mp3"}, {"disc1-1.mp3", "disc1-2.mp3"},
	} {
		f := readerFixture{"/book/my--book": readerTestPage, readerDownload + "epub": "PK\x03\x04sample",
			readerDownload + "mp3zip": readerZip(t, names...)}
		dir := t.TempDir()
		if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err == nil {
			t.Errorf("accepted invalid archive starting with %q", names[0])
		}
		checkReaderFiles(t, dir, nil)
	}
}

func TestFetchReaderFilesRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{readerTestURL + "?x", readerTestURL + "/..", "https://example.invalid/book/my--book",
		"http://english-e-reader.net/book/my--book", "/book/my--book"} {
		if err := fetchReaderFiles(context.Background(), raw, t.TempDir(), readerFixture{}); err == nil || !strings.Contains(err.Error(), "book URL") {
			t.Fatalf("accepted %q", raw)
		}
	}
	for _, data := range []string{
		"redirect:https://other.invalid/booklink/private", "redirect:http://english-e-reader.net/booklink/private",
		"redirect:https://user@english-e-reader.net/booklink/private", "redirect:/download?link=my--book&format=epub",
		"<html>not a book</html>",
	} {
		f := readerFixture{"/book/my--book": readerTestPage, readerDownload + "epub": data,
			readerDownload + "mp3zip": readerZip(t, "a.mp3"), "/booklink/private": "PK\x03\x04sample"}
		dir := t.TempDir()
		if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("unexpected error %v", err)
		}
		checkReaderFiles(t, dir, nil)
	}
	dir := t.TempDir()
	f := readerFixture{"/book/my--book": readerTestPage + strings.Repeat(" ", readerPageLimit)}
	if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err == nil || !strings.Contains(err.Error(), "page") {
		t.Fatalf("unbounded page: %v", err)
	}
	if err := saveReaderFile(dir, "001.mp3", strings.NewReader("ID3excess"), 4); err == nil {
		t.Fatal("ignored streaming limit")
	}
}

func TestReaderRejectsExternalCueReferences(t *testing.T) {
	for _, cue := range []string{
		"FILE x.mp3 MP3\rFILE ../other.mp3 MP3",
		"FILE x.mp3 MP3\nCDTEXTFILE /outside",
		"FILE x.mp3 MP3\n\x00hidden",
	} {
		if err := saveReaderFile(t.TempDir(), "001.cue", strings.NewReader(cue), readerCueLimit); err == nil {
			t.Errorf("accepted %q", cue)
		}
	}
}

func TestReaderRejectsCorruptArchive(t *testing.T) {
	dir := t.TempDir()
	archive := readerZip(t, "1.mp3", "2.mp3")
	f := readerFixture{"/book/my--book": readerTestPage, readerDownload + "epub": "PK\x03\x04sample",
		readerDownload + "mp3zip": strings.Replace(archive, "ID32", "ID33", 1)}
	if err := fetchReaderFiles(context.Background(), readerTestURL, dir, f); err == nil {
		t.Fatal("accepted corrupt audio")
	}
	checkReaderFiles(t, dir, nil)
}
