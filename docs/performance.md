# Content performance

The report selects the same complete English catalog and lesson history as
[trending](trending.md). One report uses one window across every group.

- Lifetime (`days=0`) shows the latest known cumulative counters for currently
  shared lessons. These views may predate the current share status and can
  favor older courses.
- A 1-, 7-, 30- or 90-day report measures changes between daily snapshots
  ending on the latest Singapore observation day. Each lesson needs stable
  shared visibility and an uninterrupted, nondecreasing series of known
  counters throughout the window, including the baseline.
- Course and lesson counts include the current shared lessons and their
  distinct course IDs. A private lesson inside a shared course is excluded.
  A measured lesson still contributes when a sibling has incomplete history.
  Course rankings in Trending require complete coverage across the course,
  so they may omit a course whose stable lessons appear here.

The mean divides measured views by eligible lessons. Shares divide by the
total measured views in the report. Missing coverage leaves the metric
unknown. Measurable inactivity counts as zero, and percentages stay unknown
when the denominator is zero. Inspect both counts before comparing groups.
One course can dominate a small sample. Top-ten concentration sums the views
of up to ten courses, ranked by eligible views, and divides by the report
total. Courses with identical names retain separate IDs.

## Group definitions

- **Source** is a title-based estimate. The English-e-reader marker and the
  Luke's English Podcast, RealLife English and English Like A Native title
  prefixes are recognized. Other titles stay in Unknown. This classification
  cannot establish copyright or redistribution rights.
- **Difficulty** uses LingQ's original course level. Missing levels stay
  Unknown. No CEFR conversion is assumed.
- **Genre** uses recognized course tags, including life-story, mystery and
  adventure. An unrecognized topic, format or film adaptation flag alone
  gives Unknown. Multiple distinct recognized genres give Multiple. Each
  course counts once in each breakdown, including difficulty by genre.
- **Cohort** uses the remote course date. At the baseline, courses less than
  30 days old are New. Older courses are Existing. Later additions also fall
  under New, but their lessons need full coverage to contribute views. The
  lifetime report uses the latest snapshot date as its baseline. Missing,
  malformed and future dates give Unknown. A remote date cannot establish
  the first public release date.

These measures describe traffic only. No account rewards are assigned to
particular courses or sources.
