package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"time"
)

// RevenueReport summarizes the imported account ledger in chronological order.
type RevenueReport struct {
	LedgerMonth     string          `json:"-"` // Singapore month of the most recent ledger observation.
	Months          []RevenuePeriod `json:"months"`
	Years           []RevenuePeriod `json:"years"`
	Total           RevenuePeriod   `json:"total"`
	PointsPerUSD    int64           `json:"points_per_usd"`
	GoalPoints      int64           `json:"goal_points"`
	ExpectedClosing *int64          `json:"expected_closing"`
	Reconciled      bool            `json:"reconciled"`
	MissingMonths   []string        `json:"missing_months"`
}

// RevenuePeriod uses signed hundredths of a point, except for the USD estimate and cash.
type RevenuePeriod struct {
	Period            string       `json:"period"`
	Opening           int64        `json:"opening"`
	Rewards           int64        `json:"rewards"`
	Charges           int64        `json:"charges"`
	Refunds           int64        `json:"refunds"`
	Renewals          int64        `json:"renewals"`
	Redemptions       int64        `json:"redemptions"`
	Adjustments       int64        `json:"adjustments"`
	Closing           int64        `json:"closing"`
	Transactions      int          `json:"transactions"`
	Unclassified      int          `json:"unclassified"`
	EstimatedUSDCents int64        `json:"estimated_usd_cents"`
	Cash              []CashTotals `json:"cash"`
}

// CashTotals uses cents in one currency. Net is gross less payment fees.
type CashTotals struct {
	Currency string `json:"currency"`
	Gross    int64  `json:"gross"`
	Fees     int64  `json:"fees"`
	Net      int64  `json:"net"`
	Expenses int64  `json:"expenses"`
}

type revenueConfig struct {
	PointsPerUSD    int64            `json:"points_per_usd"`
	GoalPoints      int64            `json:"goal_points"`
	Opening         int64            `json:"opening"`
	ExpectedClosing *int64           `json:"expected_closing"`
	Entries         []classification `json:"entries"`
	Expenses        []expense        `json:"expenses"`
}

type classification struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Currency string `json:"currency"`
	Gross    *int64 `json:"gross"`
	Fees     *int64 `json:"fees"`
}

type expense struct {
	Month    string `json:"month"`
	Currency string `json:"currency"`
	Amount   int64  `json:"amount"`
}

var currencyCode = regexp.MustCompile("^[A-Z]{3}$")

// SetRevenueConfig validates and replaces one account's entire reconciliation
// document. Replaying the same file cannot duplicate costs or payments.
func (db *Store) SetRevenueConfig(ctx context.Context, accountID int64, data []byte) error {
	if accountID <= 0 || len(data) == 0 {
		return errors.New("revenue configuration requires an account ID and a JSON document")
	}
	if _, err := db.revenue(ctx, accountID, data); err != nil {
		return err
	}
	// Marshal a blob literal so no user input can become a shell command.
	_, err := db.run(ctx, fmt.Sprintf(`INSERT INTO revenue_settings(account_id,settings)
VALUES (%d,CAST(X'%x' AS TEXT))
ON CONFLICT(account_id) DO UPDATE SET settings=excluded.settings;`, accountID, data))
	return err
}

// Revenue reads an account's complete transaction imports. ID zero selects
// the same account as the dashboard's most recent complete English catalog.
func (db *Store) Revenue(ctx context.Context, accountID int64) (RevenueReport, error) {
	return db.revenue(ctx, accountID, nil)
}

func (db *Store) revenue(ctx context.Context, accountID int64, override []byte) (RevenueReport, error) {
	return db.readRevenue(ctx, accountID, override, nil)
}

// DashboardRevenue reads the ledger and monthly view samples for the same
// catalog account in a single SQLite snapshot.
func (db *Store) DashboardRevenue(ctx context.Context) (RevenueReport, []RevenueWindow, error) {
	var samples []windowDay
	report, err := db.readRevenue(ctx, 0, nil, &samples)
	if err != nil {
		return RevenueReport{}, nil, err
	}
	windows, err := revenueWindows(samples)
	return report, windows, err
}

