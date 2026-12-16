# Candidate eligibility

Run `candidate.Evaluate(c, now)` on a [candidate](candidate.md) before
ranking it. The function checks the evidence people recorded. It makes no
network requests, reads no files and cannot decide whether a license applies.
A reviewer must verify the terms, the materials and the distribution scope.
Eligibility alone never authorizes sharing.

## Review the proposed distribution

1. Use a version 1 candidate with a stable ID. List every target in
   `territories` using unique two-letter uppercase codes. An empty list blocks
   eligibility. Every evidence record and the platform review must individually
   cover all targets. A review covering `["SG", "US"]` covers an SG-only
   proposal. A US-only declaration cannot clear an SG proposal.
2. Include one asset each for `text`, `edition`, `translation`, `audio` and
   `cover`. Record the lowercase 64-character `sha256` of each used asset.
   Every entry in its nonempty `evidence` array must reference the same digest.
3. For every evidence entry, record `commercial_redistribution: true` and an
   explicit boolean `attribution_required`. Supply the exact public credit
   in `attribution` when required. Missing decisions, denied permission and
   conflicting attribution requirements block the asset.
4. Record a separate `policy` review of LingQ sharing with `allowed: true`.
   Both the policy and each evidence entry need a `reviewer`, `reviewed_on`,
   `territories`, documented `terms` and an HTTP or HTTPS `url` without
   credentials, query or fragment. Keep private notes out of credit lines.

Use `YYYY-MM-DD` dates. Reviews cannot be future-dated. If terms expire, set
`expires_on` to the last valid day. The evaluator uses Singapore calendar
days (UTC+08). A review expiring on July 1 blocks eligibility at midnight
on July 2.

Only an unused translation or cover can have an exclusion. Give a reason,
reviewer and review date. Omit the path, track list, digest and evidence.
For example, a fictional review of an untranslated edition might contain
the following asset.

```json
{
  "kind": "translation",
  "exclusion": "This edition uses the original English text.",
  "reviewer": "Sample reviewer",
  "reviewed_on": "2026-07-01"
}
```

## Read the decision

- `eligible` is true only when all checks pass. A popularity score cannot
  override a failed check.
- `reasons` lists blockers by asset, evidence number or platform policy.
- `attribution` contains distinct credit lines from assets that individually
  passed, in the asset order above. A blocked candidate can still have credits.

Reevaluate when the candidate, evidence, target markets or date changes.
Local file verification, catalog comparison, intended visibility and human
approval are separate [approval checks](approvals.md).

Run `go test ./internal/candidate -run 'Eligibility|DecisionJSON'` for the
offline examples of missing, conflicting, changed and expired evidence.
