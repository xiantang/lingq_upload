package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
)

type publishView struct {
	Reader                                                      *publishing.Reader
	Audio                                                       *publishing.AudioLesson
	AudioToken                                                  string
	HasAudio, HasCover                                          bool
	Shareable                                                   bool
	Books                                                       []publishing.Book
	Selected, UploadToken, StageToken, ChangeToken, ReviewToken string
	Message                                                     string
	Course                                                      storage.RightsCourse
	LessonCount                                                 int
	Job                                                         publishing.Job
}

type publishHandler struct {
	db      *storage.Store
	service *publishing.Service
	mu      sync.Mutex
	nonces  map[string]grant
}
type grant struct {
	peer, action, revision string
	account                int64
	expires                time.Time
}

func (h *publishHandler) issue(g grant) string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if len(h.nonces) >= 512 {
		for k, v := range h.nonces {
			if now.After(v.expires) {
				delete(h.nonces, k)
			}
		}
		if len(h.nonces) >= 512 {
			var oldest string
			for k, v := range h.nonces {
				if oldest == "" || v.expires.Before(h.nonces[oldest].expires) {
					oldest = k
				}
			}
			delete(h.nonces, oldest)
		}
	}
	g.expires = now.Add(30 * time.Minute)
	token := hex.EncodeToString(b[:])
	h.nonces[token] = g
	return token
}
func (h *publishHandler) consume(token string, want grant) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	g, ok := h.nonces[token]
	if !ok {
		return false
	}
	delete(h.nonces, token)
	want.expires = g.expires
	return g == want && time.Now().Before(g.expires)
}

