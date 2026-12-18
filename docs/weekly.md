# Saturday discovery review

Open **发现周报** at `/discovery/weekly` on the private dashboard for the
rolling seven-day view. For a private JSON export, run the following from
the repository root using an initialized [discovery database](discovery-storage.md).

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/weekly -db "$db" -timezone Asia/Singapore > .lingq/weekly.json
```

Repeat `-review path/to/pair.json` for each [reviewed pair](ranking.md#review-one-pair).
Use the same review files as the dashboard and ranking command. The weekly
command reads SQLite and the supplied reviews locally. It makes no network
requests, grants no approval and never publishes. Keep the report private.

For scheduled Saturday exports, build `go build -o "$dir/weekly" ./cmd/weekly`
alongside `discover` and enable `DISCOVERY_WEEKLY=1` in the
[discovery scheduler](discovery-schedule.md). The Saturday slot is 07:30 in
the configured zone. The file is `reports/weekly-YYYY-MM-DD.json`.

## Review order

1. Check `stale` and `failed_jobs` first. The list shows recorded failures by completion time,
   newest first, with fixed job and error codes. Check `/jobs` for missed
   schedules and stale inputs. An empty report can mean missing observations.
2. Read `eligible` in ranking order within each popularity cohort. Each
   pair retains the current score, band, component values and measurement
   windows. Treat the score as guidance for further review.
3. Check `unresolved` for blocked and incomplete pairs, followed by unpaired
   sources. A null score means no total could be assigned. Inspect `blocked`
   for rights or matching conflicts and `missing` for unavailable signals.
   The `possible_duplicate` flag covers possible or confirmed duplicates and
   unresolved catalog matches. Missing coverage never proves a gap.
4. Review `graded` for new or changed English e-Reader and Storybooks Canada listings. Each
   row includes the title, author when known, catalog link and private review
   path. These titles stay separate from audiobook matching, scoring and
   freshness checks. A catalog listing grants no redistribution rights.
5. Follow `review_path` on the private dashboard to inspect the current
   record. For example, append `/discovery#pair-gutenberg:11-librivox:200`
   to the dashboard address. An old report's anchor can disappear after
   rematching. Source links are limited to recognized HTTPS catalog sites.

`latest_book` and `latest_audio` are the most recent Gutenberg and
LibriVox catalog retrieval times at cutoff. Refreshing a recording's
Internet Archive popularity leaves its LibriVox catalog time unchanged.
`latest_observation` is the newer of the two. A missing observation is null.
The report sets `stale` if either source is missing or over 36 hours old, or
if the last completed discovery, audio or ranking run for any stage failed.
A later success clears that stage's warning while its failures remain in the
weekly list. The report still shows available data when stale. A recent
observation alone cannot establish complete catalog coverage.

## How changes are selected

The default cutoff is the current instant. Pass a past RFC3339 value such as
`-until 2026-12-12T07:30:00+08:00` to select a particular cutoff. The
comparison starts seven calendar days earlier at the same local time
(default zone `Asia/Singapore`). The start is exclusive for job failures,
and the end is inclusive. Use adjacent cutoffs at the same local time for
continuous reporting. Delayed runs use their actual start time.

A single database read selects the latest available observation per candidate
at each cutoff. A saved chart enriched later contributes only the data
available at that time. Backfilled observations can affect a historical rerun.
The dashboard computes its rolling week at page load, so it can differ from
a saved Saturday snapshot.

- `new` marks a newly observed source or a new edition and recording pair.
- `changed` includes changed measurements, metadata or match evidence.
  Refreshing an identical record with new collection timestamps alone
  creates no new work. A source that loses its pairing reappears here.
- `reviewed` keeps an unchanged pair with a supplied review visible so
  reviewers can see duplicate findings, eligibility or expiry. External
  reviews have no historical snapshots. The report excludes an entire
  review if any catalog check, policy review, asset review or evidence
  decision is dated after the cutoff's Singapore calendar day. The
  `future_reviews` field counts these exclusions. Same-day changes cannot
  be separated because these dates have no time component. Preserve
  dated exports to compare decisions across weeks.

## Measure four actual review sessions

Open each saved report in a private viewer. Run the timer once for each
of four separate report dates. Replace the example filename with the
report being reviewed.

```sh
umask 077
go run ./cmd/weekly measure .lingq/weekly.json >> .lingq/review-times.csv
```

Press Enter immediately before reviewing and again when finished. Use
Ctrl+C to discard interrupted sessions. The timer records only the
report date and elapsed seconds. Keep one row per date. Once four
sessions have been completed, calculate the average and the number
within the 30-minute goal.

```sh
awk -F, '
  NF != 2 || seen[$1]++ || $2 !~ /^[0-9]+[.][0-9]$/ { bad = 1 }
  { total += $2; if ($2 <= 1800) within++ }
  END {
    if (bad || NR != 4) { print "Expected four distinct measured sessions"; exit 1 }
    printf "Mean %.1f minutes, %d of 4 within 30 minutes\n", total / 240, within
  }
' .lingq/review-times.csv
```

Runtime of the scheduled job cannot measure human review effort. Automated
tests use synthetic clocks and supply no real review-time measurements.
