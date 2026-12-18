package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
)

func TestJobsTemplate(t *testing.T) {
	seconds := int64(65)
	statuses := []storage.JobStatus{
		{
			Job: "snapshot", Enabled: true, Frequency: "daily", Timezone: "America/New_York",
			LastRun: "2026-03-07T06:00:00-05:00", FinishedAt: "2026-03-07T06:01:05-05:00",
			NextRun: "2026-03-08T06:00:00-04:00", LastSuccess: "2026-03-06T06:00:30-05:00",
			InputAt: "2026-03-05T04:00:00-05:00", DurationSeconds: &seconds,
			Result: "failed", ErrorCode: "timeout", Missed: true, Stale: true,
		},
		{Job: "points", Enabled: true, Result: "running"},
		{Job: "monthly", Enabled: true, Frequency: "monthly", Result: "failed", ErrorCode: "interrupted", Stale: true},
		{Job: "discovery", Result: "unknown"},
		{Job: "audio", Enabled: true, Result: "success"},
		{Job: "ranking", Enabled: true, Result: "failed", ErrorCode: "private-fixture<script>"},
		{Job: "weekly", Enabled: true, Frequency: "weekly", Result: "unknown"},
	}
	p := page{Heading: "定时任务"}
	for _, s := range statuses {
		p.Jobs = append(p.Jobs, formatJob(s))
	}
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, "jobs", p); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{
		"课程快照", "积分同步", "收益月报", "内容发现", "录音匹配", "资源评分", "发现周报",
		"每天 · America/New_York", "每月", "每周", "未启用", "暂无运行记录",
		"缺少输入数据", "2026-03-05 04:00:00",
		"2026-03-07 06:00:00", "2026-03-07 06:01:05", "2026-03-08 06:00:00", "2026-03-06 06:00:30",
		">1:05<", "运行中", "运行超时", "运行中断", "重启", "已错过", "输入数据已过期", ">成功<", "原因未知",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("jobs missing %q", want)
		}
	}
	for _, forbidden := range []string{"private-fixture", "<form", "<button"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("jobs unexpectedly contains %q", forbidden)
		}
	}
}

func TestJobsRejectQueryBeforeReading(t *testing.T) {
	var p page
	if got := p.loadJobs(context.Background(), nil, "run=snapshot", time.Time{}); got != http.StatusBadRequest {
		t.Fatalf("loadJobs returned %d", got)
	}
}

func TestJobsWithoutSchedules(t *testing.T) {
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	Handler(db).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/jobs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /jobs returned %d", w.Code)
	}
	body := w.Body.String()
	for _, label := range []string{"未启用", "暂无运行记录"} {
		if count := strings.Count(body, label); count != 7 {
			t.Errorf("expected all seven jobs to show %q, got %d", label, count)
		}
	}
}
