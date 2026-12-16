# Private discovery history

Discovery uses the existing [local database](../README.md#local-analytics-storage).
Go uses the standard library to invoke the SQLite CLI (3.38+ with JSON support).
The process reads SQL and hex-encoded private JSON on stdin with foreign keys
enabled. Go opens a separate connection per operation. Keep the database,
backups and any exported [candidate records](candidate.md) private.

## Save and inspect observations

[Back up](backup.md) an existing database before upgrading. The following
commands use a private local file and an array saved from a discovery command.

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/analytics init -db "$db"
go run ./cmd/discover import -db "$db" -file .lingq/observations.json
go run ./cmd/discover list -db "$db" -source librivox
go run ./cmd/discover history -db "$db" -id "$candidate_id"
```

Use a stable candidate ID from the list, under `metadata.candidate.id`.
Omit `-source` to include both providers. The list keeps the latest observation
for each candidate, even when a later search omits it. Check `retrieved_at`
before comparing popularity. History orders observations by newest retrieval
first. When several charts share the same retrieval instant, the longest
window comes first and represents that candidate in the list.

## Storage rules

Migration 015 adds three identity tables, `discovery_works`,
`discovery_editions` and `discovery_recordings`. Each tracks the first and
last retrieval of a stable ID. Two recordings can share a work. Equal titles
alone never merge records. A candidate keeps the same source, work, edition
and recording IDs across refreshes, including absent IDs. Use a new candidate
ID for a newly matched combination. An edition or recording already attached
to a work cannot silently move to another work.

`Store.ImportDiscovery` validates a batch and writes it in one transaction.
`discovery_history` stores one immutable observation per candidate ID,
UTC retrieval instant, chart window and optional enrichment time. Timestamps retain nanosecond
precision. Unknown windows have a separate internal key and remain absent
in the JSON. Replaying an identical observation is safe. A changed payload
for the same key rejects the whole transaction. Use the actual time of
a new observation for updates. Older imports never replace newer data.

A saved chart can be imported offline and later enriched with edition data.
Keep its original `retrieved_at` and set `enriched_at` to the actual lookup
time. For the same chart observation, the newest enrichment comes first.
History retains the original snapshot and all later versions, while metrics
count the chart only once. Conflicting ranks or download counts reject the
batch, including replacing an unknown count with zero.

The `discovery_metrics` view exposes dated measurements, keeping unknown
values distinct from zero. The `discovery_rights` view exposes per-asset
records. Each snapshot includes its own evidence, exclusions, policy and
catalog comparison. A new snapshot never inherits missing permissions from
an older version. The [human decision history](approvals.md) stays separate
and scoped to its account. Discovery is shared within this local database.
Use separate databases for unrelated reviewers. Importing a record never
grants approval or changes LingQ visibility.

Use `storage.OpenReadOnly` with `Store.Discoveries` or
`Store.DiscoveryHistory` to inspect initialized databases without migration.
Run `go test -race ./internal/storage -run TestDiscovery` for synthetic
upgrade, replay, rollback, window and recording tests.
