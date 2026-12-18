package lingq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"lingq_upload/internal/storage"
)

// GenerateLessonAudio requests narration for one owned, private, silent
// English lesson. Kokoro receives only the lesson text. The result distinguishes
// a queued request from audio confirmed by a fresh read of the private lesson.
func GenerateLessonAudio(ctx context.Context, token string, accountID int64, course storage.Course, lesson storage.Lesson,
	provider string, synth func(context.Context, string) ([]byte, error)) (string, error) {
	c, err := newClient("https://www.lingq.com/api", token)
	if err != nil {
		return "audio_failed", err
	}
	state := c.generateLessonAudio(ctx, accountID, course, lesson, provider, synth)
	switch state {
	case "audio_confirmed", "audio_requested", "audio_exists":
		return state, nil
	default:
		return state, fmt.Errorf("LingQ lesson audio: %s", state)
	}
}

func (c client) generateLessonAudio(ctx context.Context, owner int64, course storage.Course, lesson storage.Lesson,
	provider string, synth func(context.Context, string) ([]byte, error)) string {
	if (provider != "lingq" && provider != "kokoro") || (provider == "kokoro" && synth == nil) {
		return "audio_unavailable"
	}
	if !silentPrivateLesson(owner, course, lesson) {
		return "audio_changed"
	}
	// Complete the voice lookup first so the lesson itself is the last
	// resource checked immediately before the generation request.
	if provider == "lingq" && !c.matthewSelectable(ctx) {
		return "audio_unavailable"
	}
	text, state := c.lessonAudioState(ctx, owner, course, lesson)
	if state != "" {
		return state
	}
	endpoint := fmt.Sprintf("%s/v3/en/lessons/%d/", c.base, lesson.ID)
	var req *http.Request
	var err error
	if provider == "lingq" {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"gentts/",
			strings.NewReader(`{"app_name":"polly","voice":"Matthew"}`))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	} else {
		if len(text) > 60000 {
			return "audio_unavailable"
		}
		mp3, synthErr := synth(ctx, text)
		if synthErr != nil || len(mp3) < 4 || len(mp3) > 64<<20 ||
			(!bytes.HasPrefix(mp3, []byte("ID3")) && !(mp3[0] == 0xff && mp3[1]&0xe0 == 0xe0)) {
			return "audio_failed"
		}
		// Local synthesis can take minutes. Recheck the entire selection after
		// synthesis so we never knowingly replace audio or narrate stale text.
		again, state := c.lessonAudioState(ctx, owner, course, lesson)
		if state != "" {
			return state
		}
		if text != again {
			return "audio_changed"
		}
		req, err = narrationPatch(ctx, endpoint, mp3)
	}
	if err != nil || ctx.Err() != nil {
		return "audio_failed"
	}
	req.Header.Set("Authorization", c.auth)
	// Keep the short GET deadline but allow time for the binary upload.
	writer := *c.http
	writer.Timeout = 5 * time.Minute
	resp, err := writer.Do(req)
	if err != nil {
		return "audio_uncertain"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		switch resp.StatusCode {
		case 400, 401, 402, 403, 404, 405, 413, 415, 422, 429:
			return "audio_unavailable"
		case 409:
			return "audio_changed"
		}
		return "audio_uncertain"
	}
	accepted := resp.StatusCode == http.StatusAccepted
	if provider == "lingq" {
		var ack struct{ IsLocked string }
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ack) == nil && ack.IsLocked == "GENERATE_TTS" {
			accepted = true
		}
	}
	resp.Body.Close()
	again, state := c.lessonAudioState(ctx, owner, course, lesson)
	switch {
	case state == "audio_exists":
		return "audio_confirmed"
	case state == "audio_requested" || (state == "" && text == again && accepted):
		return "audio_requested"
	default:
		return "audio_uncertain"
	}
}

