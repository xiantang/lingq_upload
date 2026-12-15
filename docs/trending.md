# Course and lesson rankings

The dashboard and `GET /api/trending?days=7` use the latest complete English
catalog. A later partial or failed attempt does not replace it. If two complete
catalogs share a Singapore calendar day, the later observation wins. Check
`as_of` for freshness.

## Reading a window

- Omit `days` or use zero to inspect cumulative counters for currently shared
  lessons. These counts may predate sharing. This view is available immediately.
- A 1-, 7-, 30- or 90-day window ends on `as_of` and begins on `start`, both
  inclusive. Each day's increase requires its preceding observation. Seven
  days therefore require eight consecutive snapshots. Comparing to the prior
  seven days requires fifteen.
- Report coverage counts observed daily intervals. Row coverage adds checks
  for stable sharing, the same course, known counters and no counter reset.
  The first observation establishes a baseline. Missing intervals have no
  imputed views. A numeric zero indicates measured inactivity.
- A course includes the current shared lessons only. The membership must stay
  constant throughout a window for a complete course delta. A removed chapter
  can invalidate a course total even when all remaining lessons have coverage.
  Stable individual lessons still appear in [performance](performance.md).
- Rows with known views appear first in descending order. Ties use cumulative
  views and then ID. The separate lifetime field can still be known when a
  period is unavailable.

## Metrics

An active day has at least one additional view. Views per audio hour uses the
latest audio duration of the selected material, independent of listening time.
For a course every included lesson needs a positive known duration. Ratios
with a zero or missing denominator stay null, including percentage growth
from a zero baseline.

A complete period with zero views is `inactive`. Positive counts are
`rising`, `steady`, or `declining` against the preceding equal period.
When the previous period is missing, positive counts are `active`.
Incomplete current periods are `unavailable`. The cumulative view uses
`lifetime` for known counters.
