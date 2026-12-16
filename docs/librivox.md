# Find English recordings on LibriVox

Search by the beginning of a title. This example returns up to three
English recordings and writes the observations to the private database.

```sh
go run ./cmd/discover librivox -title Alice -limit 3 -db .lingq/analytics.sqlite
go run ./cmd/discover list -source librivox -db .lingq/analytics.sqlite
```

Omit `-db` from the search to print the JSON without saving it. The default
limit is 10 English projects. Choose a value from 1 through 100. The
catalog often omits leading articles. For example, use `-title "Time Machine"`
for *The Time Machine* and `-title "Secret Garden"` for *The Secret Garden*.

The [LibriVox API](https://librivox.org/api/info/) supports a title prefix
with `^`. The command adds the prefix marker, requests extended JSON in
ascending project ID order and filters for English locally. It reads up
to ten source projects per page and waits one second between requests.
Offsets count all projects returned by the service, including other
languages. A search stops at 50 pages. Narrow the title prefix if it hits
this bound. A repeated full page or HTTP failure, including throttling,
stops the search before any partial batch is saved. A search with no
matches produces an empty array.

## Inspect a result

- Each project keeps its own `librivox:<id>` identifier. Alternate readings,
  abridgments and same-title projects stay separate. A Gutenberg ID extracted
  from a text link is a clue for edition matching. No edition is automatically
  approved or merged.
- `source_url` identifies the catalog project. `text_url` records a safe
  source-text link when present. The search uses only the catalog API.
  It never fetches linked text or audio. Links containing credentials or
  query parameters are omitted.
- In `metadata.candidate`, inspect `work.authors`, `recording.narrators`,
  `recording.duration_seconds` and `recording.chapters`. The narration
  language is English. The original work's language remains unknown.
  An Archive identifier can come from the project or a track link.
- Check `expected_sections` against the chapter list. A missing or repeated
  position, an absent MP3 link, or a count mismatch triggers
  `incomplete_sections`. Existing positions are preserved across gaps.
  Missing durations remain unknown. A missing title gets a project-ID label
  and a `missing_title` warning.

All discoveries start as private proposals with no rights decisions.
Follow the [review workflow](approvals.md) before considering distribution.
Run `go test -race ./internal/discovery -run LibriVox` to exercise the
adapter using local HTTP fixtures.
