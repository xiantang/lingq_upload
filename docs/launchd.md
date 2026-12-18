# Daily snapshots on macOS

The per-user LaunchAgent calls the installed Go CLI's read-only LingQ catalog
and points syncs. It never invokes an upload command. Use one dedicated directory for one
account, with the binary, database, lock and log stored together. Only enable
the job for accounts and access patterns authorized by LingQ.

## Install

Use a logged-in macOS GUI session, without sudo. The job reads
`~/.config/lingq/env.zsh` in a non-interactive zsh subprocess only at sync
time. That trusted, owner-only file should contain an export of `APIKey`.
Keep it outside your checkout. Do not place credentials in the plist.

From the repository root, for a new installation, run

```sh
umask 077
dir="$HOME/Library/Application Support/LingQ Content Engine"
mkdir -p "$dir"
go build -o "$dir/analytics" ./cmd/analytics
"$dir/analytics" init -db "$dir/analytics.sqlite"
HOUR=6 MINUTE=0 LANGUAGE=en deploy/launchd/install.sh "$dir"
```

The installer sets directory permissions to 700, sets database permissions
to 600 and copies the runner beside the binary.
Rerun it to change the language or schedule. Wait for any active sync to
finish before reinstalling or disabling the job.

The default launch is at 06:00 in the Mac's local time. Asia/Shanghai and
Asia/Singapore currently share UTC+8. The reporting day always uses Singapore
time. A traveling Mac follows its local clock. macOS coalesces missed calendar
events during sleep into one invocation on wake. A system that was powered
off or logged out may miss a day. Installation does not trigger a sync.
To start a baseline immediately, run

```sh
launchctl kickstart "gui/$(id -u)/com.lingq-upload.analytics-snapshot"
```

## Upgrade an existing schedule

Wait for the current job to finish and [back up the database](backup.md).
Set `dir` to the existing service directory. From the checkout, preserve the
installed language and schedule while upgrading the database and runner.

```sh
(
  set -e
  umask 077
  plist="$HOME/Library/LaunchAgents/com.lingq-upload.analytics-snapshot.plist"
  hour=$(plutil -extract StartCalendarInterval.Hour raw "$plist")
  minute=$(plutil -extract StartCalendarInterval.Minute raw "$plist")
  language=$(plutil -extract ProgramArguments.1 raw "$plist")
  go build -o "$dir/analytics" ./cmd/analytics
  "$dir/analytics" init -db "$dir/analytics.sqlite"
  HOUR="$hour" MINUTE="$minute" LANGUAGE="$language" deploy/launchd/install.sh "$dir"
)
```

