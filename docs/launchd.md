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

For an existing installation, point `dir` at your existing dedicated directory
and install with the same command. The installer sets directory permissions to
700, sets database permissions to 600 and copies the runner beside the binary.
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
Rebuild the binary and rerun the installer to upgrade an existing catalog-only
agent.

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
log. A failed sync gets two more attempts
after waits of 60 and 120 seconds. A kernel lock prevents overlapping runner
invocations. Direct `analytics sync` calls bypass the lock.

Disabling unloads the agent and removes its plist. It retains the local
database, credentials, binary, runner and log. See [backup instructions](backup.md)
for recovery and private rotation.

Run `deploy/launchd/test.sh` on macOS for an offline test. It uses a temporary
home, fake launchctl and a dummy CLI to exercise installation, a delayed wake
trigger, retries, overlapping invocations, stale health, log redaction,
monthly report creation and catch-up, and disable without changing the real job.

## Dashboard service

The [dashboard](../web/README.md) reads the same database and needs no LingQ
credential. Install it after initializing the database. It runs at login and
restarts automatically. The default listener is http://127.0.0.1:8765/.

```sh
go build -o "$dir/dashboard" ./cmd/dashboard
deploy/launchd/dashboard.sh install "$dir"
deploy/launchd/dashboard.sh status
```

To allow a single laptop on your private Tailscale network, enable Tailscale
on both Macs and use the server and laptop Tailscale IPv4 addresses. Replace
the example peer name with the laptop's device name.

```sh
ts=/Applications/Tailscale.app/Contents/MacOS/Tailscale
TAILSCALE_IP=$("$ts" ip -4) TAILSCALE_PEER=$("$ts" ip -4 my-laptop) \
  deploy/launchd/dashboard.sh install "$dir"
```

Open `http://SERVER_TAILSCALE_IP:8765/` using the numeric server address.
This uses HTTP inside the tailnet. The additional listener binds only to that
server address, checks the socket source IP and requires an exact Host match.
Access is device-based. Anyone with access to either Mac can view the catalog.
Do not use a public tunnel or forward this port. Both addresses must remain
assigned to the intended devices. Reinstall if they change. The dual-listener
service requires the Tailscale interface to be active at startup.

Reinstall without the two variables to return to loopback only. Disable just the
dashboard with `deploy/launchd/dashboard.sh disable`. The snapshot job is separate.
