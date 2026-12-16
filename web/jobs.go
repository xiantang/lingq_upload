package web

import (
	"context"
	"net/http"
	"time"

	"lingq_upload/internal/storage"
)

type jobView struct {
	Jobs []jobRow
}

type jobRow struct {
	Name, Schedule, Timezone                           string
	LastRun, FinishedAt, NextRun, LastSuccess, InputAt string
	Duration, Result, Class, Failure                   string
	Missed, Stale                                      bool
}

func (p *page) loadJobs(ctx context.Context, db *storage.Store, query string, now time.Time) int {
	if query != "" {
		return http.StatusBadRequest
	}
	jobs, err := db.Jobs(ctx, now)
	if err != nil {
		return http.StatusInternalServerError
	}
	p.Heading = "定时任务"
	for _, job := range jobs {
		p.Jobs = append(p.Jobs, formatJob(job))
	}
	return http.StatusOK
}

// Job timestamps already carry the schedule's offset, which may change across runs.
func jobTime(value string) string {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatJob(j storage.JobStatus) jobRow {
	row := jobRow{
		Name: map[string]string{
			"snapshot": "课程快照", "points": "积分同步", "monthly": "收益月报",
			"discovery": "内容发现", "audio": "音频处理", "ranking": "热度排行", "weekly": "周报",
		}[j.Job],
		Schedule:    "未启用",
		LastRun:     jobTime(j.LastRun),
		FinishedAt:  jobTime(j.FinishedAt),
		LastSuccess: jobTime(j.LastSuccess),
		Duration:    duration(j.DurationSeconds),
	}
	if j.Enabled || j.LastRun != "" || j.LastSuccess != "" {
		row.Timezone = j.Timezone
	}
	if j.Enabled {
		row.Schedule = map[string]string{"daily": "每天", "weekly": "每周", "monthly": "每月"}[j.Frequency]
		if row.Schedule == "" {
			row.Schedule = "已启用"
		}
		row.InputAt = jobTime(j.InputAt)
		row.NextRun = jobTime(j.NextRun)
		row.Missed, row.Stale = j.Missed, j.Stale
	}
	switch j.Result {
	case "running":
		row.Result, row.Class = "运行中", "running"
	case "success":
		row.Result, row.Class = "成功", "succeeded"
	case "failed":
		row.Result, row.Class = "失败", "failed"
	default:
		row.Result = "结果未知"
		if j.LastRun == "" {
			row.Result = "暂无运行记录"
		}
	}
	if j.ErrorCode != "" || j.Result == "failed" {
		row.Failure = map[string]string{
			"sync": "课程同步失败", "points": "积分同步失败", "report": "报告生成失败",
			"timeout": "运行超时", "interrupted": "运行中断（可能因重启）",
			"configuration": "配置无效", "unavailable": "数据不可用", "internal": "内部错误",
		}[j.ErrorCode]
		if row.Failure == "" {
			row.Failure = "原因未知"
		}
	}
	return row
}
