# Candidate metadata

Keep using the book's `metadata.json`. The uploader still reads the top-level
`title`, `author`, `description`, `level`, `tags` and `source` fields. Add a
`candidate` object to track one proposed combination of edition and recording.
The following document is enough to start a private draft.

```json
{
  "title": "The Lantern",
  "candidate": {
    "version": 1,
    "id": "lantern-2",
    "visibility": "private"
  }
}
```

`candidate.Parse(data)` validates a single UTF-8 JSON document offline. It
requires a nonblank title. The optional candidate needs a version, stable ID
and intended visibility (`private` or `shared`). IDs start with an ASCII letter
or digit, allow letters, digits, periods, underscores, colons and hyphens,
exclude consecutive periods and have a maximum length of 128 characters.
Keep the ID stable across title edits. Give a different edition or recording
its own ID. Parsing never grants permission or sends a request to LingQ.

## Record observations

| Field inside `candidate` | What to record |
| --- | --- |
| `work` | Original `title`, ordered `authors`, `language` and `published_on` |
| `edition` | Edition title, language, publication date, `epub_url` and `txt_url` |
| `recording` | Audio title, language, publication date, `narrators`, `duration_seconds` and `chapters` |
| `recording.chapters[]` | Strictly increasing, one-based `position`, `title`, `duration_seconds` and `mp3_url`. Partial lists may skip positions. |
| `source_ids` | Provider IDs as strings under `gutenberg`, `librivox` and `internet_archive` |
| `popularity[]` | `source`, `metric`, `observed_on`, optional positive `window_days` and nonnegative integer `value` |
| `cefr` | Estimated inclusive `min` and `max`, A1 through C2 |
| `quality` | Independent integer `text` and `audio` scores from 0 to 100 |

Use language codes such as `en` or `en-GB`. Use calendar dates in
`YYYY-MM-DD` format. Publication dates also accept a year alone. Omit
unknown scores, durations and counts. Explicit zeroes survive parsing.
An omitted observation window leaves its length unspecified. Compare
counts only when their sources, metrics and time windows are comparable.

## Record review evidence

- List target `territories` as unique uppercase [ISO 3166-1 alpha-2 codes](https://data.iana.org/time-zones/tzdb/iso3166.tab).
  Unknown or placeholder codes block validation.
- In `catalog`, record a manual LingQ search with `status` (`unknown`, `clear`,
  `possible` or `duplicate`), `query`, `checked_on`, `reviewer`, `notes` and
  any `matches`. Leave coverage unknown until someone checks.
- In `assets`, review `text`, `edition`, `translation`, `audio` and `cover`
  separately. Bind each evidence entry to the asset's SHA-256 and record
  terms, URL, territories, review date, reviewer, commercial redistribution
  permission, attribution decision and any required credit or expiry date.
  Record a reviewed exclusion for an absent translation or cover.
- Record the platform review separately in `policy`. Missing permission
  stays unknown. See [approval checks](approvals.md) for local file binding
  and review requirements.

Keep these files private. Use absolute HTTP or HTTPS references without
credentials, queries or fragments. The parser rejects duplicate keys and
unknown or miscapitalized fields within `candidate`. It accepts unrelated
top-level provider fields but does not retain them in the typed document.

## Test locally

Run `go test ./internal/candidate` from the repository root. The
[legacy](../internal/candidate/testdata/legacy.json),
[partial](../internal/candidate/testdata/partial.json) and
[complete](../internal/candidate/testdata/complete.json) examples use
fictional records. The complete fixture reuses the digest of the six bytes
`sample` for several assets to simplify offline tests. Replace every example
reference, digest and review with evidence for the actual materials.
