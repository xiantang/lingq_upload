package lingq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/storage"
)

// FetchPoints reads the signed point ledger without importing descriptions or personal details.
func FetchPoints(ctx context.Context, token string) (storage.Batch, error) {
	c, err := newClient("https://www.lingq.com/api", token)
	if err != nil {
		return storage.Batch{}, err
	}
	return c.points(ctx)
}

var decimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]{1,2})?$`)

func hundredths(value json.Number) (int64, error) {
	s := value.String()
	if !decimal.MatchString(s) {
		return 0, errors.New("invalid point precision")
	}
	units, fraction, _ := strings.Cut(s, ".")
	n, err := strconv.ParseInt(units+(fraction + "00")[:2], 10, 64)
	if err != nil {
		return 0, errors.New("point amount out of range")
	}
	return n, nil
}

func (c client) points(ctx context.Context) (storage.Batch, error) {
	var profile struct {
		ID      int64
		Balance json.Number
	}
	var empty storage.Batch
	if err := c.get(ctx, "/v2/profiles/me/", &profile); err != nil {
		return empty, err
	}
	if profile.ID <= 0 {
		return empty, errors.New("missing profile ID")
	}
	balance, err := hundredths(profile.Balance)
	if err != nil {
		return empty, fmt.Errorf("profile balance: %w", err)
	}
	b := storage.Batch{AccountID: profile.ID, ExpectedBalanceHundredths: &balance}
	seen := make(map[int64]bool)
	total := -1
	for page := 1; ; page++ {
		var data struct {
			Count   *int
			Next    string
			Results []struct {
				PK         int64
				Type, Date string
				Amount     json.Number
			}
		}
		if err := c.get(ctx, fmt.Sprintf("/v2/transactions/?page=%d&page_size=100", page), &data); err != nil {
			return empty, fmt.Errorf("transactions page %d: %w", page, err)
		}
		if data.Count == nil || data.Results == nil || (page > 1 && total != *data.Count) {
			return empty, errors.New("inconsistent transaction count")
		}
		total = *data.Count
		for _, r := range data.Results {
			if r.PK <= 0 || seen[r.PK] || r.Type == "" {
				return empty, errors.New("missing or duplicate transaction fields")
			}
			if _, err := time.Parse(time.RFC3339Nano, r.Date); err != nil {
				if _, err := time.Parse("2006-01-02T15:04:05", r.Date); err != nil {
					return empty, errors.New("invalid transaction date")
				}
			}
			amount, err := hundredths(r.Amount)
			if err != nil {
				return empty, err
			}
			seen[r.PK] = true
			b.Transactions = append(b.Transactions, storage.Transaction{ID: r.PK, OccurredAt: r.Date, Kind: r.Type, AmountHundredths: amount})
		}
		if len(seen) == total && data.Next == "" {
			return b, nil
		}
		if data.Next == "" || len(data.Results) == 0 || len(seen) >= total {
			return empty, errors.New("incomplete transaction pagination")
		}
	}
}
