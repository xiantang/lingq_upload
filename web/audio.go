package web

import (
	"context"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"lingq_upload/internal/publishing"
)

type lessonAudioService interface {
	AudioLesson(context.Context, int64, int64, int64) (publishing.AudioLesson, error)
	Latest(int64) publishing.Job
	StartAudio(int64, publishing.AudioLesson, string) error
}

func audioID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

// A catalog refresh can record the new duration before the browser sees
// the result. Keep the job readable while the lesson is still private.
func (h *publishHandler) audioResult(ctx context.Context, account int64, job publishing.Job) (publishing.AudioLesson, bool) {
	b, _, err := h.db.Publication(ctx, job.CourseID)
	if err == nil && b.AccountID == account && b.Courses[0].Visibility == "private" {
		for _, lesson := range b.Lessons {
			if lesson.ID == job.LessonID && lesson.Visibility == "private" &&
				lesson.DurationSeconds != nil && *lesson.DurationSeconds > 0 {
				return publishing.AudioLesson{Course: b.Courses[0], Lesson: lesson}, true
			}
		}
	}
	return publishing.AudioLesson{}, false
}

// audio lets the browser select a provider, never the text, credentials or upload URL.
func (h *publishHandler) audio(w http.ResponseWriter, r *http.Request, g grant, service lessonAudioService) {
	if r.URL.RawQuery != "" {
		http.Error(w, "参数无效", http.StatusBadRequest)
		return
	}
	c, l, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/publish/audio/"), "/")
	course, validCourse := audioID(c)
	lesson, validLesson := audioID(l)
	if !ok || !validCourse || !validLesson || r.URL.EscapedPath() != r.URL.Path {
		http.NotFound(w, r)
		return
	}
	row, err := service.AudioLesson(r.Context(), g.account, course, lesson)
	job := service.Latest(g.account)
	if !job.Running && (job.CourseID != course || job.LessonID != lesson) &&
		row.Previous.CourseID == course && row.Previous.LessonID == lesson {
		job = row.Previous
	}
	same := job.CourseID == course && job.LessonID == lesson
	if err != nil {
		var readable bool
		if same && r.Method == http.MethodGet {
			row, readable = h.audioResult(r.Context(), g.account, job)
		}
		if !readable {
			http.Error(w, "未找到可生成音频的私密课时", http.StatusNotFound)
			return
		}
		// A positive duration proves audio is present, not which provider
		// supplied it. Preserve the recorded outcome for reconciliation.
		switch job.State {
		case "audio_requested", "audio_uncertain", "uncertain":
			job.Message = "同步已检测到音频，请在 LingQ 中试听并核对完整性。"
		}
	}

	g.revision = row.Revision
	ready := err == nil && !job.Running && row.Previous.LessonID == 0
	view := &publishView{Audio: &row}
	if same {
		view.Job = job
		switch job.State {
		case "running", "audio_requested", "audio_confirmed", "audio_exists", "audio_uncertain", "uncertain":
			ready = false
		}
	} else if job.Running {
		view.Message = "另一项任务正在执行，请稍后刷新。"
	}
	if r.Method == http.MethodPost {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/x-www-form-urlencoded" {
			http.Error(w, "请使用页面表单", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if r.ParseForm() != nil || !h.consume(r.PostForm.Get("token"), g) {
			http.Error(w, "课时或表单已更新，请刷新后核对", http.StatusForbidden)
			return
		}
		f := r.PostForm
		provider := f.Get("provider")
		available := provider == "lingq" || provider == "kokoro" && row.LocalReady
		if !fields(f, "provider") || f.Get("confirm") != "yes" || !available {
			http.Error(w, "请选择可用的语音服务并确认生成", http.StatusBadRequest)
			return
		}
		if !ready || service.StartAudio(g.account, row, provider) != nil {
			http.Error(w, "暂时无法提交，请核对音频生成进度", http.StatusConflict)
			return
		}
		http.Redirect(w, r, g.action, http.StatusSeeOther)
		return
	}
	if ready {
		view.AudioToken = h.issue(g)
		if view.AudioToken == "" {
			http.Error(w, "暂时无法生成表单，请稍后刷新", http.StatusServiceUnavailable)
			return
		}
	} else if job.Running {
		w.Header().Set("Refresh", "4")
	}
	renderPublish(w, page{CanPublish: true, Section: "/publish", Publishing: view, Heading: "生成课时音频"})
}
