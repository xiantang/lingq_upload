# Project Gutenberg discovery

The adapter reads public metadata and keeps each candidate private. It
never downloads book files or grants redistribution rights. Project
Gutenberg's [robot access policy](https://www.gutenberg.org/policy/robot_access.html)
reserves website browsing for people. Automated requests use only its
[machine-readable OPDS and RDF catalogs](https://www.gutenberg.org/ebooks/offline_catalogs.html).

## Fetch popular editions

```sh
go run ./cmd/discover gutenberg -limit 5
```

The [OPDS listing](https://www.gutenberg.org/ebooks/search.opds/?sort_order=downloads)
is sorted by download popularity. Rank is the position in that feed. The
adapter reads available counts from OPDS edition records. It leaves the
measurement window unknown because the feed does not specify one. Keep
these observations separate from the dated Top 100 charts.

Use a daily refresh at most and reuse the stored result between runs. This
is a recommended local cadence. Requests run sequentially at least two
seconds apart. Online discovery defaults to five books. A full 100-book
run can take over seven minutes with pagination and two metadata requests
per edition. On HTTP 429 or other service failures the run stops without
saving a partial batch. Wait before trying again. Missing edition records
(HTTP 404) leave the corresponding metadata unknown.

## Import an exact Top 100 chart

Open the [Top 100 page](https://www.gutenberg.org/browse/scores/top) in a
browser and save its HTML. Choose the yesterday, seven-day or thirty-day
book chart with `-days 1`, `-days 7` or `-days 30`. The following example
imports up to 100 books with no network access.

```sh
go run ./cmd/discover gutenberg -file top.html -days 7 -offline -db .lingq/analytics.sqlite
```

Omit `-db` to print JSON without storing it. The saved chart's file
modification time supplies the observation time. Use `-retrieved` with
the actual RFC3339 retrieval time if the file has moved or been edited.
The timestamp describes when the page was observed. It does not establish
the chart's exact end time. A repeated book ID keeps its first position,
and later ranks retain their original values. Unknown counts remain
absent. A reported zero stays zero.

Omit `-offline` and specify `-limit 100` to enrich the saved chart from
the per-edition RDF catalog. This keeps the original `retrieved_at` and
records the later catalog lookup in `enriched_at`. The chart supplies rank and count even when
a catalog's own download total differs. The publisher's release date
belongs to the Gutenberg edition. The original print date stays unknown.
Available EPUB and plain-text links come from catalog records. Verify the
edition and authors before matching recordings, particularly for saved
charts where author names are inferred from link labels.
An `unverified_title_or_author` warning indicates that the feed or chart
byline could not be confirmed with structured creator names. Multiple
`by` separators leave the chart label intact until a catalog record
identifies the authors. Compressed text archives are skipped.

Run the synthetic offline adapter tests with
`go test ./internal/discovery -run Gutenberg`.
