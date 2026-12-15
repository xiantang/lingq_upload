package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

type analysis struct {
	Days          int
	Revenue       storage.RevenueReport
	Latest        storage.RevenuePeriod
	Peak          int64
	Trends        storage.TrendReport
	Performance   storage.PerformanceReport
	Chapters      storage.ChapterReport
	Chapter       storage.ChapterCourse
	Rights        storage.RightsReport
	Rows          []storage.TrendRow
	Scope, Filter string
}

func (p *page) loadReport(ctx context.Context, db *storage.Store, u *url.URL) int {
	var err error
	if p.Section == "/revenue" {
		p.Heading = "积分与收益"
		p.Revenue, err = db.Revenue(ctx, 0)
		if err != nil {
			return http.StatusInternalServerError
		}
		for _, m := range p.Revenue.Months {
			p.Peak = max(p.Peak, m.Rewards)
			p.Latest = m
		}
		return http.StatusOK
	}
	p.Days, err = dashboard.ReportDays(u.RawQuery)
	if err != nil {
		return http.StatusBadRequest
	}
	if p.Section == "/chapters" {
		p.Heading = "章节对比"
		q := u.Query()
		var id int64
		if q.Has("course") {
			id, err = strconv.ParseInt(q.Get("course"), 10, 64)
			if err != nil || id < 1 || len(q["course"]) != 1 {
				return http.StatusBadRequest
			}
		}
		p.Chapters, err = db.Chapters(ctx, p.Days)
		if err != nil {
			return http.StatusInternalServerError
		}
		if id == 0 {
			return http.StatusOK
		}
		for _, course := range p.Chapters.Courses {
			if course.ID == id {
				p.Chapter = course
				for _, row := range course.Chapters {
					if row.Views != nil {
						p.Peak = max(p.Peak, *row.Views)
					}
				}
				return http.StatusOK
			}
		}
		return http.StatusNotFound
	}
	if p.Section == "/performance" {
		p.Heading = "内容表现"
		p.Performance, err = db.Performance(ctx, p.Days)
		if err != nil {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}
	p.Heading = "热度排行"
	q := u.Query()
	p.Scope, p.Filter = q.Get("scope"), q.Get("status")
	if (p.Scope != "" && p.Scope != "lessons") || (p.Filter != "" && (p.Days == 0 || trendLabels[p.Filter] == "" || p.Filter == "lifetime")) {
		return http.StatusBadRequest
	}
	p.Page = 1
	if q.Has("page") {
		p.Page, err = strconv.Atoi(q.Get("page"))
		if err != nil || p.Page < 1 || p.Page > 1000000 {
			return http.StatusBadRequest
		}
	}
	p.Trends, err = db.Trending(ctx, p.Days)
	if err != nil {
		return http.StatusInternalServerError
	}
	rows := p.Trends.Courses
	if p.Scope == "lessons" {
		rows = p.Trends.Lessons
	}
	p.PageSize = 25
	for _, r := range rows {
		if p.Filter != "" && r.Status != p.Filter {
			continue
		}
		if p.Total/p.PageSize == p.Page-1 {
			p.Rows = append(p.Rows, r)
		}
		p.Total++
	}
	return http.StatusOK
}

var chapterWarnings = map[string]string{
	"single_lesson": "仅一节课", "order_unknown": "顺序未知", "order_changed": "顺序变更",
	"missing_chapters": "章节缺失或变动", "not_shared": "含未分享课时",
	"incomplete_window": "观测不足", "zero_first": "首章为零",
	"low_sample": "首章不足 20 次", "above_one": "末章高于首章",
}

var rightsDecisions = map[string]string{
	"unverified": "待核实", "restricted": "受限", "cleared": "已核实", "not_applicable": "不适用",
}

func ratio(n *float64) string {
	if n == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", *n*100)
}

// Avoid calling a visible row the first or last chapter if the order is unknown.
func endpoints(c storage.ChapterCourse) [2]*int64 {
	for _, w := range c.Warnings {
		switch w {
		case "single_lesson", "order_unknown", "order_changed", "missing_chapters":
			return [2]*int64{}
		}
	}
	return [2]*int64{c.Chapters[0].Views, c.Chapters[len(c.Chapters)-1].Views}
}

var trendLabels = map[string]string{
	"lifetime": "累计", "rising": "增长", "declining": "下降", "inactive": "零新增", "steady": "持平", "active": "有新增", "unavailable": "数据不足",
}

func (p page) TrendURL(n int) string {
	q := url.Values{"days": {strconv.Itoa(p.Days)}, "page": {strconv.Itoa(n)}}
	if p.Scope != "" {
		q.Set("scope", p.Scope)
	}
	if p.Filter != "" {
		q.Set("status", p.Filter)
	}
	return "/trending?" + q.Encode()
}

func decimal(value *float64) string {
	if value == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f", *value)
}

func percent(value *float64) string {
	if value == nil {
		return "—"
	}
	return decimal(value) + "%"
}

func fixed(n int64) string {
	whole := number(n / 100)
	if n < 0 && n > -100 {
		whole = "-0"
	}
	cents := n % 100
	if cents < 0 {
		cents = -cents
	}
	return fmt.Sprintf("%s.%02d", whole, cents)
}

func points(n int64) string { return strings.TrimSuffix(fixed(n), ".00") }

func height(value, peak int64) int {
	if peak <= 0 || value <= 0 {
		return 0
	}
	return max(1, int(100*float64(value)/float64(peak)))
}

func goal(rewards, target int64) string {
	if target <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", float64(rewards)/float64(target))
}

func newest(periods []storage.RevenuePeriod) []storage.RevenuePeriod {
	out := make([]storage.RevenuePeriod, len(periods))
	for i, x := range periods {
		out[len(out)-1-i] = x
	}
	return out
}

func label(s string) string {
	switch s {
	case "Unknown":
		return "未识别"
	case "Multiple":
		return "多个题材"
	case "New":
		return "新课程"
	case "Existing":
		return "已有课程"
	default:
		return s
	}
}
