# Private candidate review

The `review` command works offline. It stores human decisions for a proposed
audiobook. Use the [rights register](rights.md) for an existing LingQ course.
The two histories remain separate. Both are private. None of these commands
uploads media, changes a course or enables Shared uploads.

## Inspect the proposal

Prepare a [candidate](candidate.md) in a private book directory. Include a
manual LingQ catalog comparison. Record the search query, date, reviewer
and findings. An unknown status, a possible duplicate or any remaining
matches blocks approval. Only `visibility: shared` requests a sharing review.
The Python uploader ignores this field and always enforces private uploads.

Run the following from the checkout, substituting the database path, book
directory and numeric account ID. Back up an existing database before using
`init` to apply migrations. Keep the files and terminal output private.

```sh
umask 077
db=.lingq/analytics.sqlite
book=downloads/example/metadata.json
account=7
go run ./cmd/analytics init -db "$db"
go run ./cmd/review assess -file "$book"
go run ./cmd/review show -account "$account" -db "$db" -file "$book"
```

- `assess` reports [rights eligibility](eligibility.md), missing evidence and
  credit lines from the metadata alone. A successful command can report
  `eligible: false`. Check that value before ranking a candidate.
- `show` displays the proposed work, edition, recording, visibility, catalog
  comparison, evidence, policy, declared fingerprints, local fingerprints
  and any blockers. Check the actual source terms and content yourself.
  The software cannot authenticate evidence or determine legal rights.
- Give each used asset a relative `path` under the directory containing
  the metadata. Hidden components, symlinks, empty files and traversal are
  rejected. Keep that directory under your control. An ordinary file uses
  its SHA-256. For multiple audio files use `paths` in playback order and
  omit `path`. Hash each track, concatenate its 32-byte binary digests in
  order, then hash that sequence with SHA-256. Use lowercase hexadecimal
  for the final digest. The `observed_sha256` map helps compare values.
  Verify all files intended for distribution are listed.

## Record a human decision

Read the full preview. Once a reviewer has independently verified the
proposal, copy its `confirmation` value and supply a reviewer identifier
and short rationale. Treat these as local audit records. The command does
not authenticate the reviewer. Do not put credentials, signed URLs or
confidential correspondence into the metadata, command flags or shell history.

```sh
go run ./cmd/review approve -db "$db" -account "$account" -file "$book" \
  -confirm "$confirmation" -reviewer "$reviewer" -reason "$reason"
go run ./cmd/review check -db "$db" -account "$account" -file "$book"
```

`check` returns a nonzero exit code if a valid current approval is missing.
It rechecks the evidence, expiry dates and local files. Changes to any
metadata bytes, including formatting, require a new preview. Every approval
binds the account, candidate, evidence and asset fingerprints. Confirmation
also binds the latest decision ID so an old command cannot undo a revocation.
Check again at the time of any future use. This release has no Shared publisher.

## Inspect or revoke an approval

Use the stable candidate ID and the latest approval event ID from `history`.
Revocation still works after the files have moved or changed.

```sh
go run ./cmd/review history -db "$db" -account "$account" -id "$candidate_id"
go run ./cmd/review revoke -db "$db" -account "$account" -id "$candidate_id" \
  -event "$event_id" -reviewer "$reviewer" -reason "$reason"
```

SQLite retains each decision, UTC time, reviewer, reason and reviewed proposal
in append-only history, newest first. The dashboard exposes no candidate
approval controls. Protect the database and its backups like the source evidence.
