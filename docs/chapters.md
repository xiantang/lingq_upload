# Chapter traffic

Use the last chapter's views divided by the first chapter's views as a proxy
for how traffic changes through a course. For example, 40 additional views
on the first chapter and 10 on the last give a ratio of 0.25. The counters
do not identify individual learners. Repeat visits and direct links can
affect the ratio, so it cannot establish completion or retention.

## Reading the report

Request `GET /api/chapters?days=7` for the latest week. Supported windows
are 1, 7, 30, and 90 days. Use `days=0` for lifetime views.

The report includes English courses with at least one currently shared
lesson. Chapter positions start at one and follow the lesson order returned
by the catalog across pages. Earlier snapshots without recorded positions
keep an unknown order. IDs only break ties for display.

The [trending](trending.md) window rules apply. A seven-day comparison
requires eight consecutive Singapore calendar days of complete observations,
including the baseline. Each chapter shows its own increase where measurable.
A measured zero means no additional views. A null indicates unavailable data.
The lifetime view compares the latest cumulative counters in the
current catalog order. Those counters can include visits before sharing or
earlier changes to the course.

## Warnings

Two warnings leave the ratio visible.

- `low_sample` means fewer than 20 views on the first chapter in the selected
  window. This threshold is a review heuristic.
- `above_one` means the last chapter had more views than the first. The
  report preserves the full ratio.

The following conditions suppress the ratio. Individual measured counters
remain available.

| Warning | Reason |
| --- | --- |
| `single_lesson` | Only one lesson is present. |
| `order_unknown` | A recorded position is missing or duplicated. |
| `order_changed` | A lesson changed position during the window, even temporarily. |
| `missing_chapters` | Positions have gaps or course membership changed. |
| `not_shared` | A lesson was private or had unknown sharing status during the window. |
| `incomplete_window` | A day or counter is missing, or a counter decreased. |
| `zero_first` | The first chapter has zero measured views. |
