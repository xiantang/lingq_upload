# How discovery scores work

Use `discover pair` to prepare a private proposal and `discover rank` to compare
it with other reviewed proposals. A score prioritizes further review. It
cannot authorize publication, predict points or establish copyright.

## Review one pair

Use IDs from [the match report](matching.md). These examples assume the
edition and recording are present. Choose a new private file for each draft.

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/discover pair -db "$db" -edition gutenberg:11 -recording librivox:200 > .lingq/alice.json
```

Edit the [candidate metadata](candidate.md) in that file. Record the
territories, asset fingerprints and evidence, platform policy, manual
catalog check, CEFR range and quality scores. Leave the pair ID, source
IDs, work, edition and recording unchanged. Each pair needs its own
review. A fresh draft starts private and inherits no permission from
either provider. To include more reviews, repeat `-review` with a separate
file for each pair.

```sh
go run ./cmd/review assess -file .lingq/alice.json
go run ./cmd/discover rank -db "$db" -review .lingq/alice.json > .lingq/reviewed.json
```

The command reads one snapshot of the current catalog. Supplied reviews
apply only to this run. Stale source descriptions, duplicate reviews and
unknown pairs stop the report. Counts come from the database even if the
draft contains older observations. Resolve ambiguous matches in the source
metadata before ranking. A score never replaces the [file and human
approval checks](approvals.md).

## Read the report

`distinct_works` counts unique Gutenberg work IDs across refreshes.
Different Gutenberg IDs may describe editions of the same literary work.
`eligible_works` counts work IDs with a score, while `eligible_pairs`
counts the individual scored recordings. The `ranked` array groups scores
by cohort, then sorts by descending score and ascending pair ID within
each cohort. `blocked` holds pairs with unresolved rights, catalog,
recording or matching issues. `incomplete` holds other pairs missing
measurements. `unmatched` lists sources without a proposed counterpart.

Reports are deterministic for the same database snapshot, reviews and
Singapore evaluation day. Keep dated exports private. The offline
`go test -tags=e2e ./cmd/discover -run TestDiscoverCLI` exercise imports
100 synthetic works, replays observations, refreshes one work and checks
the results before and after a synthetic review.

## Read a result

- `blocked` lists [rights and policy checks](eligibility.md) that failed,
  along with any unresolved or confirmed catalog matches. Rights are mandatory
  and carry no weight.
- `missing` lists components for which a valid value could not be established.
  Zero views or downloads count as a measurement. An absent count stays
  unknown. A blocked proposal may also have missing data.
- Each component shows its weight and normalized value. Popularity components
  include the observation used, with source, metric, date and available
  measurement window. Review the observation dates before acting on a score.
- A blocked or incomplete proposal has a null score and no band. The
  calculation keeps all five weights fixed.

For the LingQ catalog check, record a manual search in the proposal's
`candidate.catalog`. Document who searched, what they searched for, when, and
the findings. Only a `clear` status with **no matches**, a nonblank reviewer,
query and notes, and a valid check date can earn the gap component. An
unavailable search leaves the gap unknown. Status `possible`, `duplicate`
or any recorded match blocks ranking. Dates are evaluated against the
Singapore calendar day and future observations cannot earn points.

## Normalize the signals

| Component | Weight | Rule |
| --- | ---: | --- |
| Book popularity | 30% | For a 1-, 7- or 30-day Gutenberg chart use downloads divided by days, capped at 1,000 per day. For the separate OPDS cohort use the feed count capped at 100,000. |
| Audio popularity | 20% | Use the recording's Internet Archive `views` for 30 days, capped at 10,000. |
| LingQ gap | 25% | Award 100 for a documented, clear comparison. |
| Learner suitability | 15% | Average all levels in the inclusive CEFR range. A1 earns 80, A2 and B1 earn 100 each, B2 earns 75, C1 earns 50 and C2 earns 25. |
| Quality | 10% | Take the mean of the separate text and audio ratings. Both must be present and between 0 and 100. |

For both popularity signals compute `100 × log(1 + count) / log(1 + cap)`
and clamp to 100. The logarithm reduces the influence of very large counts.
Caps and CEFR points are initial choices for this project. They stay fixed
when other titles enter or leave the list.

Compare scores **within each cohort**. The `chart` cohort uses daily averages.
Shorter windows can be more volatile. The `opds` cohort has an unspecified
measurement window, so a daily rate cannot be computed. Each pair needs a
Gutenberg ID and an Archive item ID. Use a single selected Gutenberg download
observation and a single Archive 30-day view observation. Ambiguous inputs
leave the affected signal missing. Weekly and lifetime audio views are
excluded, even if the 30-day count is missing.

Round each component to a whole percentage, multiply by its weight, sum,
divide by 100 and round once more. Half points round up. For example,
270 downloads over 30 days and 99 monthly views normalize to 33 and 50.
With a clear search, A2–B1 suitability and quality ratings of 94 and 91,
the five values are 33, 50, 100, 100 and 93. Their weighted sum is 69.2,
so the score is 69 and the band is `hold`.

| Score | Band |
| ---: | --- |
| 85–100 | `priority_review` |
| 70–84 | `shortlist` |
| 50–69 | `hold` |
| 0–49 | `skip` |

Run `go test -race ./internal/ranking` to check scoring against synthetic inputs.
