package publishing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lingq_upload/internal/lingq"
	"lingq_upload/internal/storage"
)

// Job captures only the outcome and identifiers, never worker diagnostics or secrets.
type Job struct {
	AccountID       int64
	CourseID        int64 `json:"course_id"`
	LessonID        int64 `json:"lesson_id,omitempty"`
	Target, Started string
	Reader          string `json:"reader,omitempty"`
	State           string `json:"state"`
	Running         bool
	Message         string `json:"-"`
	SyncFailed      bool
}

// Service serializes confirmed dashboard operations independently of page requests.
type Service struct {
	db                      *storage.Store
	runtime, database, root string
	mu                      sync.Mutex
	latest                  Job
	credential              func(context.Context) (string, error)
	upload                  func(context.Context, string, string, int64) Job
	change                  func(context.Context, string, storage.Batch, string) (string, error)
	refresh                 func(context.Context, string, int64) error
	prepare                 func(context.Context, Reader, string) error
	generate                func(context.Context, string, int64, storage.Course, storage.Lesson, string, func(context.Context, string) ([]byte, error)) (string, error)
}

// New configures an opt-in worker. Merely starting the dashboard does not load credentials.
func New(db *storage.Store, database, runtime, media string) (*Service, error) {
	root, err := mediaRoot(media)
	if err != nil || db == nil || strings.TrimSpace(database) == "" || !filepath.IsAbs(runtime) {
		return nil, errors.New("invalid publishing configuration")
	}
	dir, err := os.Lstat(runtime)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0022 != 0 {
		return nil, errors.New("unsafe publishing directory")
	}
	database, err = filepath.Abs(database)
	if err != nil {
		return nil, err
	}
	s := &Service{db: db, runtime: runtime, database: database, root: root, change: lingq.SetVisibility}
	s.credential = s.readKey
	s.upload = s.runUpload
	s.refresh = s.syncCatalog
	s.prepare = s.downloadReader
	s.generate = lingq.GenerateLessonAudio
	data, err := os.ReadFile(filepath.Join(runtime, "latest.json"))
	if err == nil {
		if json.Unmarshal(data, &s.latest) != nil {
			return nil, errors.New("invalid publishing state")
		}
		if s.latest.Running {
			s.latest.Running = false
			s.latest.State = "uncertain"
		}
	} else if !os.IsNotExist(err) {
		return nil, errors.New("cannot read publishing state")
	}
	return s, nil
}

// Root is the trusted local media root. Never include this value in HTTP responses.
func (s *Service) Root() string { return s.root }