func (db *Store) readRevenue(ctx context.Context, accountID int64, override []byte, samples *[]windowDay) (RevenueReport, error) {
	var report RevenueReport
	if accountID < 0 {
		return report, errors.New("invalid account ID")
	}
	sampleQuery := "NULL"
	if samples != nil {
		sampleQuery = "(" + revenueWindowQuery + ")"
	}
	sql := fmt.Sprintf(`WITH selected AS (
    SELECT CASE WHEN %d > 0 THEN %d ELSE (
        SELECT account_id FROM sync_runs JOIN run_languages USING (account_id, run_id)
        WHERE language = 'en' AND status = 'complete'
        ORDER BY observed_at DESC, run_id DESC, account_id DESC LIMIT 1
    ) END AS account_id
)
SELECT json_object(
    'samples', %s,
    'ledgerMonth', (SELECT substr(max(s.observation_day),1,7)
        FROM sync_runs s JOIN selected USING (account_id)
        WHERE s.status='complete' AND (s.expected_balance_hundredths IS NOT NULL OR EXISTS (
            SELECT 1 FROM point_transactions t WHERE t.account_id=s.account_id AND t.run_id=s.run_id
        ))),
    'settings', coalesce((SELECT settings FROM selected JOIN revenue_settings USING (account_id)), '{}'),
    'balance', (SELECT expected_balance_hundredths FROM selected JOIN sync_runs USING (account_id)
                WHERE status = 'complete' AND expected_balance_hundredths IS NOT NULL
                ORDER BY observed_at DESC, run_id DESC LIMIT 1),
    'rows', json_group_array(json_object('ID',transaction_id,'OccurredAt',occurred_at,
                                        'Kind',kind,'AmountHundredths',amount_hundredths))
)
FROM selected JOIN point_transactions USING (account_id)
              JOIN sync_runs USING (account_id,run_id)
WHERE status='complete';`, accountID, accountID, sampleQuery)
	raw, err := db.run(ctx, sql)
	if err != nil {
		return report, fmt.Errorf("read point ledger: %w", err)
	}
	var ledger struct {
		LedgerMonth string
		Settings    string
		Balance     *int64
		Rows        []Transaction
		Samples     []windowDay
	}
	if err = json.Unmarshal([]byte(raw), &ledger); err != nil {
		return report, errors.New("invalid point ledger")
	}
	report.LedgerMonth = ledger.LedgerMonth
	if samples != nil {
		*samples = ledger.Samples
	}
	if override == nil {
		override = []byte(ledger.Settings)
	}
	cfg := &revenueConfig{PointsPerUSD: 100, GoalPoints: 10000}
	decoder := json.NewDecoder(bytes.NewReader(override))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cfg) != nil || cfg == nil || decoder.Decode(new(any)) != io.EOF ||
		cfg.PointsPerUSD <= 0 || cfg.GoalPoints <= 0 {
		return report, errors.New("invalid revenue configuration")
	}
	if ledger.Balance != nil {
		cfg.ExpectedClosing = ledger.Balance
	}
	if err := report.build(ledger.Rows, *cfg); err != nil {
		return RevenueReport{}, err
	}
	return report, nil
}

func transactionMonth(date string) (string, error) {
	// Preserve the supplied calendar date for offset-less LingQ timestamps.
	if t, err := time.Parse(time.RFC3339Nano, date); err == nil {
		local := t.In(time.FixedZone("SGT", 8*3600))
		if local.Year() < 1 || local.Year() > 9999 {
			return "", errors.New("invalid transaction year")
		}
		return local.Format("2006-01"), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", time.DateOnly} {
		if t, err := time.Parse(layout, date); err == nil {
			return t.Format("2006-01"), nil
		}
	}
	return "", errors.New("invalid transaction timestamp")
}

func (p *RevenuePeriod) cash(currency string) *CashTotals {
	for i, c := range p.Cash {
		if c.Currency == currency {
			return &p.Cash[i]
		}
	}
	p.Cash = append(p.Cash, CashTotals{Currency: currency})
	return &p.Cash[len(p.Cash)-1]
}

