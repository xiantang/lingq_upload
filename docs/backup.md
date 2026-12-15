# Analytics backups

Keep the database, backups and validation output private. The report includes account
and content IDs. Files use owner-only permissions on Unix. Use an encrypted volume
for off-device copies. The database itself is unencrypted.

## Take and verify a snapshot

From the repository root, point `db` at your existing database. Pick a new backup
filename for every run. The destination filesystem must support hard links.

```sh
set -eu
umask 077
db=.lingq/analytics.sqlite
stamp=$(date -u +%Y%m%dT%H%M%SZ)
backup=".lingq/backups/$stamp.sqlite"
test -f "$db"
go run ./cmd/analytics validate -db "$db"
go run ./cmd/analytics backup -db "$db" -file "$backup"
go run ./cmd/analytics validate -db "$backup"
```

SQLite copies a consistent snapshot including committed changes in the write-ahead
log. Both backup and restore validate a private staging file before publishing
it. Existing destinations are never replaced.

The validation report groups courses and lessons independently by visibility
using the latest complete catalog for each account and language.
Missing arrays list known IDs absent from that catalog. Investigate deletions or
incomplete imports before trusting a change in counts. A complete empty catalog with an explicit
language supersedes earlier runs for that language. An unscoped transaction-only
run leaves the latest catalog unchanged. The reported balance is
the sum of stored transactions in hundredths of a point across the database.
A partial ledger may differ from the remote balance.

## Restore drill and rotation

```sh
restored=".lingq/restore-check/$stamp.sqlite"
go run ./cmd/analytics restore -file "$backup" -db "$restored"
go run ./cmd/analytics validate -db "$restored"
```

Compare the report with the backup, especially both visibility breakdowns,
transaction count and balance. A restore upgrades older supported schemas on the
copy. Keep the live file intact and use the verified copy's path for recovery.

A suggested rotation is seven daily and four weekly backups. Keep one verified
copy on separate encrypted storage. Perform a restore drill before pruning older
copies and after database upgrades. Rotation is manual.
