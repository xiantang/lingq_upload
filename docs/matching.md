# Match Gutenberg editions to LibriVox recordings

Save a private JSON report using the current observations in the [discovery database](discovery-storage.md).

```sh
umask 077
db=.lingq/analytics.sqlite
go run ./cmd/discover match -db "$db" > .lingq/matches.json
```

Each result contains `edition_id`, `recording_id`, `confidence`, `reasons`
and `review`. Results sort by edition ID and then recording ID. Alternate
readings stay separate. A new report reflects the latest provider records.
Keep dated copies to compare decisions across refreshes.

## How the matcher chooses candidates

1. An explicit Gutenberg text link from LibriVox takes priority, followed
   by the stored Gutenberg source ID. A missing referenced edition yields
   no pair until that edition has been imported. Conflicting IDs require review.
2. Without a reference, the matcher considers editions with the same
   normalized title. It drops pairs with conflicting known authors.
3. The comparison ignores case and punctuation, removes apostrophes, and
   reads `&` as `and`. It compares complete author lists after converting
   `Last, First` to `First Last` and sorting. It compares the primary language
   codes of the edition and recording. The matcher recognizes the title
   “Sir” before a full name and parenthetical expansions that agree with
   the displayed initials. For an explicit Gutenberg reference between
   English records, it also recognizes an omitted leading “A”, “An” or “The”
   in the LibriVox title. A LibriVox suffix such as
   `(version 3)` identifies another reading.
4. Other trailing parenthetical or bracketed notes and `and Other Stories`
   may yield the same base title. These pairs require review. The matcher
   checks titles, descriptions and tags for common English markers of
   translations, abridgments, collections, volumes and adaptations.

| Confidence | Meaning | Review |
| --- | --- | --- |
| High | Explicit Gutenberg reference, matching title, known authors and language, no detected conflicts | No matching review required |
| Medium | Matching metadata without a Gutenberg reference | Required |
| Low | Conflicting, incomplete or ambiguous evidence, including edition notes or repeated provider IDs | Required |

A reviewer can inspect each provider record with `discover history -db "$db" -id ID`
using its candidate ID. Compare translator credits, edition details, chapter
order and the actual spoken words. The matcher uses catalog metadata only.
Spelling differences can hide a pairing and the catalog can omit an edition change.
A high-confidence match still needs [rights and approval checks](approvals.md).

Run the synthetic tests with `go test ./internal/discovery -run Matches`.
