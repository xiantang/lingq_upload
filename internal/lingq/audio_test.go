package lingq

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"lingq_upload/internal/storage"
)

const (
	lessonDetail = "/v3/en/lessons/27/"
	voiceList    = "/v2/tts/supported-voices/"
	lessonText   = "First. Second.\nLast!"
)

type audioFixture struct {
	provider, after string
	code            int
	change          func(path string, pass int32, row map[string]any)
	synthErr        bool
}

func (f audioFixture) run(t *testing.T, want string, wantWrites int32) {
	t.Helper()
	var reads, writes, voices atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token fake-key" {
			t.Error("invalid authentication")
		}
		if r.Method != http.MethodGet {
			writes.Add(1)
			if f.provider == "lingq" {
				var body map[string]string
				if r.Method != http.MethodPost || r.URL.RequestURI() != lessonDetail+"gentts/" ||
					r.Header.Get("Content-Type") != "application/json" ||
					json.NewDecoder(r.Body).Decode(&body) != nil ||
					!reflect.DeepEqual(body, map[string]string{"app_name": "polly", "voice": "Matthew"}) {
					t.Error("unexpected generation request")
				}
			} else {
				if r.Method != http.MethodPatch || r.URL.RequestURI() != lessonDetail || r.ContentLength <= 0 ||
					r.ParseMultipartForm(1024) != nil || len(r.MultipartForm.File) != 1 ||
					!reflect.DeepEqual(r.MultipartForm.Value, map[string][]string{"language": {"en"}}) {
					t.Error("expected multipart PATCH of audio only")
					w.WriteHeader(400)
					return
				}
				file, info, err := r.FormFile("audio")
				if err != nil {
					t.Error(err)
					return
				}
				data, err := io.ReadAll(file)
				file.Close()
				if err != nil || string(data) != "ID3synthetic" || info.Header.Get("Content-Type") != "audio/mpeg" {
					t.Error("unexpected audio upload")
				}
			}
			if f.code != 0 {
				w.Header().Set("Location", "/never-follow")
				w.WriteHeader(f.code)
			}
			if f.after == "ack" {
				io.WriteString(w, `{"isLocked":"GENERATE_TTS"}`)
			}
			return
		}
		path := r.URL.Path
		if writes.Load() > 0 && f.after == "read-failure" {
			http.Error(w, "secret account", http.StatusInternalServerError)
			return
		}
		var row map[string]any
		switch path {
		case profile:
			reads.Add(1)
			row = map[string]any{"id": 1}
		case detail:
			row = map[string]any{"id": 10, "title": "Book", "status": "private", "sharedById": 1, "lessonsCount": 2}
		case lessons, lessonDetail:
			row = map[string]any{"id": 27, "title": "Second", "status": "private", "collectionId": 10, "sharedById": 1,
				"canEdit": true, "duration": 0, "videoUrl": nil}
			if path == lessonDetail {
				row["status"], row["audioPending"], row["isLocked"], row["audioUrl"] = "D", false, nil, nil
				row["tokenizedText"] = [][]map[string]string{{{"text": "First."}, {"text": "Second."}}, {{"text": "Last!"}}}
				if writes.Load() > 0 {
					switch f.after {
					case "confirmed":
						row["audioUrl"], row["duration"] = "https://example.invalid/track.mp3", 10
					case "pending":
						row["audioPending"] = true
					case "changed":
						row["status"] = "shared"
					}
				}
			} else {
				row["audio"] = nil
				if writes.Load() > 0 && f.after == "confirmed" {
					row["audio"], row["duration"] = "audio.mp3", 10
				}
				if r.URL.Query().Get("page") == "1" {
					io.WriteString(w, `{"count":2,"next":"https://do-not-follow.invalid/","results":[{"id":31}]}`)
					return
				}
				if r.URL.RawQuery != "page=2&page_size=100" {
					t.Error("unexpected pagination")
				}
			}
		case voiceList:
			voices.Add(1)
			row = map[string]any{"name": "Matthew US", "isSelectable": true, "tags": []string{"free"},
				"accentCode": "american_english", "voicesByApp": []map[string]string{
					{"appName": "polly", "name": "Matthew", "vType": "neural"},
				}}
		default:
			t.Errorf("unexpected GET %s", path)
			w.WriteHeader(404)
			return
		}
		if f.change != nil {
			f.change(path, reads.Load(), row)
		}
		if path == lessons {
			row = map[string]any{"count": 2, "results": []any{row}, "next": nil}
		} else if path == voiceList {
			row = map[string]any{"en": []any{row}}
		}
		if err := json.NewEncoder(w).Encode(row); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	c, err := newClient(srv.URL, "fake-key")
	if err != nil {
		t.Fatal(err)
	}
	b := visibilitySnapshot()
	zero := int64(0)
	l := b.Lessons[1]
	l.DurationSeconds = &zero
	calls := 0
	synth := func(ctx context.Context, text string) ([]byte, error) {
		calls++
		if f.provider != "kokoro" || text != lessonText || ctx.Err() != nil || calls > 1 {
			t.Error("wrong synthesis request")
		}
		if f.synthErr {
			return nil, errors.New("secret lesson text")
		}
		return []byte("ID3synthetic"), nil
	}
	if got := c.generateLessonAudio(context.Background(), 1, b.Courses[0], l, f.provider, synth); got != want {
		t.Fatalf("result %q, want %q", got, want)
	}
	if writes.Load() != wantWrites {
		t.Errorf("got %d writes, want %d", writes.Load(), wantWrites)
	}
	if f.provider == "kokoro" && voices.Load() > 0 {
		t.Error("offline voice should not request a remote voice")
	}
	if wantWrites > 0 && f.provider == "kokoro" && (calls != 1 || reads.Load() < 2) {
		t.Error("missing recheck after synthesis")
	}
}

