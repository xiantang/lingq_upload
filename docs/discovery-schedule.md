# Schedule private discovery on macOS

This per-user LaunchAgent calls the public metadata providers and the
offline matching and ranking commands. It never reads the LingQ credential
file, calls the LingQ API, downloads books or audio, approves candidates or
uploads lessons. The [analytics snapshot agent](launchd.md) is independent.

## Install

Use a logged-in GUI session on the Mac running the private dashboard.
[Back up](backup.md) an existing database before applying migrations.
Keep binaries, private inputs and reports in one trusted directory outside
the checkout. Run from the repository root.

```sh
umask 077
dir="$HOME/Library/Application Support/LingQ Content Engine"
mkdir -p "$dir"
go build -o "$dir/analytics" ./cmd/analytics
go build -o "$dir/discover" ./cmd/discover
go build -o "$dir/weekly" ./cmd/weekly
"$dir/analytics" init -db "$dir/analytics.sqlite"
DISCOVERY_TZ=Asia/Singapore DISCOVERY_LIMIT=5 DISCOVERY_WEEKLY=1 \
  deploy/discovery/install.sh "$dir"
```

The default timezone is Asia/Singapore. Set `DISCOVERY_TZ` to an installed
IANA zone such as Asia/Shanghai. `DISCOVERY_LIMIT` accepts 1–100 and
defaults to 5. A 100-book [Gutenberg run](gutenberg.md) can take over
seven minutes. The optional Saturday job needs `DISCOVERY_WEEKLY=1`
and the weekly binary. Omit both for daily jobs alone. To change any of
these settings, rerun the installer with all desired values.

| Wall clock in the selected timezone | Task | Output |
| --- | --- | --- |
| 06:00 daily | Fetch Gutenberg popularity and edition metadata, then optionally refresh the English e-Reader sitemap | New SQLite observations |
| 06:30 daily | Search configured [LibriVox](librivox.md) prefixes, refresh [Archive views](archive.md) for saved recordings and [match](matching.md) the current catalog | `reports/matches-YYYY-MM-DD.json` |
| 07:00 daily | Generate the [ranking](ranking.md) from local evidence | `reports/discovery-YYYY-MM-DD.json` |
| 07:30 Saturday, if enabled | Compare with [last week's catalog](weekly.md) | `reports/weekly-YYYY-MM-DD.json` |

To include English e-Reader, add `DISCOVERY_ENGLISHEREADER=1` to the installer
command. The default is `0`. The runner requests the public sitemap once per
scheduled day for up to 100 titles, independently of `DISCOVERY_LIMIT`. It
records only fixed status messages in `reports/englishereader-YYYY-MM-DD.log`.
A lone start message indicates that the attempt may have been interrupted.
Keep the log in place so a manual retry of Gutenberg skips that day's
sitemap. The next scheduled day gets a fresh attempt. A sitemap failure
leaves the Gutenberg job status, audio matching and ranking unchanged.

To search for new readings, create an optional private text file at
`$dir/discovery-titles.txt`. Put one public title prefix per line,
up to ten. Blank lines and lines beginning with `#` are ignored. For example:

```text
Alice
Secret Garden
Time Machine
```

Each prefix goes to LibriVox and may appear in a local process listing.
Never include private information or credentials. The runner waits two
seconds between searches and takes up to three English recordings per
prefix. Without this file it matches saved recordings only. A catalog
without recordings produces an empty match list.

For manual evidence, place [reviewed pair files](ranking.md#review-one-pair)
in `$dir/discovery-reviews/*.json`. Only regular files are accepted.
Symlinks, invalid documents or stale reviews block report generation.
The agent passes these files to the local ranking and weekly commands only.
An empty shortlist is normal until reviews are complete. The catalog retains
earlier observations for items outside the current search. Check each
observation's retrieval date before comparing demand.

## Monitor and recover

Open [定时任务](http://127.0.0.1:8765/jobs) to inspect outcomes, failures
and next runs. Each launch checks due times in the configured timezone.
Quarter-hour calendar triggers on the host cover whole-hour, half-hour
and quarter-hour offsets, including across daylight saving transitions.
Installation schedules future slots. If the Mac sleeps, starts late or
misses a run, the next tick catches up on today's due slots in order.
For example, on a Saturday wake at 08:15 it checks all four Saturday
slots in order. A Sunday wake cannot reconstruct a missed Saturday.

The runner shares one kernel lock across all discovery stages and manual
catch-up. It records interrupted jobs on the next invocation and limits CLI
work to 25 minutes per stage plus up to one minute for the optional
sitemap. A failed or missing upstream job blocks
downstream matching and ranking for that day. The Saturday digest can still
report failed jobs and flag stale observations. Automatic ticks skip previously attempted
slots, including provider failures. After resolving a problem or waiting
out throttling, retry only missed and failed slots with

```sh
"$dir/discovery.sh" resume
```

Completed slots stay complete, except that repairing failed inputs in a
Saturday resume also regenerates that day's digest. Each CLI import is atomic, so a previously
successful provider lookup may already be saved when a later lookup fails.
A manual retry can add a new dated observation. Reports replace their
target atomically after validation. The runner suppresses raw command
output and stores only fixed error codes in job history.

To disable this agent, wait for current work to finish and run
`deploy/discovery/disable.sh`. Reports, observations, private settings
and job history remain available.

Run `deploy/discovery/test.sh` on macOS to verify scheduling with a
temporary home, simulated clock, fake launchctl and offline CLI fixtures.