// Count absolute inputs, ensuring every possible subtotal fits in int64.
func reserve(remaining *int64, amount int64) bool {
	if amount > *remaining || amount < -*remaining {
		return false
	}
	if amount < 0 {
		amount = -amount
	}
	*remaining -= amount
	return true
}

func (r *RevenueReport) build(rows []Transaction, cfg revenueConfig) error {
	r.PointsPerUSD, r.GoalPoints, r.ExpectedClosing = cfg.PointsPerUSD, cfg.GoalPoints, cfg.ExpectedClosing
	remainingPoints, remainingCash := int64(math.MaxInt64), int64(math.MaxInt64)
	if !reserve(&remainingPoints, cfg.Opening) {
		return errors.New("invalid opening balance")
	}
	entries := make(map[int64]classification)
	for _, c := range cfg.Entries {
		if _, ok := entries[c.ID]; ok {
			return errors.New("duplicate classification")
		}
		switch c.Kind {
		case "renewal", "adjustment":
			if c.Currency != "" || c.Gross != nil || c.Fees != nil {
				return errors.New("payment details require a cashout")
			}
		case "cashout":
			if !currencyCode.MatchString(c.Currency) || c.Gross == nil || c.Fees == nil ||
				*c.Gross <= 0 || *c.Fees < 0 || *c.Fees > *c.Gross || !reserve(&remainingCash, *c.Gross) {
				return errors.New("invalid cashout currency or amounts")
			}
		default:
			return errors.New("invalid transaction classification")
		}
		entries[c.ID] = c
	}
	months, years := map[string]*RevenuePeriod{}, map[string]*RevenuePeriod{}
	r.Total.Period = "total"
	periods := func(key string) []*RevenuePeriod {
		if months[key] == nil {
			months[key] = &RevenuePeriod{Period: key}
		}
		if years[key[:4]] == nil {
			years[key[:4]] = &RevenuePeriod{Period: key[:4]}
		}
		return []*RevenuePeriod{months[key], years[key[:4]], &r.Total}
	}
	for _, t := range rows {
		month, err := transactionMonth(t.OccurredAt)
		if err != nil {
			return err
		}
		a := t.AmountHundredths
		if !reserve(&remainingPoints, a) {
			return errors.New("point ledger overflow")
		}
		c, ok := entries[t.ID]
		if ok {
			if t.Kind != "MA" || (a >= 0 && c.Kind != "adjustment") {
				return errors.New("classification requires a matching balance adjustment")
			}
			delete(entries, t.ID)
		}
		for _, p := range periods(month) {
			p.record(t, c)
		}
	}
	if len(entries) > 0 {
		return errors.New("classification refers to an unknown transaction")
	}
	for _, e := range cfg.Expenses {
		if _, err := time.Parse("2006-01", e.Month); err != nil || !currencyCode.MatchString(e.Currency) ||
			e.Amount <= 0 || !reserve(&remainingCash, e.Amount) {
			return errors.New("invalid operating expense")
		}
		for _, p := range periods(e.Month) {
			p.cash(e.Currency).Expenses += e.Amount
		}
	}
	r.Months = finalizePeriods(months, cfg)
	r.Years = finalizePeriods(years, cfg)
	r.Total.finish(cfg.Opening, cfg.PointsPerUSD)
	r.MissingMonths = []string{}
	if len(r.Months) > 0 {
		start, _ := time.Parse("2006-01", r.Months[0].Period)
		end := r.Months[len(r.Months)-1].Period
		for m := start; ; m = m.AddDate(0, 1, 0) {
			key := m.Format("2006-01")
			if months[key] == nil || months[key].Transactions == 0 {
				r.MissingMonths = append(r.MissingMonths, key)
			}
			if key == end {
				break
			}
		}
	}
	r.Reconciled = len(rows) > 0 && r.Total.Unclassified == 0 && len(r.MissingMonths) == 0 &&
		cfg.ExpectedClosing != nil && r.Total.Closing == *cfg.ExpectedClosing
	return nil
}