func TestLessonAudioGeneration(t *testing.T) {
	for _, tt := range []struct {
		provider, after string
		code            int
		want            string
	}{
		{"lingq", "confirmed", 200, "audio_confirmed"},
		{"lingq", "pending", 200, "audio_requested"},
		{"lingq", "ack", 200, "audio_requested"},
		{"lingq", "no-change", 202, "audio_requested"},
		{"lingq", "no-change", 200, "audio_uncertain"},
		{"kokoro", "confirmed", 204, "audio_confirmed"},
		{"kokoro", "no-change", 204, "audio_uncertain"},
		{"kokoro", "changed", 200, "audio_uncertain"},
		{"kokoro", "read-failure", 200, "audio_uncertain"},
		{"lingq", "refused", 403, "audio_unavailable"},
		{"lingq", "rate-limited", 429, "audio_unavailable"},
		{"lingq", "redirect", 307, "audio_uncertain"},
		{"kokoro", "error", 503, "audio_uncertain"},
	} {
		t.Run(tt.provider+"-"+tt.after, func(t *testing.T) {
			audioFixture{provider: tt.provider, after: tt.after, code: tt.code}.run(t, tt.want, 1)
		})
	}
}

func TestLessonAudioGuard(t *testing.T) {
	for _, tt := range []struct {
		path, field string
		value       any
		want        string
	}{
		{profile, "id", 2, "audio_changed"},
		{detail, "sharedById", 2, "audio_changed"},
		{detail, "title", "other", "audio_changed"},
		{detail, "status", "shared", "audio_changed"},
		{detail, "lessonsCount", 3, "audio_changed"},
		{lessons, "collectionId", 20, "audio_changed"},
		{lessons, "id", 31, "audio_changed"},
		{lessons, "sharedById", 2, "audio_changed"},
		{lessons, "canEdit", false, "audio_changed"},
		{lessons, "audio", "existing", "audio_changed"},
		{lessons, "duration", 2, "audio_changed"},
		{lessons, "videoUrl", "video", "audio_changed"},
		{lessons, "status", "external", "audio_changed"},
		{lessonDetail, "id", 99, "audio_changed"},
		{lessonDetail, "sharedById", 3, "audio_changed"},
		{lessonDetail, "canEdit", false, "audio_changed"},
		{lessonDetail, "status", "S", "audio_changed"},
		{lessonDetail, "videoUrl", "video", "audio_changed"},
		{lessonDetail, "isLocked", "OTHER", "audio_changed"},
		{lessonDetail, "audioPending", true, "audio_requested"},
		{lessonDetail, "audio", "existing.mp3", "audio_changed"},
		{lessonDetail, "audioUrl", "https://example.invalid/x.mp3", "audio_exists"},
		{lessonDetail, "tokenizedText", nil, "audio_changed"},
		{voiceList, "tags", []string{"paid"}, "audio_unavailable"},
		{voiceList, "isSelectable", false, "audio_unavailable"},
		{voiceList, "voicesByApp", nil, "audio_unavailable"},
	} {
		t.Run(tt.path+tt.field, func(t *testing.T) {
			f := audioFixture{provider: "lingq", change: func(path string, pass int32, row map[string]any) {
				if path == tt.path {
					row[tt.field] = tt.value
				}
			}}
			f.run(t, tt.want, 0)
		})
	}
	for _, field := range []string{"audioUrl", "audioPending", "videoUrl", "duration", "isLocked"} {
		f := audioFixture{provider: "lingq", change: func(path string, pass int32, row map[string]any) {
			if path == lessonDetail {
				delete(row, field)
			}
		}}
		f.run(t, "audio_changed", 0)
	}
}

func TestLessonAudioSynthesisChanges(t *testing.T) {
	audioFixture{provider: "kokoro", synthErr: true}.run(t, "audio_failed", 0)
	for _, field := range []string{"tokenizedText", "audioPending", "audio", "status"} {
		want := "audio_changed"
		if field == "audioPending" {
			want = "audio_requested"
		}
		f := audioFixture{provider: "kokoro", change: func(path string, pass int32, row map[string]any) {
			if pass == 2 && path == lessonDetail {
				switch field {
				case "tokenizedText":
					row[field] = [][]map[string]string{{{"text": "updated"}}}
				case "audioPending":
					row[field] = true
				case "audio":
					row[field] = "existing.mp3"
				case "status":
					row[field] = "S"
				}
			}
		}}
		f.run(t, want, 0)
	}
}

func TestLessonAudioInvalidSnapshot(t *testing.T) {
	ctx := context.Background()
	for _, provider := range []string{"unknown", "kokoro", "lingq"} {
		state, err := GenerateLessonAudio(ctx, "fake-key", 1, storage.Course{}, storage.Lesson{}, provider, nil)
		if err == nil || strings.Contains(err.Error(), "fake-key") ||
			(state != "audio_changed" && state != "audio_unavailable") {
			t.Fatalf("unexpected rejection %q, %v", state, err)
		}
	}
}
