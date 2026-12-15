package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
)

func TestRevenueObservationRequiresMatchingCompleteMonths(t *testing.T) {
	views, zero := int64(280), int64(0)
	month := storage.RevenuePeriod{Period: "2023-02", Rewards: 12345, Transactions: 1}
	sample := storage.RevenueWindow{Month: "2023-02", Views: &views, CoveredDays: 28, Days: 28}
	// The instant the month ends in Singapore.
	end := time.Date(2023, 2, 28, 16, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		change func(*revenueView, *storage.RevenueWindow, *time.Time)
	}{
		{"unreconciled", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.Reconciled = false }},
		{"ledger gap", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.MissingMonths = []string{"2023-01"} }},
		{"stale ledger", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.LedgerMonth = "2023-02" }},
		{"unknown ledger date", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.LedgerMonth = "" }},
		{"no rewards", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.Months[0].Rewards = 0 }},
		{"no ledger", func(v *revenueView, _ *storage.RevenueWindow, _ *time.Time) { v.Months[0].Transactions = 0 }},
		{"different month", func(_ *revenueView, w *storage.RevenueWindow, _ *time.Time) { w.Month = "2022-02" }},
		{"incomplete views", func(_ *revenueView, w *storage.RevenueWindow, _ *time.Time) { w.CoveredDays-- }},
		{"missing views", func(_ *revenueView, w *storage.RevenueWindow, _ *time.Time) { w.Views = nil }},
		{"zero views", func(_ *revenueView, w *storage.RevenueWindow, _ *time.Time) { w.Views = &zero }},
		{"in progress", func(_ *revenueView, _ *storage.RevenueWindow, now *time.Time) { *now = end.Add(-time.Second) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := revenueView{RevenueReport: storage.RevenueReport{
				Reconciled: true, LedgerMonth: "2023-03", Months: []storage.RevenuePeriod{month},
			}}
			w, now := sample, end
			tc.change(&v, &w, &now)
			v.prepare([]storage.RevenueWindow{w}, now)
			if row := v.Observations[0]; row.PerThousand != "" || row.Unavailable == "" {
				t.Fatalf("unsupported ratio: %+v", row)
			}
		})
	}
	v := revenueView{RevenueReport: storage.RevenueReport{
		Reconciled: true, LedgerMonth: "2023-03", Months: []storage.RevenuePeriod{month},
	}}
	v.prepare([]storage.RevenueWindow{sample}, end)
	if row := v.Observations[0]; row.PerThousand != "440.89" || row.Unavailable != "" {
		t.Fatalf("wrong ratio: %+v", row)
	}
}

func revenueHandler(t *testing.T, db *storage.Store) func(string, int) string {
	t.Helper()
	h := dashboard.New(db, Handler(db))
	return func(target string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s: status %d, cache %q", target, w.Code, w.Header().Get("Cache-Control"))
		}
		return w.Body.String()
	}
}

