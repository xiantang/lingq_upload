# Estimate the difficulty of an English passage

Choose representative UTF-8 plain text from the exact edition under review.
Exclude title pages, publisher notices and tables of contents. The local
command reads regular files up to 32 MiB and writes JSON to stdout. Keep
results private as they may contain example words and review details.

```sh
umask 077
go run ./cmd/difficulty -text passage.txt
```

The report shows the estimated CEFR range, confidence, counts, flags and up
to three distinct examples of long words, connectors or archaic terms in
reading order. It omits examples longer than 18 letters. The example list
can be empty for simple prose. `text_sha256` covers every byte of the input,
including line endings.

## Use the result in a ranking

Create a [pair draft](ranking.md#review-one-pair) first. Choose a fresh
output path each time. Shell redirection truncates an existing file before
the program starts.

```sh
go run ./cmd/difficulty -text passage.txt -draft .lingq/pair.json > .lingq/estimated.json
go run ./cmd/discover rank -db .lingq/analytics.sqlite -review .lingq/estimated.json
```

The copy has the effective range in `candidate.cefr` and the full assessment
in the top-level `difficulty` object. Ranking reads only the range. Leave out
an unreliable estimate until someone checks it. Replacing any existing
assessment or range requires an explicit reviewed override. The original
`difficulty.text_sha256`, any earlier override digest and the new review
must all match the selected passage. For a different passage or a draft
with a range but no digest, start from a fresh unassessed draft. A rerun
without an override leaves earlier decisions intact and emits no draft.
A metadata change requires a new [approval review](approvals.md).
This command has no network, database or publication step.

## Record a human judgment

Read the passage before checking the estimate. Review a later chapter too
if the opening is mostly dialogue. Save the decision in a local JSON file.
Replace the example fields below with the actual reviewer, rationale,
Singapore calendar date and input digest. The digest must match and the
date cannot be in the future.

```json
{
  "text_sha256": "replace with the 64 lowercase hexadecimal characters from the report",
  "min": "B1",
  "max": "B2",
  "reviewer": "example-reviewer",
  "reviewed_on": "2026-01-02",
  "reason": "The characters use idioms that the short sentences conceal."
}
```

```sh
go run ./cmd/difficulty -text passage.txt -override .lingq/judgment.json \
  -draft .lingq/estimated.json > .lingq/reviewed.json
```

The output retains the original rule result under `estimate`, records the
human judgment under `override` and uses that judgment for `cefr`. Reviewers
are self-reported. Keep earlier files for history and check that the text
belongs to the selected edition.

## Reproduce the english-v1 rules

Sample the first 2,000 words or all available words if shorter. Count Latin
letter sequences with internal apostrophes as words. Split hyphenated terms.
A period, question mark, exclamation mark or ellipsis ends a sentence. Count
a final unfinished sentence once and ignore empty fragments.

| Signal | Points |
| --- | --- |
| Mean words per sentence | Add one for each threshold exceeded, 8, 15 and 23 |
| Words of at least eight letters | Add one for each share reached, 5%, 12% and 20% |
| Connectors | Add one when there is at least one per two sentences on average |
| Archaic markers | With two or more occurrences and a share of at least 1%, add two and raise the result to at least four |

The [word lists](../internal/difficulty/estimate.go) include connectors
such as *although* and *whereas* and older forms such as *thou* and
*whither*. The matching ignores case and counts repeated occurrences.

| Total | 0 | 1 | 2–3 | 4–5 | 6+ |
| --- | --- | --- | --- | --- | --- |
| Estimated range | A1–A2 | A2–B1 | B1–B2 | B2–C1 | C1–C2 |

Confidence is low below 100 words or five sentences. It is also low if at
least half the sentences have at most four words, measured over three or
more sentences. Otherwise it is moderate. Review flags for short turns,
dense vocabulary, long sentences and archaic language before relying on a
score. Confidence describes sample adequacy. These project rules have no
external calibration. Abbreviations can inflate sentence counts, familiar
long words can increase difficulty and short idioms may go undetected.
The command assumes English and cannot determine the language from text.

Run `go test -race ./internal/difficulty ./cmd/difficulty` for original
short passages, dialogue, archaic prose, synthetic judgments and override
checks. Independent human validation remains outstanding. The estimator
runs without an LLM. Any separate model assessment should be reviewed by a
person before entering a manual decision.
