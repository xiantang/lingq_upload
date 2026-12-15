package storage

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestRevenueLedger(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	b.Transactions = []Transaction{
		{ID: 1, Kind: "RW", OccurredAt: "2025-12-31T15:59:59Z", AmountHundredths: 123450},
		{ID: 2, Kind: "RW", OccurredAt: "2025-12-31T16:00:00Z", AmountHundredths: 400},
		{ID: 3, Kind: "MA", OccurredAt: "2026-01-01", AmountHundredths: -7000},
		{ID: 4, Kind: "MA", OccurredAt: "2026-01-02", AmountHundredths: -20000},
		{ID: 5, Kind: "CH", OccurredAt: "2025-12-31T22:01:00.432", AmountHundredths: -1000},
		{ID: 6, Kind: "RF", OccurredAt: "2025-12-31T23:01:00", AmountHundredths: 500},
		{ID: 7, Kind: "MA", OccurredAt: "2025-12-31", AmountHundredths: -3000},
	}
	balance := int64(94350)
	b.ExpectedBalanceHundredths = &balance
	for _, id := range []string{"first", "second"} {
		b.RunID = id
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	// A failed later sync must not supply the closing balance.
	balance = 1
	b.Status, b.RunID = "failed", "bad"
	b.ObservedAt = b.ObservedAt.Add(time.Hour)
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	r, err := db.Revenue(ctx, 0)
	if err != nil || r.Reconciled || r.Total.Unclassified != 3 || r.Total.Adjustments != -30000 || r.Total.Transactions != 7 || r.Total.Closing != 93350 {
		t.Fatalf("unclassified ledger: %+v %v", r, err)
	}
	conf := []byte(`{"goal_points":75,"points_per_usd":100,"opening":1000,"expected_closing":0,
		"entries":[{"id":3,"kind":"renewal"},
		           {"id":4,"kind":"cashout","currency":"SGD","gross":320,"fees":11},
		           {"id":7,"kind":"cashout","currency":"EUR","gross":100,"fees":0}],
		"expenses":[{"month":"2026-01","currency":"SGD","amount":29},
		            {"month":"2026-01","currency":"EUR","amount":3}]}`)
	for i := 0; i < 2; i++ {
		if err := db.SetRevenueConfig(ctx, b.AccountID, conf); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := OpenReadOnly(ctx, db.path)
	if err != nil {
		t.Fatal(err)
	}
	r, err = reader.Revenue(ctx, 0)
	if err != nil || !r.Reconciled || len(r.Months) != 2 || len(r.Years) != 2 || r.GoalPoints != 75 {
		t.Fatalf("reconciled ledger: %+v %v", r, err)
	}
	dec, jan := r.Months[0], r.Months[1]
	if dec.Period != "2025-12" || dec.Charges != -1000 || dec.Refunds != 500 || dec.Closing != 120950 || dec.EstimatedUSDCents != 1235 ||
		jan.Opening != dec.Closing || jan.Rewards != 400 || jan.Renewals != -7000 || jan.Redemptions != -20000 || jan.Closing != 94350 ||
		r.Years[0].Period != "2025" || r.Years[1].Closing != r.Total.Closing {
		t.Fatalf("wrong breakdown: %+v", r)
	}
	if len(r.Total.Cash) != 2 || r.Total.Cash[0] != (CashTotals{"EUR", 100, 0, 100, 3}) || r.Total.Cash[1] != (CashTotals{"SGD", 320, 11, 309, 29}) {
		t.Fatalf("wrong currency totals: %+v", r.Total.Cash)
	}
	empty, err := db.Revenue(ctx, 2)
	if err != nil || empty.Reconciled || len(empty.Months) != 0 || empty.ExpectedClosing != nil || empty.Total.Transactions != 0 {
		t.Fatalf("unexpected other account: %+v %v", empty, err)
	}
}

func TestRevenueGapsAndRounding(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	if r, err := db.Revenue(ctx, 0); err != nil || len(r.Months) != 0 || r.Reconciled {
		t.Fatalf("empty: %+v %v", r, err)
	}
	b := sample()
	b.Transactions = []Transaction{
		{ID: 1, Kind: "RW", OccurredAt: "2026-03-01", AmountHundredths: -25},
		{ID: 2, Kind: "RW", OccurredAt: "2026-01-31", AmountHundredths: 24},
	}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRevenueConfig(ctx, 1, []byte(`{"expected_closing":-1,"points_per_usd":50}`)); err != nil {
		t.Fatal(err)
	}
	r, err := db.Revenue(ctx, 1)
	if err != nil || r.Reconciled || len(r.MissingMonths) != 1 || r.MissingMonths[0] != "2026-02" || r.Months[0].EstimatedUSDCents != 0 || r.Months[1].EstimatedUSDCents != -1 || r.Total.EstimatedUSDCents != 0 {
		t.Fatalf("gaps: %+v %v", r, err)
	}
	b.RunID = "fill"
	b.Transactions = []Transaction{{ID: 3, Kind: "RW", OccurredAt: "2026-02-28", AmountHundredths: 22}}
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if r, err = db.Revenue(ctx, 1); err != nil || r.Reconciled || len(r.MissingMonths) != 0 || r.Total.Closing != 21 {
		t.Fatalf("balance mismatch: %+v %v", r, err)
	}
}

func TestRejectRevenueErrors(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	b := sample()
	if err := db.Import(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRevenueConfig(ctx, 1, []byte(`{"entries":[{"id":30,"kind":"adjustment"}],"expected_closing":-12345}`)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"", "null", "{} {}", `{"points_per_usd":0}`, `{"foo":"bar"}`,
		`{"entries":[{"id":9,"kind":"renewal"}]}`,
		`{"entries":[{"id":30,"kind":"renewal"},{"id":30,"kind":"cashout"}]}`,
		`{"entries":[{"id":30,"kind":"cashout","currency":"USD","gross":1,"fees":2}]}`,
		`{"entries":[{"id":30,"kind":"cashout","currency":"USD","gross":2}]}`,
		`{"expenses":[{"month":"2026-01","currency":"US","amount":5}]}`,
	} {
		if err := db.SetRevenueConfig(ctx, 1, []byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if r, err := db.Revenue(ctx, 1); err != nil || !r.Reconciled {
		t.Fatalf("lost previous setup: %+v %v", r, err)
	}
	for _, row := range []Transaction{
		{OccurredAt: "bad-date"},
		{OccurredAt: "2026-01-01", AmountHundredths: math.MaxInt64},
	} {
		var r RevenueReport
		if err := r.build([]Transaction{row}, revenueConfig{Opening: 1, PointsPerUSD: 100}); err == nil {
			t.Fatal("invalid ledger accepted")
		}
	}
}
