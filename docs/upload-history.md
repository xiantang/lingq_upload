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

## Inspect course materials

With history enabled, new uploads record available chapter labels, safe
filenames, SHA-256 fingerprints, audio acknowledgements and timestamp
request states. Book alignment compares chapter labels, track names and
order. Listen to the recording to verify the actual narration. A timestamp
request marked **已请求** means LingQ accepted the request. Completion can
still be unknown. Older attempts may have no inspection records.

The uploader parses a temporary copy of the EPUB and checks each media
copy against its recorded fingerprint before sending it. Allow temporary
space for one chapter and its cover. A changed file stops the operation.
Check any earlier writes on LingQ before retrying.

To check file presence, set the same absolute `LINGQ_MEDIA_ROOT` for the
uploader **before upload** and the dashboard at startup. Use an existing
dedicated media directory that is not a symlink. From the repository root
with the database configured above, start the dashboard with this environment.

```sh
export LINGQ_MEDIA_ROOT="$PWD/downloads"
go run ./cmd/dashboard -db "$LINGQ_ANALYTICS_DB"
```

Python can also read this setting from `.env`. The Go dashboard reads the
process environment. For [launchd](launchd.md#dashboard-service), export
the variable before installing the dashboard and keep the same listener
settings.

SQLite can store relative EPUB, audio and cover paths under this root.
Leaving it unset omits relative paths from new records. The course page
shows filenames and file status only. It skips unsafe paths and symlinks
below the root. A presence check does not verify file contents. The
dashboard serves no media downloads and keeps directory paths private.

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
it goes. It performs no automatic retries or cleanup.
The book and ELI uploaders search for public title matches before creating
a course, including shared lessons within other courses. A match or an
unavailable search stops the attempt before a write. The search ignores
private items and external suggestions, so check earlier private uploads
separately. See [book upload options](../README.md#3-upload-to-lingq-python).
Catalog syncs can show courses without local attempts. A sync alone cannot
establish an upload time or a successful local upload.

Keep the database and [backups](backup.md) private. History includes account
and remote IDs, titles, available authors, source labels, requested visibility,
UTC times and fixed error codes. Inspection records can contain relative
paths as described above. History omits API credentials, raw responses,
exception messages and absolute media paths. A title can come from a file name.
