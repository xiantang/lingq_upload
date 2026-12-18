# Discover Storybooks Canada

Collect the English story catalog, including title, author, narrator,
illustrator, publisher reading level, full-story MP3 link and story-specific
Creative Commons license link. This command fetches only the index and story
HTML pages. The dashboard handles media preparation separately.

```sh
# Preview up to 40 stories (the default), without saving.
go run ./cmd/discover storybookscanada

# Save observations to an initialized discovery database.
go run ./cmd/discover storybookscanada -db .lingq/analytics.sqlite
go run ./cmd/discover list -source storybookscanada -db .lingq/analytics.sqlite
```

`-limit` accepts 1–100. Stories follow the provider's index order. It carries no popularity signal. Requests are spaced by at least one second after
each response. A failed request or malformed story aborts the batch before any
database import. Missing audio or a missing/unrecognized license is recorded as
unknown with a warning.

IDs preserve the four-digit story number, for example
`storybookscanada:en:0110`. Repeated imports of an identical saved snapshot are
idempotent. A new fetch appends a dated observation. For offline reuse, save the
JSON output and use `discover import -file snapshot.json -db ...`.

Open [Storybooks Canada in discovery](http://127.0.0.1:8765/discovery?state=graded&source=storybookscanada).
The source selector also supports English e-Reader or all graded readers.
Rows show source reading level, narration credits, the license declaration and
an audio link. Search includes narrators. Reading levels 1–5 are the publisher's
literacy levels. No CEFR mapping is assumed. NC and ND licenses are visibly marked as
restricted. Unknown licenses remain unknown.

License declarations are source observations. They never set publication
permission, quality, CEFR, popularity or a completed LingQ duplicate check.
Stories appear in weekly changes outside the Gutenberg/LibriVox rankings.
Refresh the source catalog manually with the command above. The optional
[duplicate timer](launchd.md#schedule-public-duplicate-checks) checks saved titles against LingQ. The existing schedule is unchanged.
See [source information](https://storybookscanada.ca/about/source/).

## Prepare one story for private study

With [dashboard uploads enabled](../docs/launchd.md#enable-course-uploads),
select **上传课程** beside an English story. Opening the preview reads local
data only. **准备课时** downloads the story page and full English narration.
The worker checks the catalog identity, level, credits, audio and license links
against that page. It extracts the English text in page order, excludes
translations and illustrations, and pairs it with the original recording.
The title becomes the heading of the single lesson. The course description
preserves the source, author, narrator and license. The uploader defaults to
Beginner 1 in LingQ independently of the publisher's reading level.

Check the text source and listen before confirming the private upload.
The dashboard cannot establish word-for-word alignment. A missing license,
narrator or recording blocks preparation. A duplicate or incomplete LingQ
search blocks submission. The exact English story number identifies the book
directory and private upload history, even when other sources use the same
title. Use discovery to create that directory. Flat browser uploads cannot
preserve the folder identity. No story is shared by this action.
