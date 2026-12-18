package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
	"lingq_upload/internal/storage"
	"lingq_upload/internal/weekly"
)

type discoveryView struct {
	CanPublish                                   bool
	Works, Pairs, Eligible, Unmatched            int
	Query, State, Band, Source                   string
	Latest                                       string
	Groups                                       []discoveryGroup
	Sources                                      []ranking.Source
	Week                                         weekly.Report
	Graded                                       []gradedBook
	GradedCount, ReaderCount, StorybooksCount    int
	GradedChecked, GradedMatched, GradedUploaded int
	GradedLatest                                 string
	Stale, GradedStale                           bool
}

type gradedBook struct {
	ID, Title, Author, URL, Slug                           string
	Source, Level, License, LicenseURL, AudioURL, Narrator string
	Restricted                                             bool
	Result, CheckedAt                                      string
	PublicCourseID, PublicLessonID, PrivateCourseID        int64
}

// addGraded keeps the counts scoped to the visible search results. An
// unfinished lookup and a private upload are independent of a public match.
func (d *discoveryView) addGraded(book gradedBook, check storage.GradedCheck, now time.Time) {
	if check.Title == book.Title {
		book.PrivateCourseID = check.PrivateCourseID
		if book.PrivateCourseID > 0 {
			d.GradedUploaded++
		}
		if at, err := time.Parse(time.RFC3339, check.CheckedAt); err == nil && !at.After(now) {
			book.Result = check.Result
			book.CheckedAt = at.In(time.FixedZone("SGT", 8*3600)).Format(time.DateOnly)
			if book.Result == "match" || book.Result == "no_match" {
				d.GradedChecked++
			}
			if book.Result == "match" {
				d.GradedMatched++
				book.PublicCourseID = check.PublicCourseID
				book.PublicLessonID = check.PublicLessonID
			}
		}
	}
	d.Graded = append(d.Graded, book)
}

type discoveryGroup struct {
	State string
	Rows  []discoveryRow
}

type discoveryRow struct {
	ranking.Row
	Author, Narrators string
	Chapters          int
	Views             *int64
}

// Only the service operator selects review paths. Never read a file named by a request.
func discoveryReviews(paths []string) ([]candidate.Document, error) {
	var files []string
	for _, name := range paths {
		info, err := os.Lstat(name)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("invalid review location")
		}
		if !info.IsDir() {
			files = append(files, name)
			continue
		}
		entries, err := os.ReadDir(name)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".json") && !strings.HasPrefix(entry.Name(), ".") {
				files = append(files, filepath.Join(name, entry.Name()))
			}
		}
	}
	return ranking.LoadReviews(files)
}

func (d *discoveryView) filters(query string) bool {
	params, err := url.ParseQuery(query)
	if err != nil {
		return false
	}
	for k, v := range params {
		if len(v) != 1 {
			return false
		}
		switch k {
		case "q":
			d.Query = strings.TrimSpace(v[0])
			if !utf8.ValidString(d.Query) || len(d.Query) > 250 || strings.ContainsAny(d.Query, "\x00\r\n") {
				return false
			}
		case "state":
			d.State = v[0]
			if !slices.Contains([]string{"", "ranked", "blocked", "incomplete", "unmatched", "graded"}, d.State) {
				return false
			}
		case "source":
			d.Source = v[0]
			if d.Source != "" && !discovery.IsGradedSource(d.Source) {
				return false
			}
		case "band":
			d.Band = v[0]
			if !slices.Contains([]string{"", "priority_review", "shortlist", "hold", "skip"}, d.Band) {
				return false
			}
		default:
			return false
		}
	}
	if d.Source != "" && d.State == "" {
		d.State = "graded"
	}
	if d.State != "graded" {
		d.Source = ""
	}
	return true
}

