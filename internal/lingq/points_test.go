package lingq

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lingq_upload/internal/storage"
)

func TestHundredths(t *testing.T) {
	for input, want := range map[json.Number]int64{
		"0": 0, "-0.01": -1, "12": 1200, "12.3": 1230, "123.45": 12345,
		"92233720368547758.07": math.MaxInt64, "-92233720368547758.08": math.MinInt64,
	} {
		if got, err := hundredths(input); err != nil || got != want {
			t.Errorf("hundredths(%q) = %d, %v, want %d", input, got, err, want)
		}
	}
	for _, input := range []json.Number{"", "1e2", "0.003", "NaN", "92233720368547758.08", "-92233720368547758.09"} {
		if _, err := hundredths(input); err == nil {
			t.Errorf("accepted invalid amount %q", input)
		}
	}
}

const ledgerPath = "/v2/transactions/"

func TestPointsPaginationAndReconciliation(t *testing.T) {
	ctx := context.Background()
	base := catalogServer(t, map[string]string{
		profile: `{"id":42,"balance":"10.49"}`,
		ledgerPath + "1": `{"count":2,"next":"https://example.invalid","results":[
			{"pk":78,"type":"CH","amount":-0.01,"date":"2026-02-01T00:00:00+08:00"}]}`,
		ledgerPath + "2": `{"count":2,"next":null,"results":[
			{"pk":77,"type":"RW","amount":"10.5","date":"2026-01-31T23:59:59.123456","description":"private"}]}`,
	})
	client, err := newClient(base, "Token fake-key")
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "points.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"first", "again"} {
		b, err := client.points(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if b.AccountID != 42 || b.ExpectedBalanceHundredths == nil || *b.ExpectedBalanceHundredths != 1049 || len(b.Transactions) != 2 {
			t.Fatalf("incomplete ledger: %+v", b)
		}
		if b.Transactions[0].ID != 78 || b.Transactions[0].AmountHundredths != -1 || b.Transactions[1].ID != 77 || b.Transactions[1].Kind != "RW" {
			t.Fatalf("incorrect transactions: %+v", b.Transactions)
		}
		b.Status, b.RunID, b.ObservedAt = "complete", run, time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)
		if err := db.Import(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	report, err := db.Revenue(ctx, 42)
	if err != nil || !report.Reconciled || report.Total.Closing != 1049 || report.Total.Transactions != 2 ||
		len(report.Months) != 2 || report.Months[0].Rewards != 1050 || report.Months[1].Charges != -1 {
		t.Fatalf("unexpected reconciliation after repeat import: %+v %v", report, err)
	}
}

func TestRejectInvalidPoints(t *testing.T) {
	ctx := context.Background()
	if _, err := FetchPoints(ctx, ""); err == nil {
		t.Fatal("accepted missing key")
	}
	for name, tc := range map[string]struct{ path, body string }{
		"unauthorized":    {profile, "interrupt"},
		"no ID":           {profile, `{"balance":"0.00"}`},
		"no balance":      {profile, `{"id":42}`},
		"extra precision": {profile, `{"id":42,"balance":"1.333"}`},
		"interrupted":     {ledgerPath + "2", "interrupt"},
		"changed count":   {ledgerPath + "2", `{"count":1,"results":[]}`},
		"omitted count":   {ledgerPath + "2", `{"results":[]}`},
		"repeated ID":     {ledgerPath + "2", `{"count":2,"results":[{"pk":10,"type":"RW","amount":3,"date":"2026-01-01T00:00:00"}]}`},
		"missing ID":      {ledgerPath + "2", `{"count":2,"results":[{"type":"RW","amount":3,"date":"2026-01-01T00:00:00"}]}`},
		"missing kind":    {ledgerPath + "2", `{"count":2,"results":[{"pk":11,"amount":3,"date":"2026-01-01T00:00:00"}]}`},
		"missing page":    {ledgerPath + "2", `{"count":2,"results":[]}`},
		"missing amount":  {ledgerPath + "2", `{"count":2,"results":[{"pk":11,"type":"RW","date":"2026-01-01T00:00:00"}]}`},
		"bad date":        {ledgerPath + "2", `{"count":2,"results":[{"pk":11,"type":"RW","amount":3,"date":"fake-key"}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			pages := map[string]string{
				profile:          `{"id":42,"balance":0}`,
				ledgerPath + "1": `{"count":2,"next":"p2","results":[{"pk":10,"type":"RW","amount":"1.00","date":"2026-02-01T01:00:00Z"}]}`,
			}
			pages[tc.path] = tc.body
			c, err := newClient(catalogServer(t, pages), "fake-key")
			if err != nil {
				t.Fatal(err)
			}
			b, err := c.points(ctx)
			if err == nil || strings.Contains(err.Error(), "fake-key") || !reflect.DeepEqual(b, storage.Batch{}) {
				t.Fatalf("expected redacted error and no partial ledger: %+v %v", b, err)
			}
		})
	}
}