// Revision binds an approval to the catalog and every current rights review.
func Revision(c storage.RightsCourse) string {
	h := sha256.New()
	fmt.Fprintln(h, c.Scope, c.Decision)
	for _, a := range c.Assets {
		fmt.Fprintln(h, a.Asset, a.Decision, a.Revision)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Shareable requires a current review covering the full library distribution.
func Shareable(c storage.RightsCourse) bool {
	if c.Decision != "cleared" || len(c.Assets) != 5 {
		return false
	}
	for _, a := range c.Assets {
		if a.Decision == "not_applicable" && (a.Asset == "audio" && c.HasAudio || a.Asset == "cover" && c.HasCover) {
			return false
		}
		if a.Stale || (a.Decision != "cleared" && a.Decision != "not_applicable") || len(a.Territories) != 1 ||
			!strings.EqualFold(a.Territories[0], "worldwide") {
			return false
		}
	}
	return true
}

var messages = map[string]string{
	"audio_requested":   "LingQ 正在处理音频，尚未确认生成完成。请在阅读器中查看进度。",
	"audio_confirmed":   "已在 LingQ 确认私密课时有音频。请试听并核对完整性。",
	"audio_exists":      "该课时已有音频，已保留原录音。",
	"audio_changed":     "课时、课程或音频状态已变化，请先同步并核对。",
	"audio_unavailable": "当前语音不可用。请检查 LingQ 会员权限或本机模型设置。",
	"audio_failed":      "未能生成音频。请检查网络、课文和语音设置。",
	"audio_uncertain":   "未能确认生成结果。请在 LingQ 中核对，请勿重复提交。",
	"ready":             "文件已准备好，请核对课时后确认私密上传。",
	"prepare_failed":    "无法准备课时。请检查来源是否提供完整的 EPUB 和配套录音，或手动选择已核对的文件。",
	"audio_gap":         "录音缺少部分原文，已停止上传。请更换完整录音。",
	"running":           "任务执行中，请稍后刷新。请勿重复提交。", "private": "已确认课程与全部课时均为私密。", "external": "已确认课程与全部课时均为外部链接。", "shared": "已确认课程与全部课时均已分享。",
	"pending": "已提交给 LingQ 审核。仍有内容待审核。", "duplicate": "已有同名课程、可能重复的公开内容或上传记录。已停止新建，请先核对。", "incomplete": "未能完成 LingQ 公开目录核查，已停止上传。",
	"invalid":   "文件或章节不符合要求。请核对 EPUB、音轨和书籍信息。",
	"uncertain": "无法确认完整结果。请先在 LingQ 和上传记录中核实，切勿直接重试。",
	"changed":   "课程信息或授权审核已变化。请同步后重新核对。", "source": "外部模式仅适用于每节课都链接原始媒体且未上传音频的课程。",
	"failed": "操作失败，请检查账号配置、网络和上传记录。",
}

// Latest reports the last operation to the same catalog owner only.
func (s *Service) Latest(account int64) Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.latest
	if j.AccountID != account || account < 1 {
		return Job{}
	}
	j.Message = messages[j.State]
	if j.SyncFailed {
		j.Message += " 目录同步未完成，课程库可能仍显示上次的状态。"
	}
	return j
}

func (s *Service) save(j Job) error {
	return s.saveTo(j, filepath.Join(s.runtime, "latest.json"))
}

func (s *Service) saveTo(j Job, destination string) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(s.runtime, ".job-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), destination)
}

// StartUpload only creates a private course. Publication is a separate operation.
func (s *Service) StartUpload(account int64, book string) error {
	if len(book) != 64 {
		return errors.New("invalid book")
	}
	return s.start(Job{AccountID: account, Target: "private"}, book, "")
}

// StartChange requires a fresh matching inventory and explicit visibility choice.
func (s *Service) StartChange(account, course int64, target, revision string) error {
	if course <= 0 || revision == "" || (target != "private" && target != "external" && target != "shared") {
		return errors.New("invalid visibility request")
	}
	return s.start(Job{AccountID: account, CourseID: course, Target: target}, "", revision)
}

func (s *Service) start(j Job, book, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.AccountID < 1 || s.latest.Running {
		return errors.New("publishing unavailable")
	}
	j.Running = true
	j.State = "running"
	j.Started = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.save(j); err != nil {
		return err
	}
	s.latest = j
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		result := s.execute(ctx, j, book, revision)
		result.Running = false
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.save(result); err != nil {
			result.State = "uncertain"
		}
		s.latest = result
	}()
	return nil
}

