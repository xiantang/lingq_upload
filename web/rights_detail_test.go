package web

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"Gutenberg public domain":                      "Gutenberg public domain",
		"see https://u:p@example.org/book?token=abc#x": "see example.org/book",
		"javascript://alert(1)":                        "[链接已隐藏]",
		"/Users/someone/private/licence.pdf":           "[本地路径]",
		`C:\scans\licence.pdf`:                         "[本地路径]",
		"file:///tmp/a.pdf ~/notes.txt ../x":           "[本地路径]",
		"api_key=SYNTH123 ok":                          "[凭据已隐藏]",
		"Authorization: Bearer SYNTHSECRET":            "[凭据已隐藏]",
		"Evidence: Token SYNTHSECRET":                  "[凭据已隐藏]",
		"APIKey = \"Token SYNTHSECRET\"":               "[凭据已隐藏]",
		"see https://example.org/token/SYNTHSECRET":    "[凭据已隐藏]",
		"Cookie: session=SYNTHSECRET":                  "[凭据已隐藏]",
		"Reference: /Users/Some User/Proof Sheet.pdf":  "[本地路径]",
		`path="C:\Some User\Proof Sheet.pdf"`:          "[本地路径]",
		"Proof (~/Some File.pdf)":                      "[本地路径]",
	} {
		if got := redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func syntheticRightsDetail() *storage.RightsDetail {
	cleared := storage.RightsAsset{
		Asset: "text", Source: "https://example.org/a?sig=SYNTHSECRET", Evidence: "/home/x/SYNTHPATH.pdf",
		Attribution: "Synthetic Author", Territories: []string{"SG", "US"}, Decision: "cleared",
		Reviewer: "Reviewer A", ReviewDate: "2026-12-01",
	}
	missing := storage.RightsAsset{Asset: "audio", Decision: "unverified",
		Evidence: "Authorization: Token SYNTHSECRET", Source: "Saved at /Users/Some User/SYNTHPATH.pdf",
		Missing: []string{"source", "evidence", "territories", "reviewer", "review_date", "decision"}}
	changed := storage.RightsAsset{Asset: "cover", Source: "Synthetic cover", Evidence: "Licence note",
		Territories: []string{"SG"}, Decision: "unverified", Reviewer: "Reviewer B", ReviewDate: "2026-11-01",
		Stale: true, Missing: []string{"stale"}}
	return &storage.RightsDetail{
		Course: storage.RightsCourse{ID: 3, Title: "Synthetic <Course>", Visibility: "private",
			Decision: "unverified", Assets: []storage.RightsAsset{cleared, missing, changed}},
		Sync:              storage.CatalogSync{ObservedAt: "2026-12-15T00:00:00Z", LastSyncStatus: "complete"},
		TerritoryMismatch: true,
		History: []storage.RightsEvent{
			{RightsAsset: changed, RecordedAt: "2026-12-10T01:00:00Z"},
			{RightsAsset: cleared},
		},
	}
}

func TestRightsDetailTemplate(t *testing.T) {
	p := page{Section: "/reviews/3", Heading: "版权审核 · Synthetic <Course>"}
	p.rightsDetailView = newRightsDetailView(syntheticRightsDetail())
	var out bytes.Buffer
	if err := pages.ExecuteTemplate(&out, "rights-detail", p); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"Synthetic &lt;Course&gt;", "example.org/a", "[本地路径]", "Synthetic Author", "SG、US",
		"缺少来源", "缺少审核日期", "素材已变动，需复核", "适用地区不一致", "迁移前导入", "此页只读", "review 命令审批",
		`href="/reviews"`, `href="/courses/3"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	for _, leak := range []string{"SYNTHSECRET", "SYNTHPATH", "/home/", "<form", "<button", `href="https://example`} {
		if strings.Contains(html, leak) {
			t.Errorf("page exposes %q", leak)
		}
	}
	if p.RightsGaps != 7 {
		t.Errorf("gaps = %d, want 7", p.RightsGaps)
	}
}

func TestRightsDetailRoute(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "detail.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "x", Status: "complete", ObservedAt: time.Unix(1700000000, 0),
		Courses: []storage.Course{{ID: 3, Language: "en", Title: "Demo", Visibility: "shared"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.ImportRights(ctx, []byte(`{"account_id":1,"courses":[{"id":3,"assets":[{
		"asset":"text","source":"https://example.org/x?token=SYNTHSECRET","evidence":"synthetic-evidence",
		"reviewer":"synthetic-reviewer","territories":["SG"],"decision":"unverified"
	}]}]}`)); err != nil {
		t.Fatal(err)
	}
	h := dashboard.New(db, Handler(db))
	for path, code := range map[string]int{
		"/reviews/3": 200, "/reviews/4": 404, "/reviews/03": 404, "/reviews/x": 404, "/reviews/3?a=1": 400,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		body := w.Body.String()
		if w.Code != code {
			t.Errorf("%s returned %d, want %d", path, w.Code, code)
		}
		if strings.Contains(body, "SYNTHSECRET") {
			t.Errorf("%s leaked a credential", path)
		}
		if code == 200 && (!strings.Contains(body, "synthetic-evidence") || !strings.Contains(body, "缺少")) {
			t.Errorf("%s did not show private evidence and gaps", path)
		}
	}
}