Rebuild and restart the [dashboard](#dashboard-service) with the same
listener settings. Reinstalling registers the schedule without starting
a sync. An existing archive for the current Singapore month suppresses
duplicate exports. Earlier run times and results remain unknown.

## Points and monthly reports

The daily agent runs both `analytics sync` and `analytics points`. Each
sync has its own retries and a catalog failure still allows the points sync.
The second command imports the account ledger independent of the catalog
language. The agent only runs `analytics revenue` after a successful points
sync. This local report process runs without the LingQ credential.

From the fifth calendar day of each month in Asia/Singapore, the first
successful run writes the full [revenue report](revenue.md) to
`$dir/reports/revenue-YYYY-MM.json`. The filename records the generation
month. A missed day or failed export catches up later in the same month.
A temporary file must contain a valid JSON object before the script links it
into place. The directory and output files are private to the current user.
Keep the reports outside the repository and include them in private backups.

The archived file stays unchanged on later runs, including when a payment
or adjustment arrives after the fifth. To view an updated report, run
`"$dir/analytics" revenue -db "$dir/analytics.sqlite"` in a private terminal.

## Optional discovery schedule

Follow the [discovery agent setup](discovery-schedule.md) to build the
discovery and weekly commands and configure LibriVox title prefixes.
The following installer settings enable daily discovery at 06:00, matching
at 06:30, ranking at 07:00 and [Saturday reports](weekly.md) at 07:30
Singapore time. The agent never approves or publishes content.

```sh
DISCOVERY_TZ=Asia/Singapore DISCOVERY_LIMIT=100 DISCOVERY_ENGLISHEREADER=1 \
  DISCOVERY_WEEKLY=1 deploy/discovery/install.sh "$dir"
```

## Monitor jobs

Open [定时任务](http://127.0.0.1:8765/jobs) for the last run, duration,
result, last success and next scheduled time in each job's timezone.
The page reads local records only. Discovery, audio, ranking and weekly
reporting stay disabled until their schedulers are configured.

- A job is **missed** when it has no recorded start an hour after its
  scheduled time. A pending monthly export can retry on the next daily
  run in the same Singapore month after points sync succeeds.
- Inputs older than 36 hours are **stale**. The dashboard uses the latest
  complete English catalog for snapshot age and that account's latest
  complete ledger sync for points and monthly reports. A manual sync can
  refresh these inputs. Job results cover the whole installation.
- A run with no finish after two hours appears **timed out**. The
  dashboard cannot stop it. The next runner to acquire the lock marks
  unfinished runs from its predecessor as interrupted.

The runner records one result per job including retries. Failures use
fixed categories to keep credentials and raw responses private.

## Check and disable

```sh
deploy/launchd/status.sh "$dir"
tail -n 10 "$dir/snapshot.log"
deploy/launchd/disable.sh
```

Status exits nonzero for an unloaded agent or when no complete snapshot for
the configured language exists in the last 36 hours. The runner writes a
warning to the local log for stale data and for exhausted retries. There are
no remote notifications. Only timestamps and fixed status messages go to the
log. Syncs retry after waits of 60 and 120 seconds, except when configuration
or the binary is unavailable. A kernel lock prevents overlapping runner
invocations. Direct `analytics sync` calls bypass the lock.

Disabling unloads the agent, removes its plist and turns off its three
schedules. It retains job history, the database, credentials, binary,
runner and log. See [backup instructions](backup.md)
for recovery and private rotation.

Run `deploy/launchd/test.sh` on macOS for an offline test. It uses a temporary
home, fake launchctl and a dummy CLI to exercise installation, a delayed wake
trigger, retries, overlapping invocations, stale health, log redaction,
monthly report creation and catch-up, and disable without changing the real job.

## Dashboard service

By default the [dashboard](../web/README.md) reads the same database and needs no LingQ
credential. Install it after initializing the database. It runs at login and
restarts automatically. By default it listens only on http://127.0.0.1:8765/.
Any local process can read the dashboard. Use a trusted Mac. The dashboard
clears inherited `APIKey` before opening SQLite. Only the sync process and explicitly enabled publishing worker need the key. Never put it in dashboard flags, URLs, search fields,
browser storage or logs. The status command prints private overview data,
so run it in a private terminal.

To use the same [pair reviews](ranking.md#review-one-pair) for the dashboard
and scheduled reports, create `"$dir/discovery-reviews"` before installing
the dashboard. The installer detects this directory and passes it to
`-review`. Keep private JSON files there without symlinks. If you add the
directory later, reinstall the dashboard with the same listener settings.

```sh
go build -o "$dir/dashboard" ./cmd/dashboard
deploy/launchd/dashboard.sh install "$dir"
deploy/launchd/dashboard.sh status
```

For optional [file presence checks](upload-history.md#inspect-course-materials),
export the same absolute `LINGQ_MEDIA_ROOT` used by the uploader before
running either install command. The installer saves only the directory
setting in the launch agent environment. Leave it unset to skip checks.

### Private access from a laptop or phone

Sign in to Tailscale on the server and each trusted device. Verify each
device's name and IPv4 address in the tailnet. Restrict TCP port 8765 on the
server to those devices in your tailnet policy.

The installer passes `TAILSCALE_PEER` to `-peer`. Supply one Tailscale IPv4
address or a comma-separated list of distinct addresses. Omit the server's
address. Spaces, ranges and wildcards are invalid. For a laptop and phone,
run this on the server using their verified device names.

```sh
ts=/Applications/Tailscale.app/Contents/MacOS/Tailscale
server=$("$ts" ip -4) &&
laptop=$("$ts" ip -4 my-laptop) &&
phone=$("$ts" ip -4 my-phone) &&
TAILSCALE_IP="$server" TAILSCALE_PEER="$laptop,$phone" \
  deploy/launchd/dashboard.sh install "$dir"
```

For laptop-only access, omit the phone lookup and use `TAILSCALE_PEER="$laptop"`.
On each allowed device, connect to Tailscale and open
`http://SERVER_TAILSCALE_IP:8765/` using the server's numeric address.
The dashboard allows top-level navigation to
read-only HTML pages and rejects cross-site API, asset and iframe requests
when the browser provides Fetch Metadata headers.
The service requires the Tailscale interface at startup. It uses HTTP
inside the encrypted tailnet. Never forward the port or use a proxy or
public tunnel.

Tailscale authenticates devices and handles key expiry. The dashboard has
no login, session cookie or independent expiry timer. It checks the socket
source and Host on every request, including HTML, API and asset requests.
The additional listener accepts only the configured peers and the server
itself. Forwarded headers and cookies grant no access. Anyone using a
trusted device can read private history. The default service accepts only GET and HEAD. The optional publishing
configuration below also accepts POST on its form routes. The analytics JSON
API remains read-only in both modes.

### Enable course uploads

Anyone with loopback access or on an allowed Tailscale device gains the ability
to stage files, record rights decisions, upload courses and change visibility.
Only enable this on a trusted Mac with your own devices. Keep the same
`TAILSCALE_IP` and `TAILSCALE_PEER` settings as the original installation.

After the first complete English sync, build the dashboard and analytics
binaries from the same revision. The worker reads the existing owner-only
`~/.config/lingq/env.zsh` (mode 600) for each confirmed operation.
The media directory must be separate from the runtime and database.

```sh
export LINGQ_MEDIA_ROOT="$HOME/project/lingq_upload/downloads"
export TAILSCALE_IP="$server" TAILSCALE_PEER="$laptop,$phone"
deploy/launchd/publisher.sh "$dir"
DASHBOARD_PUBLISH=1 deploy/launchd/dashboard.sh install "$dir"
```

The first command script creates a private Python virtual environment using
`python3` or the executable specified in `PYTHON`. Rerun it after updating
upload scripts or dependencies, while no job is running. The installer adds
`-publish-dir "$dir/publisher"` to the dashboard arguments. It never stores a
token in the plist. For loopback only, omit the Tailscale variables.

Discovery preparation uses the isolated worker without a LingQ credential.
For single-file MP3s with chapter cues, install FFmpeg at
`/opt/homebrew/bin/ffmpeg` or `/usr/bin/ffmpeg`. The service keeps
prepared books in `LINGQ_MEDIA_ROOT`. A conflicting folder or ambiguous
recording requires manual review.

To block known incomplete tracks from either dashboard upload path, put
one lowercase SHA-256 digest per line in `$dir/publisher/blocked-audio.sha256`
with mode 0600. Hash the actual MP3 chapter files used for upload. This
optional list detects identical files only. An unreadable or malformed
list stops the upload.

Open [the upload page](../web/README.md#upload-a-course) on the authorized device.
The latest job result is kept in the private worker directory. Closing the browser
does not cancel a job. If the service stops mid-operation, verify the outcome
on LingQ and in the upload history before trying again. To turn off writes,
reinstall with the same listener settings and `DASHBOARD_PUBLISH=0`.

### Schedule public duplicate checks

The Mac can refresh duplicate badges while the dashboard is closed. Use the
private service directory, schema 017 or later, the publisher virtualenv and
the same owner-only credential file as the snapshot job. The timer operates
independently of dashboard write access and the discovery schedule.

```sh
deploy/launchd/catalog-checks.sh install "$dir"
deploy/launchd/catalog-checks.sh status
```

The user LaunchAgent starts on load and wakes every 30 minutes while the Mac
is awake and the user is logged in. It searches the public LingQ English
catalog for up to 40 due English e-Reader and Storybooks Canada entries. It
checks new titles first, then the oldest results. Completed searches are due
again after 24 hours. Incomplete searches are due after three hours. An
incomplete search cannot erase an earlier match. A fresh title change or a
concurrent upload check invalidates an older background result.

Each run spaces GET requests by at least 1.5 seconds, including pagination,
with a budget of 240 requests and 15 minutes before starting another request.
A transport or HTTP failure stops the batch and pauses it for at least 30
minutes, honoring a longer numeric Retry-After. A per-database lock prevents
overlapping sweeps. This job never uploads a book or changes a course.

Reinstall the agent after changing the search or worker code. Inspect the
last exit status or disable the schedule with the following commands.

```sh
launchctl print "gui/$(id -u)/com.lingq-upload.catalog-checks" | grep -E 'state =|last exit code ='
deploy/launchd/catalog-checks.sh disable
```

### Install optional Kokoro narration

Update the dashboard, publisher scripts and all database readers together.
Back up the database, then apply schema 017 with the new analytics binary.
Use the publisher installer above for private Storybooks Canada preparation
and LingQ generation. For [Kokoro-82M](https://huggingface.co/hexgrad/Kokoro-82M),
install FFmpeg and Python 3.11–3.13 and run the following on the Mac.

```sh
KOKORO_PYTHON=python3.13 deploy/launchd/kokoro.sh "$dir"
```

The installer creates a separate environment under `publisher/kokoro`,
downloads the ONNX model and voices, checks both SHA-256 digests and generates
an English sample using `af_heart`. It does not need a LingQ credential.
Test the sample on the [audio selection page](../web/README.md#generate-lesson-audio).
Lesson text and generated audio are kept out of job records.

### Revoke access

For a lost device, revoke it in Tailscale and run
`deploy/launchd/dashboard.sh disable` on the server to close both listeners.
To restore loopback access only, run

```sh
env -u TAILSCALE_IP -u TAILSCALE_PEER deploy/launchd/dashboard.sh install "$dir"
```

To keep access for other devices, reinstall with only their verified
addresses in `TAILSCALE_PEER`. Verify any replacement device before adding it.
The dashboard cannot detect reassignment of a trusted
IP or erase previously viewed data. Disabling it leaves the snapshot job
running.
