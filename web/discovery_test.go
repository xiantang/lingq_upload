package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/ranking"
	"lingq_upload/internal/storage"
)

func discoveryFixture(t *testing.T, db *storage.Store, dir string) ranking.Report {
	t.Helper()
	raw, err := os.ReadFile("../internal/candidate/testdata/complete.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := candidate.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	c := doc.Candidate
	title := c.Work.Title
	c.Edition.Title, c.Recording.Title = title, title
	now := time.Now().UTC().Add(-time.Hour)
	days, downloads := 30, int64(270)
	entries := []discovery.Entry{{
		Source: "gutenberg", WorkID: "gutenberg:1", EditionID: "gutenberg:1",
		SourceURL: "https://www.gutenberg.org/ebooks/1", RetrievedAt: now,
		WindowDays: &days, Downloads: &downloads,
		Document: candidate.Document{Title: title, Candidate: &candidate.Candidate{
			Version: 1, ID: "gutenberg:1", Visibility: "private", Work: c.Work, Edition: c.Edition,
			SourceIDs:  &candidate.SourceIDs{Gutenberg: "1"},
			Popularity: []candidate.Observation{{Source: "gutenberg", Metric: "downloads", ObservedOn: now.Format(time.DateOnly), Value: &downloads, WindowDays: &days}},
		}},
	}, {
		Source: "gutenberg", WorkID: "gutenberg:2", EditionID: "gutenberg:2",
		SourceURL: "https://www.gutenberg.org.invalid/secret", RetrievedAt: now,
		Document: candidate.Document{Title: "Forest <script>", Candidate: &candidate.Candidate{Version: 1, ID: "gutenberg:2", Visibility: "private"}},
	}}
	id, link := "englishereader:rain-at-sea", "https://english-e-reader.net/book/rain-at-sea"
	entries = append(entries, discovery.Entry{Source: "englishereader", SourceURL: link, RetrievedAt: now, WorkID: id, EditionID: id,
		Document: candidate.Document{Title: "Rain at Sea", Author: "Pat Lane", Source: "English e-Reader", SourceURL: link,
			Candidate: &candidate.Candidate{Version: 1, ID: id, Visibility: "private", Work: &candidate.Work{Title: "Rain at Sea", Authors: []string{"Pat Lane"}}, Edition: &candidate.Edition{Title: "Rain at Sea", Language: "en"}}}})
	var reviews []candidate.Document
	for _, id := range []string{"5", "4", "3", "2", "1"} {
		views := int64(99)
		if id == "3" {
			views = 10000
		}
		key := "librivox:" + id
		audio := discovery.Entry{
			Source: "librivox", WorkID: key, RecordingID: key, RetrievedAt: now,
			SourceURL: "https://librivox.org/lantern-" + id + "/",
			Document: candidate.Document{Title: title, Candidate: &candidate.Candidate{
				Version: 1, ID: key, Visibility: "private", Work: c.Work, Recording: c.Recording,
				SourceIDs:  &candidate.SourceIDs{Gutenberg: "1", LibriVox: id, InternetArchive: "lantern_" + id},
				Popularity: []candidate.Observation{{Source: "internet_archive", Metric: "views", ObservedOn: now.Format(time.DateOnly), Value: &views, WindowDays: &days}},
			}},
		}
		entries = append(entries, audio)
		draft, err := ranking.Draft(entries, "gutenberg:1", key)
		if err != nil {
			t.Fatal(err)
		}
		p := draft.Candidate
		p.Assets, p.Territories, p.Policy = c.Assets, c.Territories, c.Policy
		p.Catalog, p.CEFR, p.Quality = c.Catalog, c.CEFR, c.Quality
		switch id {
		case "4":
			p.Catalog.Status = "possible"
		case "5":
			p.CEFR = nil
		}
		reviews = append(reviews, draft)
		data, err := json.Marshal(draft)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.ImportDiscovery(context.Background(), entries); err != nil {
		t.Fatal(err)
	}
	report, err := ranking.Build(entries, reviews, time.Now())
	if err != nil || len(report.Ranked) != 3 || *report.Ranked[1].Score != *report.Ranked[2].Score ||
		len(report.Blocked) != 1 || len(report.Incomplete) != 1 || len(report.Unmatched) != 1 {
		t.Fatalf("invalid discovery fixture: %v", err)
	}
	return report
}

func discoveryGET(t *testing.T, h http.Handler, path string, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/discovery"+path, nil))
	if w.Code != want {
		t.Fatalf("GET /discovery%s returned %d, want %d", path, w.Code, want)
	}
	body := w.Body.String()
	for _, secret := range []string{"Example reviewer", "No matching edition", "permissions/text", "sample.txt", "gutenberg.org.invalid", "Forest <script>", "private-bad-file"} {
		if strings.Contains(body, secret) {
			t.Errorf("GET /discovery%s exposed %q", path, secret)
		}
	}
	return body
}

func insertGradedMatch(t *testing.T, path string) {
	t.Helper()
	const sql = `INSERT INTO graded_catalog_checks
		(source_url,title,checked_at,result,public_course_id,public_lesson_id)
		VALUES ('https://english-e-reader.net/book/rain-at-sea','Rain at Sea',
			'2024-01-01T16:15:00.000000Z','match',702,703);`
	if out, err := exec.Command("sqlite3", "-init", os.DevNull, path, sql).CombinedOutput(); err != nil {
		t.Fatalf("insert graded check: %v %s", err, out)
	}
}

func TestGradedCheckDisplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := storage.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	discoveryFixture(t, db, dir)
	h := Handler(db, dir)
	get := func() string { return discoveryGET(t, h, "?state=graded&q=Pat+Lane", http.StatusOK) }
	if body := get(); !strings.Contains(body, "尚未核查") || strings.Contains(body, "未找到同名公开内容") ||
		strings.Contains(body, "上次核查时间") {
		t.Fatal("unsearched books must not imply an empty search")
	}
	insertGradedMatch(t, path)
	body := get()
	for _, text := range []string{`class="badge graded-match">可能重复`, "版权授权待核实",
		`datetime="2024-01-01T16:15:00Z"`, "2024-01-02 00:15 SGT",
		"https://www.lingq.com/en/learn/en/web/library/course/702",
		"https://www.lingq.com/en/learn/en/web/reader/703"} {
		if !strings.Contains(body, text) {
			t.Errorf("missing %q", text)
		}
	}
	if strings.Contains(body, "上传前会再次查重") {
		t.Error("read-only dashboard advertised uploads")
	}
	service, err := publishing.New(db, path, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h = HandlerWithPublisher(db, service, dir)
	body = get()
	const upload = "/publish/reader/rain-at-sea"
	if !strings.Contains(body, "公开课程或课时") || !strings.Contains(body, "上传前会再次查重") ||
		strings.Contains(body, upload) {
		t.Error("publisher must explain and block a possible duplicate")
	}
	for result, label := range map[string]string{"incomplete": "核查未完成", "no_match": "未找到同名公开内容"} {
		sql := fmt.Sprintf("UPDATE graded_catalog_checks SET result='%s',public_course_id=NULL,public_lesson_id=NULL", result)
		if err := exec.Command("sqlite3", "-init", os.DevNull, path, sql).Run(); err != nil {
			t.Fatal(err)
		}
		body = get()
		if !strings.Contains(body, label) || !strings.Contains(body, "2024-01-02 00:15 SGT") ||
			!strings.Contains(body, upload) || strings.Contains(body, "graded-match") || strings.Contains(body, "/course/702") ||
			strings.Contains(body, "/reader/703") || strings.Count(body, "授权待核实") != 1 {
			t.Errorf("incorrect display for %s", result)
		}
	}
}

func TestDiscoveryReport(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	report := discoveryFixture(t, db, dir)
	h := Handler(db, dir)
	list := discoveryGET(t, h, "", 200)
	blocked, incomplete := report.Blocked[0], report.Incomplete[0]
	best := report.Ranked[0]
	evidence := []string{
		"Forest &lt;script&gt;", "Casey Lane", "CEFR A2–B1", "LingQ · 可能重复",
		"近 30 天", "10,000", "待补充 · " + discoveryText(incomplete.Missing[0]),
		best.Book.URL, best.Audio.URL, best.ArchiveURL, "https://english-e-reader.net/book/rain-at-sea", "Pat Lane", "授权待核实",
	}
	for _, want := range append(evidence, blocked.Blocked...) {
		if !strings.Contains(list, want) {
			t.Errorf("missing evidence %q", want)
		}
	}
	for _, part := range best.Components {
		if !strings.Contains(list, fmt.Sprintf("%s · %d%%", discoveryText(part.Name), part.Weight)) {
			t.Errorf("missing component %s", part.Name)
		}
	}
	links := regexp.MustCompile(`<a [^>]*href="https://[^"]*"[^>]*>`).FindAllString(list, -1)
	if len(links) == 0 {
		t.Fatal("missing external source links")
	}
	for _, link := range links {
		if !strings.Contains(link, `rel="noopener noreferrer"`) || !strings.Contains(link, `hx-boost="false"`) ||
			!strings.Contains(link, `target="_blank"`) {
			t.Errorf("unsafe external link: %s", link)
		}
	}

	pairs := regexp.MustCompile(`id="pair-([^"]+)"`)
	for path, rows := range map[string][]ranking.Row{
		"?state=ranked": report.Ranked, "?state=blocked": report.Blocked, "?state=incomplete": report.Incomplete,
		"?band=hold": report.Ranked[1:], "?band=shortlist": report.Ranked[:1], "?band=priority_review": nil, "?band=skip": nil,
		"?q=CASEY&state=ranked": report.Ranked, "?q=forest": nil, "?state=unmatched": nil, "?state=blocked&band=hold": nil,
	} {
		body := discoveryGET(t, h, path, 200)
		var got, want []string
		for _, match := range pairs.FindAllStringSubmatch(body, -1) {
			got = append(got, match[1])
		}
		for _, r := range rows {
			want = append(want, r.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("filter %s got %v, want %v", path, got, want)
		}
		unmatched := path == "?q=forest" || path == "?state=unmatched"
		if strings.Contains(body, `id="source-`+report.Unmatched[0].ID+`"`) != unmatched {
			t.Errorf("wrong unmatched filter %s", path)
		}
	}
	for path, want := range map[string]bool{"?q=pat+lane": true, "?state=graded": true, "?q=forest": false, "?state=graded&band=hold": false, "?state=unmatched": false} {
		body := discoveryGET(t, h, path, 200)
		if strings.Contains(body, "Rain at Sea") != want || want && strings.Contains(body, "id=\"pair-") {
			t.Errorf("graded filter %s", path)
		}
	}
	weekly := discoveryGET(t, h, "/weekly", 200)
	for _, fragment := range []string{"source-englishereader:rain-at-sea", "pair-" + best.ID, "pair-" + blocked.ID, "pair-" + incomplete.ID, "source-" + report.Unmatched[0].ID} {
		if !strings.Contains(weekly, `href="/discovery#`+fragment+`"`) {
			t.Errorf("missing weekly link to %s", fragment)
		}
	}
}

func TestDiscoveryRejectsBadFiltersAndReviews(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(db)
	discoveryGET(t, h, "", 200)
	discoveryGET(t, h, "/weekly", 200)
	for _, path := range []string{"?review=file", "?state=approved", "?band=bad", "?q=a&q=b", "?q=%FF", "?q=a%00", "?state=ranked&state=ranked", "/weekly?q=a"} {
		discoveryGET(t, h, path, 400)
	}
	file := filepath.Join(t.TempDir(), "private-bad-file.json")
	if err := os.WriteFile(file, []byte(`{"reviewer":"Example reviewer"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "/weekly"} {
		discoveryGET(t, Handler(db, file), path, 500)
	}
}

func TestDiscoveryStaleInputsAndNarratorSearch(t *testing.T) {
	name := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := storage.Open(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	discoveryFixture(t, db, dir)
	h := Handler(db, dir)
	const warning = "目录未及时更新或任务异常"
	if strings.Contains(discoveryGET(t, h, "", 200), warning) {
		t.Fatal("fresh data marked stale")
	}
	if err := exec.Command("sqlite3", "-init", os.DevNull, name, `INSERT INTO job_runs(job,finished_at,result,error_code) VALUES('audio',unixepoch(),'failed','timeout')`).Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(discoveryGET(t, h, "", 200), warning) {
		t.Fatal("failed match job hidden")
	}
	if strings.Contains(discoveryGET(t, h, "?state=graded", 200), warning) {
		t.Fatal("audiobook warning displayed on graded page")
	}
	const key = "librivox:999"
	row := discovery.Entry{Source: "librivox", WorkID: key, RecordingID: key, RetrievedAt: time.Now().UTC(),
		SourceURL: "https://librivox.org/example/", Document: candidate.Document{Title: "Unmatched Reading", Candidate: &candidate.Candidate{
			Version: 1, ID: key, Visibility: "private", Recording: &candidate.Recording{Title: "Unmatched Reading", Narrators: []string{"Robin Dew"}}}}}
	if err := db.ImportDiscovery(context.Background(), []discovery.Entry{row}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(discoveryGET(t, h, "?q=robin+dew", 200), "Unmatched Reading") {
		t.Fatal("narrator search missed standalone reading")
	}
}
