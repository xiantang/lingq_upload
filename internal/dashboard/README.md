# Local dashboard API

By default the HTTP server binds to 127.0.0.1. An optional [Tailscale listener](../../docs/launchd.md) checks the source address and numeric host before passing requests to the local handler. The handler accepts only localhost or
127.0.0.1 as the request host and GET or HEAD methods. It exposes private data
to local processes. Keep it off public networks and reverse proxies. Requests
read SQLite without contacting LingQ. No account token is required.

The dashboard selects the newest complete English catalog in the database,
including explicitly empty catalogs. Use separate databases for separate users.
A newer failed or partial sync can update the reported attempt status without
changing the displayed data. Sync times are UTC. Observation days use Singapore
time. A missing timestamp or counter is JSON null.

| GET endpoint | Response |
| --- | --- |
| `/api/trending?days=7` | [Course and lesson rankings](../../docs/trending.md), current and prior intervals and coverage |
| `/api/performance?days=7` | [Content breakdowns](../../docs/performance.md), eligible lesson counts and traffic concentration |
| `/api/chapters?days=7` | [Chapter views](../../docs/chapters.md), last-to-first ratios and warnings for each course with shared lessons |
| `/api/revenue` | [Private ledger summaries](../../docs/revenue.md) by month and year, expected closing balance, reconciling items and currency totals |
| `/api/overview` | `observed_at`, `observation_day`, `last_sync_at`, `last_sync_status`, `courses`, `shared_courses`, `private_courses`, `lessons`, `shared_lessons`, `views` |
| `/api/courses?q=&visibility=&page=1&page_size=25` | `total`, `page`, `page_size`, `courses` with populated courses first, then sorted by title and ID |
| `/api/courses/{id}` | `course`, `lessons` ordered by ID, `upload_history` |

- Trending, performance and chapters accept one `days` parameter of 0, 1, 7, 30 or 90.
  Omit it or set it to 0 for cumulative views. Missing deltas remain null.
  Revenue accepts no parameters and always selects the dashboard account.
  Point amounts are signed hundredths, cash amounts are cents per currency,
  and no rewards are allocated to individual courses.
- Search by title substring (ASCII case-insensitive) or exact decimal course ID.
  The query allows up to 512 UTF-8 bytes. Visibility accepts `shared`, `private`,
  `unknown` for missing values and `other` for remaining non-null values.
  Omit the filter for all courses. Pages start at 1 and allow at most 100 rows.
- Each course includes `id`, `title`, `visibility`, `level`, `remote_date`,
  `first_seen_at`, lesson count `lessons` and cumulative `views`.
  Lesson rows have `id`, `title`, `visibility`, `remote_date` and `views`.
  Totals include every visibility. Views are null if no lessons exist or
  any contributing counter is missing.
- Sync status covers only recorded attempts for the selected account and
  language. An interrupted request before account identification may leave no
  record. The current schema has no upload attempts, so `upload_history` is
  null. Remote dates and first observations cannot establish upload times.
- Invalid filters and IDs return 400. Missing courses return 404. A storage
  error returns 500 with no database details.