func (p *page) loadDiscovery(ctx context.Context, db *storage.Store, query string, paths []string, now time.Time) int {
	d := &p.Discovery
	d.CanPublish = p.CanPublish
	isWeek := p.Section == "/discovery/weekly"
	if (isWeek && query != "") || !d.filters(query) {
		return http.StatusBadRequest
	}
	reviews, err := discoveryReviews(paths)
	if err != nil {
		return http.StatusInternalServerError
	}
	if isWeek {
		p.Heading = "发现周报"
		d.Week, err = weekly.Build(ctx, db, now.In(time.FixedZone("SGT", 8*3600)), reviews)
		if err != nil {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}
	p.Heading = "资源发现"
	entries, err := db.Discoveries(ctx, "")
	if err != nil {
		return http.StatusInternalServerError
	}
	report, err := ranking.Build(entries, reviews, now)
	if err != nil {
		return http.StatusInternalServerError
	}

	d.Works, d.Eligible, d.Unmatched = report.DistinctWorks, report.EligiblePairs, len(report.Unmatched)
	d.Pairs = report.EligiblePairs + len(report.Incomplete) + len(report.Blocked)
	meta := map[string]*candidate.Candidate{}
	var latest, books, audio, graded time.Time
	for _, e := range entries {
		at := e.CatalogTime()
		meta[e.Document.Candidate.ID] = e.Document.Candidate
		switch e.Source {
		case "englishereader", "storybookscanada":
			d.GradedCount++
			if e.Source == "englishereader" {
				d.ReaderCount++
			} else {
				d.StorybooksCount++
			}
			if d.Source != "" && d.Source != e.Source {
				continue
			}
			if at.After(graded) {
				graded = at
			}
			continue
		case "gutenberg":
			if at.After(books) {
				books = at
			}
		case "librivox":
			if at.After(audio) {
				audio = at
			}
		}
		if at.After(latest) {
			latest = at
		}
	}
	if !latest.IsZero() {
		d.Latest = localTime(latest.Format(time.RFC3339))
	}
	d.Stale = !latest.IsZero() && (now.Sub(books) > 36*time.Hour || now.Sub(audio) > 36*time.Hour)
	jobs, err := db.Jobs(ctx, now)
	if err != nil {
		return http.StatusInternalServerError
	}
	for _, job := range jobs {
		switch job.Job {
		case "discovery", "audio", "ranking":
			if job.Missed || job.Result == "failed" {
				d.Stale = true
			}
		}
	}
	if !graded.IsZero() {
		d.GradedLatest = localTime(graded.Format(time.RFC3339))
		d.GradedStale = now.Sub(graded) > 36*time.Hour
	}
	q := strings.ToLower(d.Query)
	matches := func(fields ...string) bool {
		return q == "" || strings.Contains(strings.ToLower(strings.Join(fields, " ")), q)
	}
	if d.GradedCount > 0 && (d.State == "" || d.State == "graded") && d.Band == "" {
		checks, err := db.GradedChecks(ctx)
		if err != nil {
			return http.StatusInternalServerError
		}
		for _, e := range entries {
			if !discovery.IsGradedSource(e.Source) || (d.Source != "" && d.Source != e.Source) {
				continue
			}
			doc := e.Document
			book := gradedBook{ID: doc.Candidate.ID, Title: doc.Title, Author: doc.Author, URL: e.SourceURL, Source: doc.Source}
			if e.Source == "englishereader" {
				book.Slug = strings.TrimPrefix(e.SourceURL, "https://english-e-reader.net/book/")
			}
			if s := e.Storybook; s != nil {
				book.Slug = "storybookscanada-" + strings.TrimPrefix(e.WorkID, "storybookscanada:en:")
				book.Level, book.License, book.LicenseURL, book.AudioURL, book.Narrator = doc.Level, s.LicenseLabel(), s.LicenseURL, s.AudioURL, s.Narrator
				book.Restricted = strings.Contains(s.LicenseURL, "-nc") || strings.Contains(s.LicenseURL, "-nd")
			}
			if matches(doc.Title, doc.Author, doc.Candidate.ID, book.Narrator) {
				d.addGraded(book, checks[e.SourceURL], now)
			}
		}
		// Pin the user's private copies without disturbing catalog order within each group.
		slices.SortStableFunc(d.Graded, func(a, b gradedBook) int {
			if (a.PrivateCourseID > 0) == (b.PrivateCourseID > 0) {
				if a.Source != b.Source {
					return strings.Compare(a.Source, b.Source)
				}
				if a.Source == "Storybooks Canada" {
					if a.Level != b.Level {
						return strings.Compare(a.Level, b.Level)
					}
					return strings.Compare(a.Title, b.Title)
				}
				return 0
			}
			if a.PrivateCourseID > 0 {
				return -1
			}
			return 1
		})
	}
	// Preserve the CLI's ordering within every group, including tied scores.
	for _, group := range []struct {
		state string
		rows  []ranking.Row
	}{
		{"ranked", report.Ranked}, {"blocked", report.Blocked}, {"incomplete", report.Incomplete},
	} {
		if d.Source != "" || (d.State != "" && d.State != group.state) {
			continue
		}
		g := discoveryGroup{State: group.state}
		for _, r := range group.rows {
			if d.Band != "" && r.Band != d.Band {
				continue
			}
			item := discoveryRow{Row: r}
			if work := meta[r.Book.ID].Work; work != nil {
				item.Author = strings.Join(work.Authors, ", ")
			}
			if audio := meta[r.Audio.ID].Recording; audio != nil {
				item.Narrators = strings.Join(audio.Narrators, ", ")
				item.Chapters = len(audio.Chapters)
			}
			if !matches(r.ID, r.Book.Title, r.Audio.Title, item.Author, item.Narrators) {
				continue
			}
			for _, c := range r.Components {
				if c.Name == "audio_popularity" && c.Observation != nil {
					item.Views = c.Observation.Value
				}
			}
			g.Rows = append(g.Rows, item)
		}
		if len(g.Rows) > 0 {
			d.Groups = append(d.Groups, g)
		}
	}
	if d.Source == "" && (d.State == "" || d.State == "unmatched") && d.Band == "" {
		for _, src := range report.Unmatched {
			author := ""
			if w := meta[src.ID].Work; w != nil {
				author = strings.Join(w.Authors, ", ")
			}
			var narrators string
			if a := meta[src.ID].Recording; a != nil {
				narrators = strings.Join(a.Narrators, ", ")
			}
			if matches(src.Title, src.ID, author, narrators) {
				d.Sources = append(d.Sources, src)
			}
		}
	}
	return http.StatusOK
}

var discoveryLabels = map[string]string{
	"ranked": "已评分", "blocked": "待核实", "incomplete": "缺少数据", "unmatched": "尚未配对",
	"priority_review": "优先审核", "shortlist": "候选", "hold": "暂留", "skip": "跳过",
	"chart": "榜单日均", "opds": "目录下载量",
	"clear": "未发现重复", "possible": "可能重复", "duplicate": "已收录", "unknown": "尚未核查", "": "尚未核查",
	"low": "匹配度低", "medium": "匹配度中", "high": "匹配度高",
	"book_popularity": "原著热度", "audio_popularity": "录音热度", "lingq_gap": "LingQ 缺口",
	"learner_suitability": "学习难度", "quality": "文本与音频质量",
	"gutenberg_reference": "引用原著版本", "no_gutenberg_reference": "缺少原著链接", "title_match": "书名一致",
	"title_mismatch": "书名不同", "authors_match": "作者一致", "authors_mismatch": "作者不同", "authors_unknown": "作者未确认",
	"language_match": "语言一致", "language_mismatch": "语言不同", "language_unknown": "语言未确认",
	"leading_article_omitted": "书名省略冠词", "multiple_editions": "多个版本", "translation": "翻译版本",
	"abridgment_or_adaptation": "节选或改编", "edition_notes": "版本说明不同", "collection": "合集",
	"unverified_metadata": "书目信息待核实", "duplicate_provider_id": "重复来源编号", "conflicting_reference": "来源编号冲突",
	"incomplete_sections": "章节不完整", "missing_title": "缺少标题", "archive_conflicting_ids": "录音来源冲突",
	"archive_missing_id": "缺少档案编号", "archive_not_found": "未找到档案", "archive_no_data": "暂无浏览数据",
	"archive_partial_data": "浏览数据不全", "unverified_title_or_author": "书名或作者待核实",
	"new": "新增", "changed": "有变化", "reviewed": "已有审核记录",
}

var jobLabels = map[string]string{
	"snapshot": "课程快照", "points": "积分同步", "monthly": "收益月报", "discovery": "内容发现", "audio": "录音匹配", "ranking": "资源评分", "weekly": "发现周报",
}

func discoveryText(k string) string {
	if name, ok := discoveryLabels[k]; ok {
		return name
	}
	if name, ok := jobLabels[k]; ok {
		return name
	}
	return k
}
