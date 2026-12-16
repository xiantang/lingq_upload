package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"lingq_upload/internal/storage"
)

// rightsDetailView is the read-only evidence page for one course at
// /reviews/{id}. Free text from the private register is redacted before it
// reaches the template: links are shown as plain host and path, never as
// anchors, and local paths and URL credentials are hidden.
type rightsDetailView struct {
	RightsCourse      storage.RightsCourse
	RightsSync        storage.CatalogSync
	RightsAssets      []rightsAssetRow
	RightsHistory     []rightsAssetRow
	RightsGaps        int
	TerritoryMismatch bool
}

type rightsAssetRow struct {
	Asset, Decision                  string
	Source, Evidence, Attribution    string
	Territories                      []string
	Reviewer, ReviewDate, RecordedAt string
	Stale                            bool
	Missing                          []string
}

var rightsAssetLabels = map[string]string{
	"text": "原文", "edition": "版本", "translation": "翻译", "audio": "音频", "cover": "封面",
}

var rightsGapLabels = map[string]string{
	"source": "缺少来源", "evidence": "缺少证据", "territories": "缺少适用地区",
	"reviewer": "缺少审核人", "review_date": "缺少审核日期", "decision": "尚未决定",
	"stale": "素材已变动，需复核", "restricted": "授权受限",
}

func (p *page) loadRightsDetail(ctx context.Context, db *storage.Store, rawID, rawQuery string) int {
	if rawQuery != "" {
		return http.StatusBadRequest
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != rawID {
		return http.StatusNotFound
	}
	detail, err := db.RightsDetail(ctx, id)
	if err != nil {
		return http.StatusInternalServerError
	}
	if detail == nil {
		return http.StatusNotFound
	}
	p.rightsDetailView = newRightsDetailView(detail)
	p.Heading = "版权审核 · " + strings.TrimSpace(orDefault(detail.Course.Title, "未命名课程"))
	p.Overview.ObservedAt = detail.Sync.ObservedAt
	p.Overview.LastSyncAt = detail.Sync.LastSyncAt
	p.Overview.LastStatus = detail.Sync.LastSyncStatus
	return http.StatusOK
}

func newRightsDetailView(d *storage.RightsDetail) rightsDetailView {
	v := rightsDetailView{RightsCourse: d.Course, RightsSync: d.Sync, TerritoryMismatch: d.TerritoryMismatch}
	v.RightsCourse.Assets = nil // rendered only through redacted rows
	for _, a := range d.Course.Assets {
		row := assetRow(a, "")
		v.RightsGaps += len(row.Missing)
		v.RightsAssets = append(v.RightsAssets, row)
	}
	for _, e := range d.History {
		v.RightsHistory = append(v.RightsHistory, assetRow(e.RightsAsset, e.RecordedAt))
	}
	return v
}

func assetRow(a storage.RightsAsset, recordedAt string) rightsAssetRow {
	row := rightsAssetRow{
		Asset: orDefault(rightsAssetLabels[a.Asset], "其他素材"), Decision: a.Decision,
		Source: redact(a.Source), Evidence: redact(a.Evidence), Attribution: redact(a.Attribution),
		Reviewer: redact(a.Reviewer), ReviewDate: redact(a.ReviewDate),
		RecordedAt: recordedAt, Stale: a.Stale,
	}
	for _, t := range a.Territories {
		row.Territories = append(row.Territories, redact(t))
	}
	for _, m := range a.Missing {
		row.Missing = append(row.Missing, orDefault(rightsGapLabels[m], "其他缺失项"))
	}
	return row
}

func orDefault(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

// Hide the whole field when a credential or a path could span whitespace.
// Treat these patterns as a display precaution only. Reviewers must still
// keep credentials out of the private register.
var (
	reviewCredential = regexp.MustCompile(`(?i)\b(bearer|token|authorization|cookie)\b[\s:=/]|\b((api[ _-]?)?key|(access[ _-]?|refresh[ _-]?)?token|secret|password|signature|sig|auth|authorization|cookie)["']?\s*[:=]`)
	reviewPath       = regexp.MustCompile(`(?i)(^|[\s:="'(<\[])(file:|~|\.{0,2}/|[a-z]:/)|\\`)
)

func redact(s string) string {
	fields := strings.Fields(s)
	for i, f := range fields {
		if strings.HasPrefix(strings.ToLower(f), "file:") {
			return "[本地路径]"
		}
		if strings.Contains(f, "://") {
			u, err := url.Parse(f)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return "[链接已隐藏]"
			}
			if reviewCredential.MatchString(u.Path) {
				return "[凭据已隐藏]"
			}
			fields[i] = u.Host + u.EscapedPath()
		} else if reviewPath.MatchString(f) {
			return "[本地路径]"
		}
	}
	note := strings.Join(fields, " ")
	if reviewCredential.MatchString(note) {
		return "[凭据已隐藏]"
	}
	return note
}