func narrationPatch(ctx context.Context, endpoint string, audio []byte) (*http.Request, error) {
	// Stream the in-memory MP3 between the two multipart boundaries without
	// writing a temporary file or keeping a second complete copy.
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	if err := form.WriteField("language", "en"); err != nil {
		return nil, err
	}
	if _, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="audio"; filename="lesson.mp3"`},
		"Content-Type":        {"audio/mpeg"},
	}); err != nil {
		return nil, err
	}
	before := buf.Len()
	if err := form.Close(); err != nil {
		return nil, err
	}
	body := io.MultiReader(bytes.NewReader(buf.Bytes()[:before]), bytes.NewReader(audio), bytes.NewReader(buf.Bytes()[before:]))
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(buf.Len() + len(audio))
	req.Header.Set("Content-Type", form.FormDataContentType())
	return req, nil
}

// Audio operations are single-shot, including their reads. Never follow a
// server-supplied link, retry a write or propagate lesson contents into errors.
func (c client) readAudio(ctx context.Context, path string, out any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", c.auth)
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body := &io.LimitedReader{R: resp.Body, N: 8 << 20}
	dec := json.NewDecoder(body)
	return resp.StatusCode == http.StatusOK && dec.Decode(out) == nil &&
		dec.Decode(new(any)) == io.EOF && body.N > 0
}

func (c client) matthewSelectable(ctx context.Context) bool {
	var voices struct {
		EN []struct {
			Name, AccentCode string
			IsSelectable     bool
			Tags             []string
			VoicesByApp      []struct{ AppName, Name, VType string }
		}
	}
	if !c.readAudio(ctx, "/v2/tts/supported-voices/", &voices) {
		return false
	}
	for _, voice := range voices.EN {
		if voice.Name == "Matthew US" && voice.AccentCode == "american_english" &&
			voice.IsSelectable && slices.Contains(voice.Tags, "free") {
			for _, app := range voice.VoicesByApp {
				if app.AppName == "polly" && app.Name == "Matthew" && app.VType == "neural" {
					return true
				}
			}
		}
	}
	return false
}

type audioItem struct {
	ID, CollectionID, SharedByID int64
	Title, Status                string
	CanEdit                      bool
	Duration                     *int64
	Audio, VideoURL              json.RawMessage
}

func (a audioItem) matches(owner int64, lesson storage.Lesson, status string) bool {
	return a.ID == lesson.ID && a.CollectionID == lesson.CourseID && a.SharedByID == owner &&
		a.Title == lesson.Title && a.CanEdit && a.Status == status && a.Duration != nil && *a.Duration >= 0 &&
		string(a.VideoURL) == "null"
}

func (c client) audioInventory(ctx context.Context, owner int64, course storage.Course, lesson storage.Lesson) (audioItem, string) {
	var profile struct{ ID int64 }
	if !c.readAudio(ctx, "/v2/profiles/me/", &profile) {
		return audioItem{}, "audio_failed"
	}
	if profile.ID != owner {
		return audioItem{}, "audio_changed"
	}
	path := fmt.Sprintf("/v3/en/collections/%d/", course.ID)
	var current item
	if !c.readAudio(ctx, path, &current) {
		return audioItem{}, "audio_failed"
	}
	if current.ID != course.ID || current.SharedByID != owner || current.Status != "private" ||
		current.Title != course.Title || current.LessonsCount == nil || *current.LessonsCount < 1 {
		return audioItem{}, "audio_changed"
	}
	var selected audioItem
	seen := make(map[int64]bool)
	for page := 1; ; page++ {
		var p struct {
			Count   int
			Next    string
			Results []audioItem
		}
		if !c.readAudio(ctx, fmt.Sprintf("%slessons/?page=%d&page_size=100", path, page), &p) {
			return audioItem{}, "audio_failed"
		}
		if p.Count != *current.LessonsCount || len(p.Results) == 0 || len(seen)+len(p.Results) > p.Count {
			return audioItem{}, "audio_changed"
		}
		for _, l := range p.Results {
			if l.ID <= 0 || seen[l.ID] {
				return audioItem{}, "audio_changed"
			}
			seen[l.ID] = true
			if l.ID == lesson.ID {
				selected = l
			}
		}
		if (p.Next != "") != (len(seen) < p.Count) {
			return audioItem{}, "audio_changed"
		}
		if len(seen) == p.Count {
			break
		}
	}
	if !selected.matches(owner, lesson, "private") || len(selected.Audio) == 0 {
		return audioItem{}, "audio_changed"
	}
	return selected, ""
}

func silentPrivateLesson(owner int64, course storage.Course, lesson storage.Lesson) bool {
	return owner > 0 && course.ID > 0 && course.Language == "en" && course.Visibility == "private" &&
		lesson.ID > 0 && lesson.CourseID == course.ID && lesson.Visibility == "private" &&
		lesson.DurationSeconds != nil && *lesson.DurationSeconds == 0
}

// lessonAudioState reconciles the snapshot, private course listing and editor
// detail. Only an unlocked, explicitly silent lesson returns text and no state.
func (c client) lessonAudioState(ctx context.Context, owner int64, course storage.Course, lesson storage.Lesson) (string, string) {
	if !silentPrivateLesson(owner, course, lesson) {
		return "", "audio_changed"
	}
	selected, state := c.audioInventory(ctx, owner, course, lesson)
	if state != "" {
		return "", state
	}
	var detail struct {
		audioItem
		AudioURL, IsLocked json.RawMessage
		AudioPending       *bool
		TokenizedText      [][]struct{ Text *string }
	}
	if !c.readAudio(ctx, fmt.Sprintf("/v3/en/lessons/%d/", lesson.ID), &detail) {
		return "", "audio_failed"
	}
	// This editor uses D for the private status already verified on the list.
	if !detail.matches(owner, lesson, "D") || len(detail.AudioURL) == 0 ||
		detail.AudioPending == nil || len(detail.IsLocked) == 0 {
		return "", "audio_changed"
	}
	if *detail.AudioPending || string(detail.IsLocked) == `"GENERATE_TTS"` {
		return "", "audio_requested"
	}
	if string(detail.IsLocked) != "null" {
		return "", "audio_changed"
	}
	if string(detail.AudioURL) != "null" {
		var audioURL string
		if json.Unmarshal(detail.AudioURL, &audioURL) == nil && strings.TrimSpace(audioURL) != "" {
			return "", "audio_exists"
		}
		return "", "audio_changed"
	}
	// Some editor responses also carry the listing's audio field. Any
	// non-null value contradicts an empty audioUrl, even at zero duration.
	if string(selected.Audio) != "null" || (len(detail.Audio) > 0 && string(detail.Audio) != "null") ||
		*selected.Duration != 0 || *detail.Duration != 0 {
		return "", "audio_changed"
	}
	var text strings.Builder
	for _, paragraph := range detail.TokenizedText {
		for i, sentence := range paragraph {
			if sentence.Text == nil || strings.ContainsRune(*sentence.Text, 0) {
				return "", "audio_changed"
			}
			if text.Len() > 0 {
				if i == 0 {
					text.WriteByte('\n')
				} else {
					text.WriteByte(' ')
				}
			}
			text.WriteString(strings.TrimSpace(*sentence.Text))
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", "audio_changed"
	}
	return text.String(), ""
}