func (p *RevenuePeriod) record(t Transaction, c classification) {
	a := t.AmountHundredths
	p.Transactions++
	p.Closing += a
	switch t.Kind {
	case "RW":
		p.Rewards += a
	case "CH":
		p.Charges += a
	case "RF":
		p.Refunds += a
	default:
		switch c.Kind {
		case "renewal":
			p.Renewals += a
		case "cashout":
			p.Redemptions += a
			cash := p.cash(c.Currency)
			cash.Gross += *c.Gross
			cash.Fees += *c.Fees
			cash.Net = cash.Gross - cash.Fees
		default:
			p.Adjustments += a
			if c.Kind == "" {
				p.Unclassified++
			}
		}
	}
}

func finalizePeriods(periods map[string]*RevenuePeriod, cfg revenueConfig) []RevenuePeriod {
	out := make([]RevenuePeriod, 0, len(periods))
	for _, p := range periods {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Period < out[j].Period })
	balance := cfg.Opening
	for i := range out {
		out[i].finish(balance, cfg.PointsPerUSD)
		balance = out[i].Closing
	}
	return out
}

func (p *RevenuePeriod) finish(opening, rate int64) {
	p.Opening = opening
	p.Closing += opening
	if p.Cash == nil {
		p.Cash = []CashTotals{}
	}
	sort.Slice(p.Cash, func(i, j int) bool { return p.Cash[i].Currency < p.Cash[j].Currency })
	// Divide once per period and round half cents away from zero.
	p.EstimatedUSDCents = p.Rewards / rate
	remainder := p.Rewards % rate
	threshold := rate/2 + rate%2
	if remainder >= threshold {
		p.EstimatedUSDCents++
	} else if remainder <= -threshold {
		p.EstimatedUSDCents--
	}
}

// MonthRange selects inclusive YYYY-MM bounds. Blank bounds are open. The
// reconciliation flag describes the whole ledger, even for a filtered slice.
func (r RevenueReport) MonthRange(from, to string) RevenueReport {
	if from == "" && to == "" {
		return r
	}
	inRange := func(month string) bool {
		return (from == "" || month >= from) && (to == "" || month <= to)
	}
	years := make(map[string]*RevenuePeriod)
	out := r
	out.Months, out.MissingMonths = []RevenuePeriod{}, []string{}
	out.Total = RevenuePeriod{Period: "total"}
	for _, missing := range r.MissingMonths {
		if inRange(missing) {
			out.MissingMonths = append(out.MissingMonths, missing)
		}
	}
	for _, m := range r.Months {
		if !inRange(m.Period) {
			continue
		}
		out.Months = append(out.Months, m)
		year := m.Period[:4]
		if years[year] == nil {
			years[year] = &RevenuePeriod{Period: year}
		}
		years[year].include(m)
		out.Total.include(m)
	}
	var opening int64
	if len(out.Months) > 0 {
		opening = out.Months[0].Opening
	}
	out.Years = finalizePeriods(years, revenueConfig{Opening: opening, PointsPerUSD: r.PointsPerUSD})
	out.Total.finish(opening, r.PointsPerUSD)
	return out
}

// include adds the month's deltas. finish applies the opening balance and
// rounds the estimate only once for each subtotal.
func (p *RevenuePeriod) include(m RevenuePeriod) {
	p.Closing += m.Closing - m.Opening
	p.Rewards += m.Rewards
	p.Charges += m.Charges
	p.Refunds += m.Refunds
	p.Renewals += m.Renewals
	p.Redemptions += m.Redemptions
	p.Adjustments += m.Adjustments
	p.Transactions += m.Transactions
	p.Unclassified += m.Unclassified
	for _, entry := range m.Cash {
		totals := p.cash(entry.Currency)
		totals.Gross += entry.Gross
		totals.Fees += entry.Fees
		totals.Net += entry.Net
		totals.Expenses += entry.Expenses
	}
}
