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
restarts automatically. By default it listens only on http://127.0.0.1:8765/.
Any local process can read the dashboard. Use a trusted Mac. The dashboard
clears inherited `APIKey` before opening SQLite. Keep the key in the sync
environment only. Never put it in dashboard flags, URLs, search fields,
browser storage or logs. The status command prints private overview data,
so run it in a private terminal.

```sh
go build -o "$dir/dashboard" ./cmd/dashboard
deploy/launchd/dashboard.sh install "$dir"
deploy/launchd/dashboard.sh status
```

### Private access from the MacBook Air

Sign in to Tailscale on both Macs. Verify both devices and their IPv4
addresses in the tailnet, and restrict access to TCP port 8765 on the server
to the MacBook Air in your tailnet policy. Run this on the server, replacing
`my-laptop` with the MacBook Air's Tailscale device name.

```sh
ts=/Applications/Tailscale.app/Contents/MacOS/Tailscale
TAILSCALE_IP=$("$ts" ip -4) TAILSCALE_PEER=$("$ts" ip -4 my-laptop) \
  deploy/launchd/dashboard.sh install "$dir"
```

On the MacBook Air, open `http://SERVER_TAILSCALE_IP:8765/` using the
server's numeric address. The dashboard allows top-level navigation to
read-only HTML pages and rejects cross-site API, asset and iframe requests
when the browser provides Fetch Metadata headers.
The service requires the Tailscale interface at startup. It uses HTTP
inside the encrypted tailnet. Never forward the port or use a proxy or
public tunnel.

Tailscale authenticates devices and handles key expiry. The dashboard has
no login, session cookie or independent expiry timer. It checks the socket
source and Host on every request, including HTML, API and asset requests.
The additional listener accepts only the configured peer and the server
itself. Forwarded headers and cookies grant no access. Anyone using either
trusted device can read private history. Only GET and HEAD are supported.
The service exposes no local file download or state-changing endpoint.

### Revoke access

For a lost device, revoke it in Tailscale and run
`deploy/launchd/dashboard.sh disable` on the server to close both listeners.
To restore loopback access only, run

```sh
env -u TAILSCALE_IP -u TAILSCALE_PEER deploy/launchd/dashboard.sh install "$dir"
```

Verify the addresses and reinstall with the new pair before allowing a
replacement device. The dashboard cannot detect reassignment of a trusted
IP or erase previously viewed data. Disabling it leaves the snapshot job
running.
