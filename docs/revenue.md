# Reconcile monthly LingQ points

Use a private database and an authorized account. The ledger contains account
IDs and financial information. Keep the database, exports, payment records and
configuration outside version control. Use synthetic data in CI.

## Refresh and review

From the repository root, with `APIKey` already set in the environment, run

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/analytics points -db "$db"
go run ./cmd/analytics revenue -db "$db"
```

`points` requests the profile balance and all transaction pages. Repeated
transaction IDs with identical details count once. Conflicting details fail
the import. The report defaults to the account of the latest complete English
catalog. Supply `-account ID` explicitly when importing points without a catalog.
To identify manual adjustments, inspect the local ledger.

```sh
sqlite3 -readonly "$db" "SELECT account_id, transaction_id, occurred_at, amount_hundredths
  FROM point_transactions WHERE kind='MA' ORDER BY occurred_at;"
```

## Match receipts and renewals

Record classifications by transaction ID after checking the corresponding
receipt or renewal confirmation. A debit alone cannot establish a cash-out.
Use an owner-only file such as `.lingq/revenue.json`. This example uses
fictional transactions.

```json
{
  "points_per_usd": 100,
  "goal_points": 5000,
  "opening": 0,
  "entries": [
    {"id": 101, "kind": "renewal"},
    {"id": 102, "kind": "cashout", "currency": "SGD", "gross": 22800, "fees": 910},
    {"id": 103, "kind": "adjustment"}
  ],
  "expenses": [
    {"month": "2026-01", "currency": "USD", "amount": 450}
  ]
}
```

Apply the complete file using your account ID. Reapplying it replaces the
previous settings for that account, including its expense list. A rejected
configuration leaves the prior version intact.

```sh
account=1
go run ./cmd/analytics reconcile -db "$db" -account "$account" -file .lingq/revenue.json
go run ./cmd/analytics revenue -db "$db" -account "$account"
```

## Interpret the report

- `opening` is the starting balance **before** the first imported transaction.
  All ledger and balance fields use signed hundredths of a point. `goal_points`
  and `points_per_usd` use whole points. Defaults are 0 opening balance,
  10,000 points per month and 100 points per USD. Change these illustrative
  assumptions to match your plan.
- `RW` contributes to rewards, `CH` to charges and `RF` to refunds. Review
  `MA` adjustments manually. Only debits can be renewals or redemptions.
  Other unknown entries count toward the balance and flag the report.
- Date-only and offset-free timestamps retain the recorded calendar date.
  Timestamps with explicit offsets use Singapore time. A cash-out appears in
  the month of the corresponding point debit. Expenses use their supplied month.
- `estimated_usd_cents` converts total reward points **once per period**,
  rounding half cents away from zero. Cash and operating costs use integer
  cents with three-letter currency codes. For a cash-out supply gross and fees,
  including an explicit zero for no fee. Net receipts equal gross less fees.
  Expenses remain separate and currencies never combine.
- `reconciled` requires transactions, no unclassified entries, no gaps in
  monthly transaction coverage and an exact match to the last imported profile
  balance. If no profile balance is available, set `expected_closing` in the
  file in hundredths of a point. Missing months between the earliest and
  latest records need review. A month without activity may be legitimate.
  Reconciliation cannot detect offsetting omissions or establish completeness
  outside the available period.
- The account reward ledger does not attribute earnings to individual courses.
  Refresh the report after late awards arrive and after updating classifications.
