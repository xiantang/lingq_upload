package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

const audioPath = "/publish/audio/7/70"

func audioFixture(t *testing.T) *publishHandler {
	t.Helper()
	h := publishingFixture(t)
	zero, positive := int64(0), int64(42)
	if err := h.db.Import(context.Background(), storage.Batch{
		AccountID: 1, RunID: "audio", Status: "complete", CatalogLanguage: "en", ObservedAt: time.Unix(1700000100, 0),
		Courses: []storage.Course{
			{ID: 7, Language: "en", Title: "Seed", Visibility: "private"},
			{ID: 8, Language: "en", Title: "Public", Visibility: "shared"},
		},
		Lessons: []storage.Lesson{
			{ID: 70, CourseID: 7, Title: "Preview <A>", Visibility: "private", DurationSeconds: &zero},
			{ID: 71, CourseID: 7, Title: "Second", Visibility: "private", DurationSeconds: &zero},
			{ID: 72, CourseID: 7, Title: "Narrated", Visibility: "private", DurationSeconds: &positive},
			{ID: 73, CourseID: 7, Title: "Unknown", Visibility: "private"},
			{ID: 74, CourseID: 7, Title: "Public", Visibility: "shared", DurationSeconds: &zero},
			{ID: 80, CourseID: 8, Title: "Unlisted", Visibility: "private", DurationSeconds: &zero},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

func audioToken(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`name="token" value="([a-f0-9]{64})"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("missing lesson audio grant")
	}
	return m[1]
}

func TestAudioRoute(t *testing.T) {
	h := audioFixture(t)
	get := func(path string, status int) string {
		return publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+path, nil), status)
	}
	for _, suffix := range []string{"7", "07/70", "7/0", "7/70/", "7/72", "7/73", "7/74", "7/80", "8/80", "7/99"} {
		get("/publish/audio/"+suffix, 404)
	}
	get(audioPath+"?provider=lingq", 400)
	body := get(audioPath, 200)
	for _, want := range []string{"生成课时音频", "Preview &lt;A&gt;", "私密", "Matthew", "Premium", "af_heart",
		`value="kokoro" disabled`, `name="confirm" value="yes" required`, `action="` + audioPath + `"`,
		"/courses/7#lesson-70", "/web/reader/70"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	valid := func() url.Values {
		return url.Values{"token": {audioToken(t, get(audioPath, 200))}, "provider": {"lingq"}, "confirm": {"yes"}}
	}
	for _, update := range []url.Values{
		{"provider": {"kokoro"}}, {"provider": {"other"}}, {"provider": {"lingq", "lingq"}},
		{"confirm": nil}, {"lesson": {"71"}}, {"visibility": {"shared"}}, {"text": {"injected"}},
	} {
		form := valid()
		for k, v := range update {
			form[k] = v
		}
		publishRequest(t, h, publishPost(audioPath, form), 400)
	}
	publishRequest(t, h, publishPost("/publish/audio/7/71", valid()), 403)
	cross := publishPost(audioPath, valid())
	cross.Header.Set("Origin", "http://invalid.example")
	publishRequest(t, h, cross, 403)
}

func audioResultFixture(t *testing.T, state string) *publishHandler {
	t.Helper()
	h := audioFixture(t)
	runtime := t.TempDir()
	job := publishing.Job{AccountID: 1, CourseID: 7, LessonID: 72, Target: "kokoro", State: state}
	data, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "latest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	h.service, err = publishing.New(h.db, filepath.Join(runtime, "unused.sqlite"), runtime, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAudioConfirmedResult(t *testing.T) {
	h := audioResultFixture(t, "audio_confirmed")
	const path = "/publish/audio/7/72"
	main := publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+"/publish", nil), 200)
	if !strings.Contains(main, path) || !strings.Contains(main, "Kokoro") {
		t.Error("latest audio result missing from publisher")
	}
	body := publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+path, nil), 200)
	if !strings.Contains(body, "Narrated") || !strings.Contains(body, "/web/reader/72") || strings.Contains(body, "<form") {
		t.Error("expected a read-only result for the now-narrated lesson")
	}
	publishRequest(t, h, publishPost(path, nil), 404)
}

func TestAudioObservedAfterSync(t *testing.T) {
	for _, state := range []string{"audio_requested", "audio_uncertain", "uncertain"} {
		t.Run(state, func(t *testing.T) {
			h := audioResultFixture(t, state)
			const path = "/publish/audio/7/72"
			body := publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+path, nil), 200)
			if !strings.Contains(body, "同步已检测到音频") || strings.Contains(body, "正在处理音频") ||
				strings.Contains(body, "<form") || h.service.Latest(1).State != state {
				t.Fatal("expected read-only audio observation without changing the original job")
			}
		})
	}
}

func TestAudioSampleRangeAndSymlink(t *testing.T) {
	h := audioFixture(t)
	runtime := t.TempDir()
	service, err := publishing.New(h.db, filepath.Join(runtime, "unused.sqlite"), runtime, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.service = service
	sample := filepath.Join(runtime, "kokoro", "sample.mp3")
	if err := os.Mkdir(filepath.Dir(sample), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sample, []byte("ID3sample"), 0600); err != nil {
		t.Fatal(err)
	}
	const path = "/publish/voice/kokoro.mp3"
	r := httptest.NewRequest("GET", publishOrigin+path, nil)
	r.Header.Set("Range", "bytes=3-5")
	w := httptest.NewRecorder()
	dashboard.New(h.db, h).ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "sam" ||
		w.Header().Get("Content-Range") != "bytes 3-5/9" || w.Header().Get("Content-Type") != "audio/mpeg" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected sample response: %d, %v, %q", w.Code, w.Header(), w.Body.String())
	}
	other := filepath.Join(runtime, "elsewhere.mp3")
	if err := os.Rename(sample, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, sample); err != nil {
		t.Fatal(err)
	}
	body := publishRequest(t, h, httptest.NewRequest("GET", publishOrigin+path, nil), http.StatusNotFound)
	if strings.Contains(body, "ID3sample") {
		t.Fatal("symlink target leaked into response")
	}
}

// Keep both successful browser submissions entirely offline.
type audioStub struct {
	row     publishing.AudioLesson
	job     publishing.Job
	started []string
}

func (s *audioStub) AudioLesson(context.Context, int64, int64, int64) (publishing.AudioLesson, error) {
	return s.row, nil
}
func (s *audioStub) Latest(int64) publishing.Job { return s.job }
func (s *audioStub) StartAudio(account int64, row publishing.AudioLesson, provider string) error {
	if account != 1 || row.Course.ID != 7 || row.Lesson.ID != 70 || row.Revision != s.row.Revision {
		return http.ErrAbortHandler
	}
	s.started = append(s.started, provider)
	return nil
}

func TestAudioConfirmation(t *testing.T) {
	h := audioFixture(t)
	row, err := h.service.AudioLesson(context.Background(), 1, 7, 70)
	if err != nil {
		t.Fatal(err)
	}
	row.LocalReady = true
	s := &audioStub{row: row}
	request := func(r *http.Request, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.audio(w, r, grant{account: 1, action: audioPath, peer: "test"}, s)
		if w.Code != status {
			t.Fatalf("got %d, want %d", w.Code, status)
		}
		return w
	}
	get := func() *httptest.ResponseRecorder {
		return request(httptest.NewRequest("GET", publishOrigin+audioPath, nil), 200)
	}
	submit := func(provider string) url.Values {
		return url.Values{"token": {audioToken(t, get().Body.String())}, "confirm": {"yes"}, "provider": {provider}}
	}
	for _, provider := range []string{"lingq", "kokoro"} {
		f := submit(provider)
		if request(publishPost(audioPath, f), 303).Header().Get("Location") != audioPath {
			t.Fatal("redirect lost lesson")
		}
		request(publishPost(audioPath, f), 403)
	}
	stale := submit("lingq")
	s.row.Revision = "changed"
	request(publishPost(audioPath, stale), 403)
	f := submit("kokoro")
	s.job = publishing.Job{CourseID: 7, LessonID: 70, Target: "kokoro", Running: true, State: "running"}
	w := get()
	if w.Header().Get("Refresh") == "" || strings.Contains(w.Body.String(), `name="token"`) {
		t.Fatal("running job must refresh without offering another submission")
	}
	request(publishPost(audioPath, f), 409)
	s.job.LessonID = 71
	s.job.Running = false
	for _, state := range []string{"audio_requested", "audio_confirmed", "audio_exists", "audio_uncertain"} {
		s.row.Previous = publishing.Job{CourseID: 7, LessonID: 70, Target: "lingq", State: state, Message: "暂缓"}
		body := get().Body.String()
		if !strings.Contains(body, "暂缓") || strings.Contains(body, `name="token"`) {
			t.Errorf("lost hold for %s", state)
		}
	}
	if strings.Join(s.started, ",") != "lingq,kokoro" {
		t.Fatalf("unexpected worker invocations: %v", s.started)
	}
}
