# Local course dashboard

From the repository root initialize the local database with `go run ./cmd/analytics`
or use an existing [analytics snapshot](../docs/analytics.md). Run:

```sh
go run ./cmd/dashboard -db .lingq/analytics.sqlite
```

Open [the dashboard](http://127.0.0.1:8765/). The course library uses the last
complete English snapshot. Search by title, author, course ID or lesson ID.
Filter by visibility, source, date range and upload outcome. Filters stay in
the URL when paging. For example, `/courses?visibility=shared&outcome=unknown`
shows shared courses without a local upload record. Dates here are LingQ
course dates. Date filters exclude missing dates.

Open `/uploads` for [local upload history](../docs/upload-history.md), including
attempts without a course ID. Dates here are upload start dates in Singapore
time. A course page lists its attempts, latest outcome and last successful
upload separately. Historical courses can have an unknown upload date even
when the sync date is known.

Open [the operations overview](http://127.0.0.1:8765/reports) to check daily
growth, comparable lesson counts, monthly rewards, pending rights reviews
and upload failures. A snapshot older than 36 hours is flagged. Missing
comparisons stay blank when a shared lesson appears, disappears or loses
its comparable view count. Course and lesson totals count each ID once.
Failed and uncertain uploads count recorded attempts, including retries.
Open [定时任务](http://127.0.0.1:8765/jobs) for [job schedules and latest results](../docs/launchd.md#monitor-jobs),
including missed jobs and stale inputs.

Click the visibility totals to open the matching course or lesson list.
Search `/lessons` by course or lesson title or ID. The lesson list groups
unknown visibility with other non-private, non-shared states. Open
`/reviews?status=pending` to narrow the review list or
`/revenue` to [filter points by month](../docs/revenue.md).

Open `/chapters` to compare [chapter traffic](../docs/chapters.md). On
`/courses/{id}`, **章节与音频** shows available chapter pairings, audio
acknowledgements and timestamp requests by attempt. A confirmed lesson can
appear before its next catalog sync. See [file presence checks](../docs/upload-history.md#inspect-course-materials)
to enable local EPUB, cover and audio checks.

On `/reviews`, select **证据与审核历史** to view [asset evidence and decisions](../docs/rights.md#inspect-evidence-and-decisions)
at `/reviews/{id}`. The read-only page shows attribution, territories,
reviewers and unresolved requirements. Anyone with dashboard access,
including all configured Tailscale peers, can see these details. The list
and JSON API omit private evidence. Opening the page never starts an upload.

Use **LingQ 课程** to open a course on LingQ
or **LingQ 阅读课文** to read a lesson in a new tab. These links use the English
catalog's numeric IDs. Sign in to LingQ in that browser to view your private
material. The dashboard sends no API key or lesson text with the link.
Refresh to see a new snapshot or upload attempt. All pages work
without JavaScript. HTMX enhances navigation and search when enabled.

## Upload a course

After [enabling uploads](../docs/launchd.md#enable-course-uploads), use an
authorized device with a complete English catalog sync.

For English e-Reader, open **资源发现 → English e-Reader** and select **上传课程**
beside a book. A public match or an existing private copy displays its links
instead. Opening a row only reads local data. Select **准备课时** if needed
to download the EPUB and recording to the Mac. The worker orders tracks,
splits a single MP3 using its CUE sheet and matches text by chapter. Review
the lesson list and confirm the private upload separately. Chapter matching
does not verify spoken words or authorize public sharing. A fresh LingQ
duplicate check runs even when the row already shows a search result.

For [Storybooks Canada](../docs/storybookscanada.md), use the same buttons
on each story. Each private course contains one English lesson with the
original narration. Review the credits, license and recording first.

For manually prepared books or visibility changes, open `/publish`.

1. Pick a prepared book, or select a flat set of files together. Use
   `metadata.json` with at least a title, one EPUB, 1–256 chapter MP3s in
   numbered order and an optional `cover.jpg` or `cover.png`. For example,
   `{"title":"My story","level":"Beginner 2","tags":["fiction"]}`.
   Staging saves the files in the Mac's media directory. The combined limit
   is 1 GiB. Staged books stay there for inspection.
2. Check the book, confirm the private upload and refresh the latest operation.
   The worker checks the account, previous attempts, private catalog, public
   title search, chapter pairing and the final visibility of every lesson.
   A potential duplicate or incomplete public search blocks the upload.
3. Open **管理可见范围** on a course. Confirm a separate change to Private,
   External or Shared. External requires a source or video URL on every
   lesson and no hosted audio. A book with uploaded MP3s cannot be made
   link-only by changing its status.
4. Before Shared, record the evidence for the text, edition, translation,
   recording and cover, including attribution requirements. The dashboard
   requires a worldwide review for commercial distribution. Use the
   [scoped CLI](../docs/rights.md) for separate evidence per asset.
   A saved review does not submit anything. Select Shared and confirm
   separately. LingQ may return Pending while [reviewing the submission](https://forum.lingq.com/t/copyright-sharing-imported-content/2622123).

A change in observed course or lesson visibility invalidates the review at
the next sync. Check the new version before approving another submission.
The comparison uses observed metadata and local fingerprints. Remote edits
that preserve those fields may require manual verification.

## Generate lesson audio

On an authorized device, open [private lessons without audio](http://127.0.0.1:8765/lessons?audio=missing)
or a private course and select **生成课时音频** beside one silent lesson.
Choose a provider and confirm. No provider is preselected.

* **LingQ** requests Matthew in US English. [LingQ describes this as a Premium reader feature](https://forum.lingq.com/t/audio-video-in-the-reader/2622091).
  The [community-documented request](https://forum.lingq.com/t/how-to-generate-lesson-audio-without-opening-the-lesson/592466)
  uses `POST /api/v3/en/lessons/{id}/gentts/`. Availability depends on the account
  and service. A queued request may take time to produce playable audio.
* **Kokoro** uses [a local model](../docs/launchd.md#install-optional-kokoro-narration).
  Listen to the synthetic sample first. The worker reads the lesson text in
  memory, synthesizes speech on the Mac and attaches the MP3 to that lesson.
  Limits are 60,000 UTF-8 bytes of text and 64 MiB of MP3 audio.

The browser posts a single-use form to `/publish/audio/{course}/{lesson}`.
The worker checks ownership, privacy, editability and audio state on LingQ.
It rechecks the text and audio before attaching local speech. It never
automatically switches providers. A pending or ambiguous write blocks
resubmission. Inspect the LingQ lesson and refresh the catalog before
considering any further action. A positive duration confirms audio presence
only. Listen to verify the voice and alignment.

## Review discovery results

After [collecting catalog metadata](../README.md#discover-books-and-recordings),
open [资源发现](http://127.0.0.1:8765/discovery). Search by title, author or
narrator and filter by review state or score band. Expand **评分依据** to
inspect source measurements, [difficulty](../docs/difficulty.md), LingQ
coverage and blockers. English e-Reader titles have their own list and stay
outside audiobook rankings.

[Graded readers](http://127.0.0.1:8765/discovery?state=graded) show the
last saved public LingQ search time in Singapore time. **可能重复** links to a
potentially matching public course or lesson and hides the upload action.
Inspect the link to compare editions. Incomplete and unsearched entries
stay separate from completed searches. No result grants sharing rights.

[Enable the Mac timer](../docs/launchd.md#schedule-public-duplicate-checks)
to check new and expired titles automatically. Visible discovery pages read
saved results every minute and when the tab becomes visible. Opening more
tabs adds no LingQ searches. With JavaScript off, reload to see new results.
Uploads still perform a fresh public check at confirmation.

The **已私有上传** links point to the local course details. These require
upload history, an EPUB under its book slug in `LINGQ_MEDIA_ROOT`, confirmed
chapter audio, and matching private lessons in the latest complete account
snapshot. The list puts these courses first. Opening it sends no requests
to LingQ.

Update the dashboard, analytics and any scheduled database readers together.
Run `go run ./cmd/analytics init -db .lingq/analytics.sqlite` to apply
schema 017 before starting the new dashboard. With `APIKey` and
`LINGQ_ANALYTICS_DB` configured, refresh one discovered title without uploading.

```sh
python3 lingq_catalog.py --book body-on-the-rocks-denise-kirby
python3 lingq_catalog.py --book storybookscanada-0067
```

Replace the example slug with the last path component of its English e-Reader
link. Use `--search-title` for an alternate spelling. The uploader also
records checks for recognized books when history is enabled, even if a
match stops the upload. A fresh discovery alone does not mark a book as
checked.

To include [reviewed pairs](../docs/ranking.md#review-one-pair), repeat
`-review` for each private file or directory. The dashboard reads visible
`*.json` files directly inside each directory. Use regular files and avoid
symlinks. An invalid review prevents the report from loading.

```sh
umask 077
mkdir -p .lingq/discovery-reviews
go run ./cmd/dashboard -db .lingq/analytics.sqlite -review .lingq/discovery-reviews
```

[发现周报](http://127.0.0.1:8765/discovery/weekly) compares the latest
seven days at page load. Follow each link to its current record. The
[Saturday export](../docs/weekly.md) captures the report when the scheduled
job runs. Neither view approves candidates or publishes lessons.

## Build

Go embeds the templates, compiled Tailwind stylesheet, local scripts and icons.
Building with the committed assets requires no Node installation or network.

```sh
go build -o .lingq/dashboard ./cmd/dashboard
go test ./web
```

After editing CSS, templates or frontend dependencies, regenerate the assets
and rebuild the binary. From the repository root with Node 22 and npm:

```sh
cd web
npm ci
npm run build
```

## Browser tests

From `web/`, run `CHROME_CHANNEL=chrome npm test` if Chrome is installed.
Alternatively run `npx playwright install chromium` then `npm test`.
The tests start a temporary Go HTTP server with synthetic SQLite fixtures.
They exercise keyboard navigation, pagination, filters, narrow screens,
course details and request errors without using a real account.
