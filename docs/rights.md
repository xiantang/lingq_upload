# Review existing LingQ courses

The private register covers every course marked Shared and every course with
at least one Shared lesson in the [latest complete English catalog](analytics.md).
A private course with a Shared lesson still needs review. Courses missing from
that snapshot are outside the report. Older reviews remain in the database.

## Export and edit locally

Keep the database, exports, evidence and backups private. From the repository
root, export to a fresh owner-only file.

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/analytics rights -db "$db" > .lingq/rights.json
```

Check `account_id`, `as_of` and each course ID before editing. Keep the course
`scope` and each asset's `revision` unchanged. Edit the full export or keep only
the courses and assets you want to update. Each supplied asset replaces its
previous record. Omitted assets keep their records. Only unverified entries
may omit `scope`. This fictional entry records a source while the recording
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
chapter position. View changes and the order of rows in a snapshot have no
effect. A change in scope returns earlier reviews to `unverified` and retains
their evidence for inspection. Reviews made before scope tracking also need
rechecking. Export again and explicitly review each affected asset.

The register cannot validate the evidence or detect a replacement file that
leaves all tracked metadata unchanged. Revisit permissions when materials or
license terms change, even if the report still shows a cleared course.
