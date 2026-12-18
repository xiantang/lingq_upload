package publishing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"lingq_upload/internal/storage"
)

// AudioLesson is a local, read-only selection. It never contains the lesson text.
type AudioLesson struct {
	Course     storage.Course
	Lesson     storage.Lesson
	Revision   string
	LocalReady bool
	HasSample  bool
	Previous   Job
}

var errAudioLesson = errors.New("unavailable private lesson")

// AudioLesson checks the current English snapshot without contacting LingQ.
// Zero duration identifies candidates only. The worker must confirm remotely.
func (s *Service) AudioLesson(ctx context.Context, account, course, lesson int64) (AudioLesson, error) {
	batch, review, err := s.db.Publication(ctx, course)
	if err != nil || account <= 0 || batch.AccountID != account || batch.Courses[0].Visibility != "private" {
		return AudioLesson{}, errAudioLesson
	}
	for _, l := range batch.Lessons {
		if l.ID != lesson || l.CourseID != course || l.Visibility != "private" || l.DurationSeconds == nil || *l.DurationSeconds != 0 {
			continue
		}
		row := AudioLesson{Course: batch.Courses[0], Lesson: l, LocalReady: s.localVoiceReady()}
		row.HasSample = row.LocalReady && s.sampleReady()
		row.Revision = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s/%t", account, course, lesson, review.Scope, row.LocalReady))))
		data, err := os.ReadFile(s.audioRecord(account, course, lesson))
		if err == nil {
			if json.Unmarshal(data, &row.Previous) != nil || row.Previous.AccountID != account || row.Previous.LessonID != lesson || row.Previous.CourseID != course {
				return AudioLesson{}, errAudioLesson
			}
			row.Previous.Message = messages[row.Previous.State]
		} else if !os.IsNotExist(err) {
			return AudioLesson{}, errAudioLesson
		}
		return row, nil
	}
	return AudioLesson{}, errAudioLesson
}

// Only the installer creates this fixed English sample. Lesson narration is
// never stored here or served to a browser.
func (s *Service) sampleReady() bool {
	info, err := os.Lstat(filepath.Join(s.runtime, "kokoro", "sample.mp3"))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 256<<10
}

// VoiceSample returns the optional, synthetic Kokoro demo.
func (s *Service) VoiceSample() ([]byte, error) {
	if !s.sampleReady() {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(s.runtime, "kokoro", "sample.mp3"))
}

func (s *Service) localVoiceReady() bool {
	for _, name := range []string{"synthesize_lesson.py", "kokoro/venv/bin/python", "kokoro/kokoro-v1.0.onnx", "kokoro/voices-v1.0.bin"} {
		info, err := os.Stat(filepath.Join(s.runtime, name))
		if err != nil || !info.Mode().IsRegular() || strings.HasSuffix(name, "/python") && info.Mode().Perm()&0111 == 0 {
			return false
		}
	}
	return true
}

// StartAudio queues one explicit generation choice. No provider is a fallback.
func (s *Service) StartAudio(account int64, row AudioLesson, provider string) error {
	if row.Revision == "" || row.Previous.LessonID != 0 || row.Lesson.ID <= 0 || row.Course.ID <= 0 || row.Lesson.CourseID != row.Course.ID ||
		(provider != "lingq" && !(provider == "kokoro" && row.LocalReady)) {
		return errAudioLesson
	}
	return s.start(Job{AccountID: account, CourseID: row.Course.ID, LessonID: row.Lesson.ID, Target: provider}, "", row.Revision)
}

func (s *Service) audioRecord(account, course, lesson int64) string {
	return filepath.Join(s.runtime, fmt.Sprintf("audio-%d-%d-%d.json", account, course, lesson))
}

// Until a sync observes the new duration (which changes the rights scope),
// unresolved generation must not be shared using the review for a silent lesson.
func (s *Service) unresolvedAudio(batch storage.Batch) bool {
	for _, l := range batch.Lessons {
		if l.DurationSeconds != nil && *l.DurationSeconds > 0 {
			continue
		}
		if _, err := os.Lstat(s.audioRecord(batch.AccountID, l.CourseID, l.ID)); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

func (s *Service) executeAudio(ctx context.Context, j Job, revision string) Job {
	row, err := s.AudioLesson(ctx, j.AccountID, j.CourseID, j.LessonID)
	if err != nil || row.Revision != revision || row.Previous.LessonID != 0 || (j.Target != "lingq" && !(j.Target == "kokoro" && row.LocalReady)) {
		j.State = "audio_changed"
		return j
	}
	key, err := s.credential(ctx)
	if err != nil {
		j.State = "audio_failed"
		return j
	}
	// An interrupted job must remain protected even after a different lesson
	// becomes the most recent operation. No prose or generated audio is saved.
	path := s.audioRecord(j.AccountID, j.CourseID, j.LessonID)
	j.Running = false
	j.State = "audio_uncertain"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		j.State = "audio_changed"
		return j
	}
	err = json.NewEncoder(f).Encode(j)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		j.State = "audio_failed"
		return j
	}
	state, _ := s.generate(ctx, key, j.AccountID, row.Course, row.Lesson, j.Target, s.synthesize)
	switch state {
	case "audio_changed", "audio_unavailable", "audio_failed":
		if os.Remove(path) == nil {
			j.State = state
		}
		return j
	case "audio_exists", "audio_requested", "audio_confirmed":
		j.State = state
		if s.saveTo(j, path) != nil {
			j.State = "audio_uncertain"
		}
		if state == "audio_confirmed" || state == "audio_exists" {
			j.SyncFailed = s.refresh(ctx, key, j.AccountID) != nil
		}
	}
	return j
}

// synthesize gives the local model only the selected lesson via stdin.
// No inherited environment, API token, text argument or diagnostic output.
func (s *Service) synthesize(ctx context.Context, text string) ([]byte, error) {
	if len(text) > 60000 || strings.TrimSpace(text) == "" || !s.localVoiceReady() {
		return nil, errAudioLesson
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	model := filepath.Join(s.runtime, "kokoro")
	cmd := exec.CommandContext(ctx, filepath.Join(model, "venv/bin/python"), "-I", "-B", filepath.Join(s.runtime, "synthesize_lesson.py"), model)
	cmd.Dir = s.runtime
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=en_US.UTF-8"}
	cmd.Stdin = strings.NewReader(text)
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errAudioLesson
	}
	const limit = 64 << 20
	data, err := io.ReadAll(io.LimitReader(out, limit+1))
	if err != nil || len(data) > limit {
		cancel()
	}
	if exitErr := cmd.Wait(); exitErr != nil || err != nil || len(data) < 256 || len(data) > limit ||
		!(bytes.HasPrefix(data, []byte("ID3")) || data[0] == 0xff && data[1]&0xe0 == 0xe0) {
		return nil, errAudioLesson
	}
	return data, nil
}