func (s *Service) execute(ctx context.Context, j Job, book, revision string) Job {
	j.State = "failed"
	account, err := s.db.CatalogAccount(ctx)
	if err != nil || account != j.AccountID {
		j.State = "changed"
		return j
	}
	if j.LessonID > 0 {
		return s.executeAudio(ctx, j, revision)
	}
	if j.Reader != "" {
		row, err := s.Reader(ctx, j.Reader)
		if err != nil || row.Revision() != revision || row.Step() == "" {
			j.State = "changed"
			return j
		}
		if j.Target == "prepare" && row.Step() == "prepare" {
			j.State = s.prepareReader(ctx, row)
			return j
		}
		if j.Target != "private" || row.Step() != "upload" || row.Book.ID != book {
			j.State = "changed"
			return j
		}
	} else if book != "" {
		// Local file uploads must enforce the same holds as discovery uploads.
		if err := s.CheckAudio(ctx, book); err != nil {
			j.State = "invalid"
			if errors.Is(err, ErrAudioGap) {
				j.State = "audio_gap"
			}
			return j
		}
	}
	key, err := s.credential(ctx)
	if err != nil {
		return j
	}
	if book != "" {
		path, err := ResolveBook(s.root, book)
		if err != nil {
			j.State = "invalid"
			return j
		}
		result := s.upload(ctx, key, path, account)
		j.State, j.CourseID = result.State, result.CourseID
	} else {
		batch, rights, err := s.db.Publication(ctx, j.CourseID)
		if err != nil || batch.AccountID != account || Revision(rights) != revision ||
			(j.Target == "shared" && !Shareable(rights)) ||
			(j.Target != "private" && s.unresolvedAudio(batch)) {
			j.State = "changed"
			return j
		}
		status, err := s.change(ctx, key, batch, j.Target)
		switch {
		case errors.Is(err, lingq.ErrVisibilityChanged):
			j.State = "changed"
			return j
		case errors.Is(err, lingq.ErrExternalSource):
			j.State = "source"
			return j
		case errors.Is(err, lingq.ErrVisibilityUncertain):
			j.State = "uncertain"
		case err != nil:
			return j
		default:
			j.State = status
		}
	}
	if j.CourseID > 0 && (j.State == j.Target || j.State == "pending" || j.State == "uncertain") {
		j.SyncFailed = s.refresh(ctx, key, account) != nil
	}
	return j
}

// RecordReview only updates local evidence. It cannot initiate a LingQ request.
func (s *Service) RecordReview(ctx context.Context, account int64, course storage.RightsCourse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest.Running {
		return errors.New("busy")
	}
	payload, err := json.Marshal(storage.RightsReport{AccountID: account, Courses: []storage.RightsCourse{course}})
	if err != nil {
		return err
	}
	return s.db.ImportCourseRights(ctx, course.ID, payload)
}

func (s *Service) readKey(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(s.runtime, "read-key"))
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin"}
	raw, err := cmd.Output()
	key := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "Token "))
	if err != nil || key == "" || key == "Token" || strings.ContainsAny(key, " \r\n\t") {
		return "", errors.New("credential unavailable")
	}
	return "Token " + key, nil
}

func (s *Service) runUpload(ctx context.Context, key, dir string, account int64) Job {
	cmd := exec.CommandContext(ctx, filepath.Join(s.runtime, "venv/bin/python"), "-B", filepath.Join(s.runtime, "dashboard_upload.py"), dir, strconv.FormatInt(account, 10))
	cmd.Dir = s.runtime
	cmd.Env = []string{"PATH=/usr/bin:/bin", "PYTHONNOUSERSITE=1", "PYTHON_DOTENV_DISABLED=1", "PYTHONUTF8=1", "APIKey=" + key,
		"postAddress=https://www.lingq.com/api/v3/en/lessons/", "status=private", "LINGQ_ANALYTICS_DB=" + s.database, "LINGQ_MEDIA_ROOT=" + s.root}
	data, err := cmd.Output()
	var out Job
	if err == nil && json.Unmarshal(data, &out) == nil && out.CourseID >= 0 {
		switch out.State {
		case "private":
			if out.CourseID > 0 {
				return out
			}
		case "duplicate", "incomplete", "invalid", "failed", "uncertain":
			return out
		}
	}
	return Job{State: "uncertain"}
}

func (s *Service) syncCatalog(ctx context.Context, key string, account int64) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	b, err := lingq.FetchCatalog(ctx, key, "en")
	if err != nil || b.AccountID != account {
		return errors.New("catalog refresh failed")
	}
	b.CatalogLanguage = "en"
	b.Status = "complete"
	b.ObservedAt = time.Now().UTC()
	b.RunID = "catalog-en-" + b.ObservedAt.Format(time.RFC3339Nano)
	return s.db.Import(ctx, b)
}
