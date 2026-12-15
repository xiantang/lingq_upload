# LingQ catalog snapshots

Use Go 1.21+ and the SQLite CLI as described in the [README](../README.md).
The commands below use the same database in the current directory. Use
`-db /absolute/path/analytics.sqlite` after each command to override it.

## Read the owned catalog

```sh
umask 077
mkdir -p .lingq
go build -o .lingq/analytics ./cmd/analytics
.lingq/analytics sync -language en
.lingq/analytics validate
```

Only `sync` and [`points`](revenue.md) contact LingQ. Each reads `APIKey` from the process environment
and accepts a bare key or the full Token authorization value. Keep credentials
out of arguments, logs and JSON files. The CLI does not load a .env file.
Use your own authorized account. The [LingQ REST documentation](https://www.lingq.com/apidocs/api-2.0.html#courses)
describes the v2 course list. The v3 response fields below were observed on
the account and may change. Confirm automation permissions before scheduling.

1. Read the profile ID from `GET /api/v2/profiles/me/`.
2. Page through `GET /api/v3/{language}/collections/my/`. Load each course's
   detail and require its `sharedById` to match the profile ID. Followed
   courses can appear in lists. A missing course owner stops the import.
3. Read the course's `lessons/` pages. Check the parent course ID and exclude
   explicit foreign owners. Lessons without a sharer ID inherit their verified
   parent. Missing visibility or views stay unknown. A course marked shared
   may contain private lessons.

The client uses sequential GET requests, rejects redirects, and retries HTTP
429 responses at most twice. A wait over one minute ends the attempt.
A failed fetch with a known account ID records a failed run when possible.
Incomplete catalog data never replaces previous complete observations.
Retry by running sync again. Each successful fetch records a new observation
at completion. Previously deleted courses and past changes cannot be recovered
from a current snapshot.

The catalog accepts optional author and source display names. The dashboard
can fall back to [local upload records](upload-history.md) and recognizable
older titles when either field is missing. These labels help find material
and do not establish publication rights.

## Import an offline snapshot

If API access is unavailable, prepare a local JSON file using a verified export
of your own catalog. One complete batch must contain the **entire catalog for
the language**, including private lessons. Explicitly set CatalogLanguage to
record an empty catalog. Use the actual observation time with a timezone.
Do not substitute a course creation date or assume an unknown counter is zero.
Optional course fields `Author` and `Source` should contain short display
names. Omit private source URLs and licensing evidence.

```json
{
  "AccountID": 1,
  "RunID": "en-example-1",
  "Status": "complete",
  "CatalogLanguage": "en",
  "ObservedAt": "2026-01-01T07:00:00+08:00",
  "Courses": [
    {"ID": 42, "Language": "en", "Title": "Example", "Visibility": "shared"}
  ],
  "Lessons": [
    {"ID": 9, "CourseID": 42, "Title": "Chapter one", "Visibility": "private", "Views": 320}
  ]
}
```

```sh
.lingq/analytics import -file .lingq/example.json -db .lingq/example.sqlite
.lingq/analytics daily -account 1 -language en -db .lingq/example.sqlite
```

Use a separate test database for examples. Importing identical data with the
same run ID is safe. Use a new ID for a new observation. A trusted manual
import bypasses remote ownership checks. Mark incomplete inputs `partial`
to record their status without adding observations.

## Read the daily report

Replace `1` with the account ID printed by sync. The JSON report selects
the latest complete catalog per Singapore calendar day (UTC+8). Run sync
at a consistent time for comparable intervals. This command installs no timer.

- `views` is cumulative. Only `delta_status=ok` yields a numeric `view_delta`.
- `baseline`, `gap`, `reset` and `unavailable` give a null delta.
- `visibility_changed` compares successive observations. It cannot establish
  the time of a change or attribute views within a transition to public use.

See [validation, private backups and recovery](backup.md) before moving data.
