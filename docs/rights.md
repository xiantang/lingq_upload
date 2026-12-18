# Review existing LingQ courses

The private register covers every course marked Shared and every course with
at least one Shared lesson in the [latest complete English catalog](analytics.md).
A private course with a Shared lesson still needs review. Courses missing from
that snapshot are outside the report. Older reviews remain in the database.

## Inspect evidence and decisions

On the [private dashboard](../web/README.md), open **版权审核** and follow
**证据与审核历史** for a course. The detail page at `/reviews/{id}` shows
the five assets, source and evidence references, attribution, territories,
reviewer, missing requirements and earlier decisions. The course library
also links to this page for courses that have since become private.

The page is read-only. Update the local register using the commands below.
Reviewing a course never approves publication or starts an upload. The course
list and dashboard API omit private evidence. Anyone with dashboard access
can read the detail page, including users on an authorized remote device.
Use short references to evidence kept privately. Keep credentials, signed
URLs, file paths and personal contact details out of the register.

History is append-only. Each changed asset adds a record with its import
time, displayed in Singapore time. Replaying the same review adds no record.
The supplied review date remains separate. For reviews saved before history
tracking, the migration preserves the last known decision for each asset
and leaves the import time unknown. It cannot recover overwritten decisions.

## Export and edit locally

Keep the database, exports, evidence and backups private. From the repository
root, export to a fresh owner-only file.

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/analytics rights -db "$db" > .lingq/rights.json
```

### Review a private or external course before sharing

Use the same `-course` ID on export and import to review a single course
in the latest complete English catalog. Replace `42` with its LingQ course
ID. Run the export first, then check the account and edit the five asset
records as described below.

```sh
go run ./cmd/analytics rights -db "$db" -course 42 > .lingq/course-42.json
```

After reviewing the evidence, save your decisions locally.

```sh
go run ./cmd/analytics review-rights -db "$db" -course 42 -file .lingq/course-42.json
go run ./cmd/analytics rights -db "$db" -course 42 > .lingq/course-42-checked.json
```

The file must contain exactly that course and its exported `scope`, even for
an unverified note. The default audit still covers only shared courses and
courses with shared lessons. Importing decisions leaves visibility unchanged.
After a visibility change appears in a snapshot, export the new scope and
review it before any further sharing.

### Edit the asset records

Check `account_id`, `as_of` and each course ID before editing. Keep the course
`scope` and each asset's `revision` unchanged. Edit the full export or keep only
the courses and assets you want to update. Each supplied asset replaces its
previous record. Omitted assets keep their records. Only unverified entries
in the default audit may omit `scope`. This fictional entry records a source while the recording
permission remains unknown.

```json
{
  "account_id": 1,
  "courses": [
    {
      "id": 42,
      "assets": [
        {"asset": "audio", "source": "Example reader, recording 3", "decision": "unverified"}
      ]
    }
  ]
}
```

For each course, review the original `text`, specific `edition`, `translation`,
`audio` and `cover`. Check all shared lessons and versions. Keep the asset
`unverified` until you have evidence for the entire scope. A source name or
existing public listing alone leaves it unverified.

- Use `cleared` when you have verified permission for commercial redistribution
  on LingQ in all intended territories. Check attribution and platform terms.
- Use `restricted` for an identified restriction. Pause sharing and obtain
  permission, remove the asset or replace it.
- Use `not_applicable` only for an absent asset. Document how you verified
  its absence. Text always requires review.

Each of those three decisions requires a specific `source`, private `evidence`
such as a reference to the permission record, a nonempty `territories` list
such as `["SG", "US"]`, a `reviewer` and a `review_date` in `YYYY-MM-DD` format.
Use consistent territory names and include every intended distribution region.
Use the optional `attribution` field for the credit line or attribution terms.
A blank field means no attribution has been recorded. Check the source terms
before clearing the asset. Changing the credit line creates a new revision.

## Apply and check

```sh
go run ./cmd/analytics review-rights -db "$db" -file .lingq/rights.json
go run ./cmd/analytics rights -db "$db" > .lingq/rights-checked.json
```

Use the fresh export for subsequent edits. A conflicting revision, stale course
scope, invalid entry or course outside the current inventory rejects the entire file.
Re-export and reapply your edits. Replaying the same file is safe.

`reviewed_assets / total_assets` measures review coverage, including documented
restrictions and omissions. Each course contributes five assets. A restriction
takes precedence, and any missing review or differing territory list keeps an
otherwise unrestricted course pending. The report recomputes course decisions
and suggested actions from the asset records. Both commands operate locally and
leave LingQ visibility unchanged.

The course scope covers the account and course IDs, title, visibility, remote
date and every lesson's ID, title, visibility, remote date, audio duration and
chapter position. Where available, the scope also covers recorded SHA-256
fingerprints of EPUB, text, audio and cover files, keyed by upload attempt,
position and material type. Adding another linked attempt with fingerprints
also changes the scope. View counts, filenames and the order of rows in a
snapshot have no effect. Courses without recorded fingerprints retain their
existing scope. A change in scope returns earlier reviews to `unverified` and retains
their evidence for inspection. Reviews made before scope tracking also need
rechecking. Export again and explicitly review each affected asset.

The register does not verify evidence or reread files during review. It
cannot detect replacements that leave the recorded fingerprints and catalog
metadata unchanged. Revisit permissions when materials or
license terms change, even if the report still shows a cleared course.
