package web

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"strings"
)

// reader keeps selection server-side. The browser can submit only the current
// step for the exact row and reviewed files associated with its one-time token.
func (h *publishHandler) reader(w http.ResponseWriter, r *http.Request, g grant) {
	if r.URL.RawQuery != "" {
		http.Error(w, "参数无效", http.StatusBadRequest)
		return
	}
	slug := strings.TrimPrefix(r.URL.Path, "/publish/reader/")
	row, err := h.service.Reader(r.Context(), slug)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "暂时无法核对书籍和音频", http.StatusInternalServerError)
		return
	}
	g.revision = row.Revision()
	step := row.Step()
	job := h.service.Latest(g.account)
	// A completed or possibly partial write can precede the next catalog sync.
	if job.Reader == slug && job.Target == "private" && (job.State == "private" || job.State == "uncertain") {
		step = ""
	}
	if r.Method == http.MethodPost {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/x-www-form-urlencoded" {
			http.Error(w, "请使用页面表单", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if r.ParseForm() != nil || !h.consume(r.PostForm.Get("token"), g) {
			http.Error(w, "书籍或表单已更新，请刷新后核对", http.StatusForbidden)
			return
		}
		f := r.PostForm
		if !fields(f, "step") || step == "" || f.Get("step") != step ||
			(step == "upload" && f.Get("confirm") != "yes") || (step == "prepare" && f.Has("confirm")) {
			http.Error(w, "请核对所选书籍和操作", http.StatusBadRequest)
			return
		}
		if err := h.service.StartReader(g.account, row); err != nil {
			http.Error(w, "当前操作无法提交，请检查进度后重试", http.StatusConflict)
			return
		}
		http.Redirect(w, r, g.action, http.StatusSeeOther)
		return
	}
	view := &publishView{Reader: &row}
	if job.Reader == row.Slug {
		view.Job = job
		if job.Running {
			w.Header().Set("Refresh", "4")
		}
	} else if job.Running {
		view.Message = "另一项任务正在执行，请稍后刷新。"
	}
	if step != "" && !job.Running {
		view.UploadToken = h.issue(g)
	}
	renderPublish(w, page{CanPublish: true, Section: "/publish", Publishing: view, Heading: "上传课程 · " + row.Title})
}
