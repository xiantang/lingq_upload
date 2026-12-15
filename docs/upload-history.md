# Private upload history

The Python uploaders can record new attempts in the same local SQLite file
as the [catalog](analytics.md). History is off by default. To enable it, run
these commands from the repository root with the [analytics prerequisites](../README.md#local-analytics-storage)
and a Python build with SQLite 3.38+ and JSON support.

```sh
go run ./cmd/analytics init
export LINGQ_ANALYTICS_DB="$PWD/.lingq/analytics.sqlite"
```

You can also set `LINGQ_ANALYTICS_DB` in `.env`. Use the absolute path if you
run the uploaders from different directories. The Python scripts open an
existing file and leave schema upgrades to `analytics init`. Unset the variable
or leave it empty to disable recording.

Continue using the [private upload commands](../README.md#quick-start).
For each input, the uploader verifies the account with an authenticated
`GET /api/v2/profiles/me/` and rejects redirects. A missing database, an
unverified account or a failure to save the initial attempt stops the upload
before the first remote write. Existing courses still require a matching
private course detail. Shared uploads remain disabled.

With or without history, book uploads check chapter text, chapter and MP3
counts, and readable, nonempty media before creating a course. Every create
must return a positive ID. Metadata and timestamp requests use the confirmed
lesson IDs directly. Redirects, partial HTTP responses and failed follow-up
requests stop the command. A timeout can leave changes in LingQ.

For books, set `source` in `metadata.json` to a plain display name. The
uploader recognizes English-e-reader from the provider's metadata, domain
or legacy title suffix. Other books without a source label keep an unknown
source. History omits URLs and file paths from this field.

## Read an attempt

Each book or ELI directory, podcast file or YouTube MP3/SRT pair gets a
separate attempt. A new podcast course and its audio chunks share one row.
Repeated uploads to the same course keep separate rows. Argument errors,
book validation errors and failed profile checks happen before recording.

| Outcome | Meaning |
| --- | --- |
| `running` | The uploader started. A crash or lost database connection can leave this state behind. |
| `succeeded` | The uploader received a course ID, at least one lesson ID and successful responses for all requested steps. LingQ may still be processing the media. |
| `failed` | Validation stopped the upload before a write or LingQ rejected the initial write. |
| `uncertain` | A request may have reached LingQ, or some steps succeeded before a later error. |

Before rerunning a command, inspect the target in LingQ for an existing course
or partial upload. The uploader saves acknowledged course and lesson IDs as
it goes. It performs no automatic retries, duplicate prevention or cleanup.
Catalog syncs can show courses without local attempts. A sync alone cannot
establish an upload time or a successful local upload.

Keep the database and [backups](backup.md) private. History includes account
and remote IDs, titles, available authors, source labels, requested visibility,
UTC times and fixed error codes. It omits API credentials, raw responses,
exception messages and media paths. A title can come from a file name.
