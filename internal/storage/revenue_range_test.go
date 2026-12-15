package storage

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestDashboardRevenueNoRows(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	r, w, err := db.DashboardRevenue(ctx)
	if err != nil || len(w) != 0 || len(r.Months) != 0 || r.Reconciled || r.Total.Transactions != 0 {
		t.Fatalf("empty database: %+v %+v %v", r, w, err)
	}

	// A catalog without transactions still supplies view coverage.
	addWindowDay(t, db, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), windowLesson(1, 7, "shared"))
	r, w, err = db.DashboardRevenue(ctx)
	if err != nil || len(w) != 1 || len(r.Months) != 0 || r.Reconciled || r.Total.Transactions != 0 {
		t.Fatalf("empty ledger: %+v %+v %v", r, w, err)
	}
	checkWindow(t, w[0], "2026-02", -1, 0, 28)
}

func TestDashboardRevenueMatchedAccount(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	start := time.Date(2026, 1, 31, 8, 0, 0, 0, time.UTC)
	for i := 0; i <= 28; i++ {
		b := sample()
		b.AccountID = 2
		b.ObservedAt = start.AddDate(0, 0, i)
		b.RunID = b.ObservedAt.Format(time.DateOnly)
		b.Lessons = []Lesson{windowLesson(1, int64(100+3*i), "shared")}
		b.Transactions = nil
		if i == 28 {
			b.Transactions = []Transaction{{ID: 30, Kind: "RW", OccurredAt: "2026-02-28", AmountHundredths: 720}}
		}
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetRevenueConfig(ctx, 2, []byte(`{"opening":10,"expected_closing":730,"points_per_usd":80}`)); err != nil {
		t.Fatal(err)
	}

	// Reuse identifiers on another account, including a later sample on the same day.
	other := sample()
	other.RunID = "2026-02-14"
	other.ObservedAt = start.AddDate(0, 0, 14).Add(time.Hour)
	other.Lessons = []Lesson{windowLesson(1, 9999, "shared")}
	if err := db.Import(ctx, other); err != nil {
		t.Fatal(err)
	}
	other.RunID, other.Status = "failed-en", "failed"
	other.ObservedAt = start.AddDate(0, 0, 29)
	if err := db.Import(ctx, other); err != nil {
		t.Fatal(err)
	}
	other.RunID, other.Status = "complete-fr", "complete"
	other.ObservedAt = start.AddDate(0, 0, 30)
	other.CatalogLanguage, other.Courses, other.Lessons = "fr", nil, nil
	if err := db.Import(ctx, other); err != nil {
		t.Fatal(err)
	}

	r, w, err := db.DashboardRevenue(ctx)
	if err != nil || len(w) != 2 || len(r.Months) != 1 || !r.Reconciled ||
		r.Total.Transactions != 1 || r.Total.Rewards != 720 || r.Total.EstimatedUSDCents != 9 ||
		r.Total.Closing != 730 || r.Months[0].Period != "2026-02" {
		t.Fatalf("selected account: %+v %+v %v", r, w, err)
	}
	checkWindow(t, w[0], "2026-01", -1, 0, 31)
	checkWindow(t, w[1], r.Months[0].Period, 84, 28, 28)
}

func TestMonthRangeYearRollover(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Transactions = []Transaction{
		{ID: 1, Kind: "RW", OccurredAt: "2025-11-01", AmountHundredths: 1000},
		{ID: 2, Kind: "RW", OccurredAt: "2025-12-31T15:59:59Z", AmountHundredths: 50},
		{ID: 3, Kind: "RW", OccurredAt: "2025-12-31T16:00:00Z", AmountHundredths: 50},
		{ID: 4, Kind: "MA", OccurredAt: "2026-01-02", AmountHundredths: -200},
		{ID: 5, Kind: "MA", OccurredAt: "2026-01-03", AmountHundredths: -500},
		{ID: 6, Kind: "RW", OccurredAt: "2026-02-01", AmountHundredths: 50},
		{ID: 7, Kind: "RW", OccurredAt: "2026-03-01", AmountHundredths: 100},
	}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRevenueConfig(ctx, b.AccountID, []byte(`{
		"expected_closing":550,
		"entries":[{"id":4,"kind":"renewal"},
			{"id":5,"kind":"cashout","currency":"USD","gross":12,"fees":2}],
		"expenses":[{"month":"2025-12","currency":"USD","amount":4},
			{"month":"2026-02","currency":"USD","amount":3},
			{"month":"2026-03","currency":"EUR","amount":9}]
	}`)); err != nil {
		t.Fatal(err)
	}
	r, err := db.Revenue(ctx, b.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	got := r.MonthRange("2025-12", "2026-02")
	if !got.Reconciled || len(got.Months) != 3 || got.Months[0].Period != "2025-12" ||
		got.Months[2].Period != "2026-02" || got.Months[1].Closing != 400 {
		t.Fatalf("inclusive range: %+v", got)
	}
	// Each month rounds to one cent. Round the year and range independently.
	wantYears := []RevenuePeriod{
		{Period: "2025", Opening: 1000, Closing: 1050, Rewards: 50, Transactions: 1,
			EstimatedUSDCents: 1, Cash: []CashTotals{{Currency: "USD", Expenses: 4}}},
		{Period: "2026", Opening: 1050, Closing: 450, Rewards: 100, Transactions: 4,
			Renewals: -200, Redemptions: -500, EstimatedUSDCents: 1,
			Cash: []CashTotals{{Currency: "USD", Gross: 12, Fees: 2, Net: 10, Expenses: 3}}},
	}
	wantTotal := RevenuePeriod{Period: "total", Opening: 1000, Closing: 450, Rewards: 150,
		Transactions: 5, Renewals: -200, Redemptions: -500, EstimatedUSDCents: 2,
		Cash: []CashTotals{{Currency: "USD", Gross: 12, Fees: 2, Net: 10, Expenses: 7}}}
	if !reflect.DeepEqual(got.Years, wantYears) || !reflect.DeepEqual(got.Total, wantTotal) {
		t.Fatalf("filtered subtotals: %+v %+v", got.Years, got.Total)
	}
	// Two half-cent rewards across New Year round to one cent together.
	if total := r.MonthRange("2025-12", "2026-01").Total; total.EstimatedUSDCents != 1 {
		t.Fatalf("cross-year estimate: %+v", total)
	}
}

func TestMonthRangeMissingMonths(t *testing.T) {
	var r RevenueReport
	rows := []Transaction{
		{ID: 1, Kind: "RW", OccurredAt: "2025-11-01", AmountHundredths: 100},
		{ID: 2, Kind: "RW", OccurredAt: "2026-02-01", AmountHundredths: 200},
	}
	if err := r.build(rows, revenueConfig{PointsPerUSD: 100}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from, to, missing string
		count             int
		rewards           int64
	}{
		{"", "2025-12", "2025-12", 1, 100},
		{"2026-01", "", "2026-01", 1, 200},
		{"2026-01", "2026-01", "2026-01", 0, 0},
	} {
		got := r.MonthRange(tc.from, tc.to)
		if len(got.Months) != tc.count || len(got.Years) != tc.count ||
			got.Total.Transactions != tc.count || got.Total.Rewards != tc.rewards ||
			!reflect.DeepEqual(got.MissingMonths, []string{tc.missing}) || got.Reconciled {
			t.Errorf("range %q to %q: %+v", tc.from, tc.to, got)
		}
	}
}
