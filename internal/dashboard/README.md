# Local dashboard API

By default the HTTP server binds to 127.0.0.1. An optional [Tailscale listener](../../docs/launchd.md) checks the source address and numeric host before passing requests to the local handler. The handler accepts only localhost or
127.0.0.1 as the request host and GET or HEAD methods. It exposes private data
to local processes. Keep it off public networks and reverse proxies. Requests
read SQLite without contacting LingQ or starting the Python uploader. No
account token is required.

The dashboard selects the newest complete English catalog in the database,
including explicitly empty catalogs. Use separate databases for separate users.
A newer failed or partial sync can update the reported attempt status without
changing the displayed catalog. Uploads use the catalog account. Before the
first complete English sync, uploads appear only if the database identifies a
single account. Sync and upload timestamps are UTC. Observation days use
Singapore time. A missing timestamp or counter is JSON null.

| GET endpoint | Response |
| --- | --- |
| `/api/trending?days=7` | [Course and lesson rankings](../../docs/trending.md), current and prior intervals and coverage |
| `/api/performance?days=7` | [Content breakdowns](../../docs/performance.md), eligible lesson counts and traffic concentration |
| `/api/chapters?days=7` | [Chapter views](../../docs/chapters.md), last-to-first ratios and warnings for each course with shared lessons |
| `/api/revenue` | [Private ledger summaries](../../docs/revenue.md) by month and year, expected closing balance, reconciling items and currency totals |
| `/api/overview` | `observed_at`, `observation_day`, `last_sync_at`, `last_sync_status`, `courses`, `shared_courses`, `private_courses`, `lessons`, `shared_lessons`, `views` |
| `/api/sync` | Latest complete English catalog (`run_id`, `observed_at`, `observation_day`) and last recorded sync attempt (`last_sync_id`, `last_sync_at`, `last_sync_status`) |
| `/api/courses` | Page of `courses` with populated courses first, then sorted by title and LingQ ID |
| `/api/courses/{id}` | `course`, `lessons` ordered by chapter position (unknown last) then ID, and `upload_history` newest first or null if none is recorded |
| `/api/lessons/{id}` | One lesson with its parent `course_id` and `last_sync_at` |
| `/api/uploads` | Page of `uploads` ordered by `started_at` and `attempt_id`, newest first, including attempts with no remote IDs |

- Trending, performance and chapters accept one `days` parameter of 0, 1, 7, 30 or 90.
  Omit it or set it to 0 for cumulative views. Missing deltas remain null.
  Revenue accepts no parameters and always selects the dashboard account.
  Point amounts are signed hundredths, cash amounts are cents per currency,
  and no rewards are allocated to individual courses.
- Sync status covers only recorded attempts for the selected account and
  language. An interrupted request before account identification may leave no
  record. Missing sync IDs, timestamps and statuses are null.
- Course and lesson IDs are positive decimal LingQ IDs. Invalid IDs and
  invalid filters return 400. Missing courses and lessons return 404. A
  storage error returns 500 with no database details. Overview, sync and
  detail endpoints take no query parameters.

## Search and pagination

`/api/courses` and `/api/uploads` share the filters used by the dashboard
pages. Combine them in the URL, for example
`/api/uploads?source=Audio+Books&outcome=failed&from=2026-01-01&page_size=10`.
Omitted filters include all rows. Each key may appear once. Unknown keys
are rejected.

| Parameter | Meaning |
| --- | --- |
| `q` | Title or author substring (ASCII case-insensitive), or exact decimal course or lesson ID. Up to 512 UTF-8 bytes. |
| `visibility` | `shared`, `private`, `unknown` for missing values or `other` for remaining values. Uploads use the visibility recorded at upload time. |
| `from`, `to` | Inclusive `YYYY-MM-DD` bounds on course `remote_date` or attempt `started_at` (Singapore day). Either bound excludes unknown dates. |
| `source` | Exact source display name up to 512 UTF-8 bytes, or `unknown` for missing values. |
| `outcome` | `running`, `succeeded`, `failed`, `uncertain` or `unknown`. Courses use the latest linked attempt. `unknown` selects courses without recorded attempts. |
| `page`, `page_size` | Page 1–1,000,000, default 1. Size 1–100, default 25. |

Both list responses include `total` matching rows, `page`, `page_size` and
available `sources` before filtering. Each includes the unfiltered `overview`
from the same database snapshot as the rows. A page beyond the last result
returns an empty array. On an unfiltered first page with zero attempts,
`/api/uploads` also lists up to five synced courses without upload history
in `preview`. Otherwise `preview` is an empty array.

## Catalog and upload records

Each course includes `id`, `title`, `author`, `source`, `visibility`, `level`,
`remote_date`, `first_seen_at`, `last_sync_at`, lesson count `lessons`,
cumulative `views`, `attempt_count`, `outcome` and `uploaded_at`. Lesson fields
include `id`, `title`, `visibility`, `remote_date`, `chapter_position`,
`duration_seconds` and `views`. Totals include every visibility. Views are
null if no lessons exist or any contributing counter is missing.
For each course, author and source come from explicit catalog values, then
the most recent nonempty local values, then recognizable legacy title patterns.
Each attempt retains its own recorded author and source when available.

Each upload has a stable local `attempt_id`, `title`, `author`, `source`,
`visibility`, `started_at`, `finished_at`, `outcome` and `error_code`.
`course_id` is null until known. `lesson_ids` contains the LingQ IDs recorded
during that attempt. The current catalog supplies `last_sync_at` and `lessons`
when a course matches. Both fields are null otherwise.

Only a recorded successful upload sets the course's `uploaded_at` to its
completion time. A later failed or uncertain attempt can change `outcome`
while leaving that timestamp intact. A sync alone leaves both fields null.
