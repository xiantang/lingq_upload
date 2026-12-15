package web

import (
	"context"
	"math/big"
	"net/http"
	"net/url"
	"time"

	"lingq_upload/internal/storage"
)

type revenueView struct {
	storage.RevenueReport
	From, To           string
	Peak               int64
	Earliest           string
	Latest             storage.RevenuePeriod
	Receipts, Expenses []storage.CashTotals
	Observations       []revenueObservation
}

type revenueObservation struct {
	storage.RevenuePeriod
	storage.RevenueWindow
	PerThousand, Unavailable string
}

func revenueRange(raw string) (from, to string, ok bool) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return "", "", false
	}
	for key, values := range q {
		if (key != "from" && key != "to") || len(values) != 1 {
			return "", "", false
		}
		if s := values[0]; s != "" {
			if month, err := time.Parse("2006-01", s); err != nil || month.Year() == 0 {
				return "", "", false
			}
		}
	}
	from, to = q.Get("from"), q.Get("to")
	return from, to, to == "" || from <= to
}

func (p *page) loadRevenue(ctx context.Context, db *storage.Store, raw string) int {
	from, to, valid := revenueRange(raw)
	if !valid {
		return http.StatusBadRequest
	}
	report, windows, err := db.DashboardRevenue(ctx)
	if err != nil {
		return http.StatusInternalServerError
	}
	p.Heading = "积分与收益"
	p.Revenue = revenueView{RevenueReport: report.MonthRange(from, to), From: from, To: to}
	p.Revenue.prepare(windows, time.Now())
	return http.StatusOK
}

func (v *revenueView) prepare(windows []storage.RevenueWindow, now time.Time) {
	// An expense may be the only record for a currency. It is not evidence
	// of a zero-dollar transfer.
	for _, cash := range v.Total.Cash {
		if cash.Gross > 0 {
			v.Receipts = append(v.Receipts, cash)
		}
		if cash.Expenses > 0 {
			v.Expenses = append(v.Expenses, cash)
		}
	}
	byMonth := make(map[string]storage.RevenueWindow, len(windows))
	for _, w := range windows {
		byMonth[w.Month] = w
	}
	current := now.In(time.FixedZone("SGT", 8*3600)).Format("2006-01")
	for _, m := range newest(v.Months) {
		if m.Transactions > 0 {
			v.Earliest = m.Period
			if v.Latest.Period == "" {
				v.Latest = m
			}
		}
		v.Peak = max(v.Peak, m.Rewards)
		row := revenueObservation{RevenuePeriod: m, RevenueWindow: byMonth[m.Period]}
		row.compare(current, &v.RevenueReport)
		v.Observations = append(v.Observations, row)
	}
}

func (r *revenueObservation) compare(current string, ledger *storage.RevenueReport) {
	switch {
	case r.Transactions == 0:
		r.Unavailable = "缺少积分流水"
	case r.Period >= current:
		r.Unavailable = "月份尚未结束"
	case !ledger.Reconciled || len(ledger.MissingMonths) > 0:
		r.Unavailable = "账户流水待核对"
	case ledger.LedgerMonth == "" || r.Period >= ledger.LedgerMonth:
		r.Unavailable = "缺少月末后的积分同步"
	case r.Rewards <= 0:
		r.Unavailable = "没有正值奖励"
	case r.Month != r.Period || r.Days == 0 || r.CoveredDays != r.Days || r.Views == nil:
		r.Unavailable = "浏览记录不完整"
	case *r.Views <= 0:
		r.Unavailable = "无新增浏览"
	default:
		// Rewards are hundredths of a point. Multiply the ratio by 1000/100
		// without overflowing an int64 or rounding the inputs.
		rate := new(big.Rat).SetFrac64(r.Rewards, *r.Views)
		r.PerThousand = rate.Mul(rate, big.NewRat(10, 1)).FloatString(2)
		if r.PerThousand == "0.00" {
			r.PerThousand = "<0.01"
		}
	}
}
