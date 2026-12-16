# Internet Archive audiobook views

Start with a [saved LibriVox recording](librivox.md). Refresh one project by
its candidate ID and inspect the resulting private history.

```sh
db=.lingq/analytics.sqlite
go run ./cmd/discover archive -db "$db" -id librivox:200
go run ./cmd/discover history -db "$db" -id librivox:200
```

Use `-all` instead of `-id librivox:200` to refresh all saved recordings.
The command waits one second between lookups. Reuse the results between
daily refreshes. The Archive processes views daily. On throttling (HTTP
429), other service failures or malformed responses, the command stops
without committing a partial batch. Wait before trying again. See the
[automated access guidance](https://archive.org/developers/bots.html).

## What is measured

The [views summary API](https://archive.org/developers/views_api.html)
receives only the public Archive item ID from `source_ids.internet_archive`
or a consistent set of Archive chapter links. No title search, audio
download or LingQ request is involved. An [item view](https://archive.org/developers/views.html)
counts media engagement such as playback or a download, at most once
per user per day. It cannot show completed listens or LingQ demand.

Each observation has `source` set to `internet_archive` and `observed_on`
set to the UTC retrieval date. The response does not specify an exact
cutoff time for the measurement window.

| Summary field | Metric | Window in days | Use |
| --- | --- | --- | --- |
| `last_30day` | `views` | 30 | Audio popularity score |
| `last_7day` | `views` | 7 | Context only |
| `all_time` | `views_all_time` | Omitted | Lifetime context only |

An explicit zero counts only when `have_data` is true. When it is false,
the API's placeholder zeros become unknown values (`archive_no_data`).
Missing fields remain unknown (`archive_partial_data`). Missing or
conflicting item IDs skip the request (`archive_missing_id` or
`archive_conflicting_ids`). HTTP 404 gives `archive_not_found`.

Each successful refresh, including an unavailable result, appends a
[history record](discovery-storage.md). Its `retrieved_at` is the UTC
start of the refresh batch. The old LibriVox metadata keeps its
`catalog_retrieved_at`. The command prints the number of processed records.
No earlier Archive counts carry over. After refreshing a LibriVox
catalog entry, refresh its Archive views again before ranking.