func TestRevenueDashboardRangeCashAndObservedRatio(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "revenue.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	// Include the previous month's closing snapshot so every February delta exists.
	start := time.Date(2023, 1, 31, 0, 0, 0, 0, time.UTC)
	for i := 0; i <= 28; i++ {
		day := start.AddDate(0, 0, i)
		views := int64(100 + i*10)
		err := db.Import(ctx, storage.Batch{
			AccountID: 1, RunID: day.Format(time.DateOnly), Status: "complete", ObservedAt: day,
			Courses: []storage.Course{{ID: 1, Title: "Confidential Title", Language: "en", Visibility: "shared"}},
			Lessons: []storage.Lesson{{ID: 2, CourseID: 1, Visibility: "shared", Views: &views}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	balance := int64(40095)
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "ledger", Status: "complete", ObservedAt: start.AddDate(0, 2, 0),
		ExpectedBalanceHundredths: &balance,
		Transactions: []storage.Transaction{
			{ID: 1, OccurredAt: "2023-01-01", Kind: "RW", AmountHundredths: 150},
			{ID: 2, OccurredAt: "2023-02-01", Kind: "RW", AmountHundredths: 12345},
			{ID: 3, OccurredAt: "2023-02-02", Kind: "MA", AmountHundredths: -400},
			{ID: 4, OccurredAt: "2023-02-03", Kind: "MA", AmountHundredths: -3000},
			{ID: 5, OccurredAt: "2023-03-01", Kind: "RW", AmountHundredths: 31000},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRevenueConfig(ctx, 1, []byte(`{
		"entries":[{"id":3,"kind":"renewal"},{"id":4,"kind":"cashout","currency":"SGD","gross":2200,"fees":100}],
		"expenses":[{"month":"2023-02","currency":"SGD","amount":955},{"month":"2023-02","currency":"EUR","amount":345}]
	}`)); err != nil {
		t.Fatal(err)
	}
	get := revenueHandler(t, db)
	const path = "http://localhost/revenue"
	body := get(path+"?from=2023-02&to=2023-02", 200)
	for _, expected := range []string{
		`aria-label="每月积分明细"`, `aria-label="到账与运营成本"`, `aria-label="账户每千次浏览奖励积分"`,
		`scope="row">2023-02`, `scope="col">续费积分`, `id="m2023-02"`, "余额已核对", "仅含所选月份",
		"奖励入账可能滞后", "观测值", ">440.89<", "28 / 28", ">123.45<", ">-4<", ">-30<",
		">1.23<", "SGD 21.00", "SGD 9.55", "EUR 3.45", ">90.95<", "2023-02 奖励积分 123.45",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q", expected)
		}
	}
	for _, absent := range []string{"2023-01", "2023-03", "EUR 0.00", "Confidential Title", "/courses/1"} {
		if strings.Contains(body, absent) {
			t.Errorf("unexpected %q", absent)
		}
	}
	for query, want := range map[string]int{
		"": 3, "?from=&to=": 3, "?from=2023-02": 2, "?to=2023-02": 2, "?from=2023-01&to=2023-03": 3,
	} {
		if got := strings.Count(get(path+query, 200), `href="#m2023-`); got != want {
			t.Errorf("query %q chart has %d months, want %d", query, got, want)
		}
	}
	if !strings.Contains(get(path+"?to=2022-12", 200), "所选期间没有积分流水") {
		t.Fatal("missing empty range state")
	}
	for _, invalid := range []string{
		"from=2023-00", "from=2023-13", "to=2023-2", "from=0000-02", "from=2023-02-02",
		"to=bad", "from=2023-02&to=2023-01", "to=&to=2023-01", "account=2", "from=%xx",
	} {
		get(path+"?"+invalid, 400)
	}
	for _, url := range []string{"http://foreign.invalid/revenue", "http://foreign.invalid/api/revenue"} {
		if strings.Contains(get(url, 403), "SGD") {
			t.Fatal("financial records leaked to a foreign host")
		}
	}
}

func TestRevenueDashboardMissingLedgerMonth(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "missing.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Import(ctx, storage.Batch{
		AccountID: 1, RunID: "ledger", Status: "complete", ObservedAt: time.Unix(1700000000, 0),
		CatalogLanguage: "en",
		Transactions: []storage.Transaction{
			{ID: 1, OccurredAt: "2023-01-01", Kind: "RW", AmountHundredths: 100},
			{ID: 2, OccurredAt: "2023-03-01", Kind: "RW", AmountHundredths: 200},
		},
	}); err != nil {
		t.Fatal(err)
	}
	get := revenueHandler(t, db)
	const path = "http://localhost/revenue"
	missing := get(path+"?from=2023-02&to=2023-02", 200)
	if !strings.Contains(missing, "缺少 2023-02 流水") || strings.Contains(missing, `id="m2023-02"`) {
		t.Fatal("missing point month should not become a zero-reward month")
	}
	if err := db.SetRevenueConfig(ctx, 1, []byte(`{"expenses":[{"month":"2023-02","currency":"CAD","amount":500}]}`)); err != nil {
		t.Fatal(err)
	}
	onlyCost := get(path+"?from=2023-02&to=2023-02", 200)
	if !strings.Contains(onlyCost, "CAD 5.00") || !strings.Contains(onlyCost, "尚无到账凭证") || strings.Contains(onlyCost, "CAD 0.00") {
		t.Fatal("expense-only month misrepresented")
	}
}