func (h *publishHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Native form submissions need the browser's same-origin Origin header.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	path := r.URL.Path
	post := r.Method == http.MethodPost
	if !post && r.Method != http.MethodGet {
		http.Error(w, "请求方式不支持", 405)
		return
	}
	if post && (r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+r.Host ||
		len(r.Header.Values("Sec-Fetch-Site")) > 1 || (r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin")) {
		http.Error(w, "请求来源无效", 403)
		return
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "访问受限", 403)
		return
	}
	ctx := r.Context()
	view := &publishView{}
	account, err := h.db.CatalogAccount(ctx)
	if err != nil {
		http.Error(w, "请先完成一次英语课程同步", 409)
		return
	}
	g := grant{peer: peer, account: account, action: path}
	if !post && path == "/publish/voice/kokoro.mp3" && r.URL.RawQuery == "" {
		sample, err := h.service.VoiceSample()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		http.ServeContent(w, r, "sample.mp3", time.Time{}, bytes.NewReader(sample))
		return
	}
	if strings.HasPrefix(path, "/publish/audio/") {
		h.audio(w, r, g, h.service)
		return
	}
	if strings.HasPrefix(path, "/publish/reader/") {
		h.reader(w, r, g)
		return
	}
	var courseID int64
	if strings.HasPrefix(path, "/publish/course/") || (post && strings.HasPrefix(path, "/publish/review/")) {
		last := path[strings.LastIndex(path, "/")+1:]
		courseID, err = strconv.ParseInt(last, 10, 64)
		if err != nil || courseID < 1 || strconv.FormatInt(courseID, 10) != last {
			http.NotFound(w, r)
			return
		}
		b, c, err := h.db.Publication(ctx, courseID)
		if err != nil || b.AccountID != account {
			http.Error(w, "未找到当前账号的课程", 404)
			return
		}
		g.revision = publishing.Revision(c)
		view.Course = c
		view.Shareable = publishing.Shareable(c)
		view.HasAudio, view.HasCover = c.HasAudio, c.HasCover
		view.LessonCount = len(b.Lessons)
	}
	if post {
		if path == "/publish/stage" {
			h.stage(w, r, g)
			return
		}
		if courseID == 0 && path != "/publish/upload" {
			http.NotFound(w, r)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/x-www-form-urlencoded" {
			http.Error(w, "请使用页面表单", 415)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if r.ParseForm() != nil || !h.consume(r.PostForm.Get("token"), g) {
			http.Error(w, "表单已失效，请刷新后再试", 403)
			return
		}
		f := r.PostForm
		if f.Get("confirm") != "yes" {
			http.Error(w, "请明确确认后再提交", 400)
			return
		}
		var opErr error
		switch {
		case path == "/publish/upload":
			if !fields(f, "book") || !validBookID(f.Get("book")) {
				http.Error(w, "请选择待上传书籍", 400)
				return
			}
			opErr = h.service.StartUpload(account, f.Get("book"))
		case strings.HasPrefix(path, "/publish/review/"):
			if !reviewForm(f, &view.Course) {
				http.Error(w, "请提供完整授权信息", 400)
				return
			}
			opErr = h.service.RecordReview(ctx, account, view.Course)
			if opErr == nil {
				http.Redirect(w, r, fmt.Sprintf("/publish/course/%d?reviewed=1", courseID), 303)
				return
			}
		default:
			target := f.Get("visibility")
			if !fields(f, "visibility") || (target != "private" && target != "external" && target != "shared") {
				http.Error(w, "可见范围无效", 400)
				return
			}
			if target == "shared" && !publishing.Shareable(view.Course) {
				http.Error(w, "请先核实全部素材的全球分享授权", 403)
				return
			}
			opErr = h.service.StartChange(account, courseID, target, g.revision)
		}
		if opErr != nil {
			http.Error(w, "当前操作无法提交，请核对最新状态后重试", 409)
			return
		}
		http.Redirect(w, r, "/publish", 303)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > 1 {
		http.Error(w, "参数无效", 400)
		return
	}
	p := page{CanPublish: true, Section: "/publish", Publishing: view, Heading: "上传课程"}
	view.Job = h.service.Latest(account)
	switch {
	case courseID > 0:
		if view.Job.CourseID != courseID {
			view.Job = publishing.Job{Running: view.Job.Running}
			if view.Job.Running {
				view.Message = "另一项任务正在执行，请稍后刷新。"
			}
		}
		if len(query) != 0 && (len(query["reviewed"]) != 1 || query.Get("reviewed") != "1") {
			http.Error(w, "参数无效", 400)
			return
		}

		if query.Get("reviewed") == "1" && publishing.Shareable(view.Course) {
			view.Message = "审核已保存。提交分享仍需单独确认。"
		}
		p.Heading = "课程可见范围"
		view.ChangeToken = h.issue(g)
		g.action = fmt.Sprintf("/publish/review/%d", courseID)
		view.ReviewToken = h.issue(g)
	case path == "/publish":
		if len(query) != 0 && (len(query["book"]) != 1 || !validBookID(query.Get("book"))) {
			http.Error(w, "参数无效", 400)
			return
		}
		view.Books, err = publishing.Books(h.service.Root())
		if err != nil {
			http.Error(w, "暂时无法读取待上传书籍", 500)
			return
		}
		view.Selected = query.Get("book")
		if view.Selected != "" {
			view.Message = "文件已在本机保存，请核对所选书籍后确认私密上传。"
		}
		g.action = "/publish/stage"
		view.StageToken = h.issue(g)
		g.action = "/publish/upload"
		view.UploadToken = h.issue(g)
	default:
		http.NotFound(w, r)
		return
	}
	renderPublish(w, p)
}

func renderPublish(w http.ResponseWriter, p page) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "layout", p); err != nil {
		http.Error(w, "页面暂时无法显示", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func validBookID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 64 && err == nil
}

func fields(f url.Values, allowed ...string) bool {
	names := map[string]bool{"confirm": true, "token": true}
	for _, field := range allowed {
		names[field] = true
	}
	for k, v := range f {
		if len(v) != 1 || !names[k] {
			return false
		}
	}
	return true
}

func reviewForm(f url.Values, c *storage.RightsCourse) bool {
	if !fields(f, "source", "reviewer", "territories", "evidence", "attribution", "absent_edition", "absent_translation", "absent_audio", "absent_cover") ||
		f.Get("territories") != "worldwide" {
		return false
	}
	for _, key := range []string{"source", "reviewer", "evidence"} {
		if strings.TrimSpace(f.Get(key)) == "" {
			return false
		}
	}
	for i, a := range c.Assets {
		a.Decision = "cleared"
		if absent := f.Get("absent_" + a.Asset); absent != "" {
			if absent != "yes" || a.Asset == "text" || a.Asset == "audio" && c.HasAudio || a.Asset == "cover" && c.HasCover {
				return false
			}
			a.Decision = "not_applicable"
		}
		a.Territories = []string{"worldwide"}
		a.Evidence = strings.TrimSpace(f.Get("evidence"))
		a.Source = strings.TrimSpace(f.Get("source"))
		a.Attribution = strings.TrimSpace(f.Get("attribution"))
		a.Reviewer = strings.TrimSpace(f.Get("reviewer"))
		a.ReviewDate = time.Now().In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
		c.Assets[i] = a
	}
	return true
}

func (h *publishHandler) stage(w http.ResponseWriter, r *http.Request, g grant) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(15 * time.Minute)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)
	r.Body = http.MaxBytesReader(w, r.Body, (1<<30)+(2<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "文件表单无效", 400)
		return
	}
	part, err := mr.NextRawPart()
	if err != nil || part.FormName() != "token" || part.FileName() != "" {
		http.Error(w, "缺少表单凭证", 403)
		return
	}
	value, err := io.ReadAll(io.LimitReader(part, 65))
	if err != nil || !h.consume(string(value), g) {
		http.Error(w, "表单已失效，请刷新后再试", 403)
		return
	}
	book, err := publishing.ReceiveBook(h.service.Root(), mr)
	if err == publishing.ErrStorybookFolder {
		http.Error(w, "请在资源发现的 Storybooks Canada 列表中选择故事，点击上传课程。", 400)
		return
	}
	if err != nil {
		http.Error(w, "请核对文件类型、大小和书籍信息后重新选择。", 400)
		return
	}
	http.Redirect(w, r, "/publish?book="+book.ID, 303)
}
