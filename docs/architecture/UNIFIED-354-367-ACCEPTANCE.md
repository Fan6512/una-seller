# Unified candidate: store, product and operations changes (#354–367)

This is an integration candidate, not a release. The original pull requests remain
the provenance for each change. Baseline: `34778b10`. The integration keeps
`#304` and `#334` out of scope.

| PR | Source HEAD | Integrated scope |
|---|---|---|
| #354 | e409c74f | Store unbind/recovery, default off; migration 0060 |
| #355 | 2f6dd779 | U4.2/U4.4 test-model budget checks; no production timeout change |
| #356 | 5975b696 | Documented 1688 buyer authorization prerequisites |
| #357 | 78a2704c | Isolated HXY order-read contract; no production transport |
| #358 | 1f0a7fbf | Read-only copy readiness and original-request receipt lookup |
| #359 | 04ff0a69 | Permanent numeric product numbers and reversible archive; migration 0061 |
| #360 | 903fd3e4 | Local crop, resize and export |
| #361 | fbe0a028 | Historical Catalog identity; not live competition |
| #362 | 4e989ed7 | Excel export and import preview; no apply |
| #363 | b3924d96 | Local simple-background removal and PNG export |
| #364 | 355399f2 | Adoption of existing AI-group batch candidates |
| #365 | 606a3930 | Local, read-only finance report with source and coverage labels |
| #366 | 9477f5b9 | Session-scoped, bounded public thumbnail cache |
| #367 | 3830a497 | Read-only historical listing metrics from verified local evidence |

## Integration checks

- Apply the standard migrator to an isolated PostgreSQL 17 DB with two stores,
  a product and a durable publication recorded on schema 0059. Run 0060 before
  0061. Retain both historical-snapshot assertions: old store rows must acquire
  NULL archive fields; product IDs, numbers, and allocator state must survive replay.
- `TestJointStoreAndProductUpgrade` drives actual service code with synthetic
  data. Verify the archived product's original number/history and refusal of new
  publication; unbinding one store must not hide the other. A fresh OAuth grant
  through a loopback fake provider restores only that owner's original shop UUID
  with operations disabled and read-only protection intact. No real platform
  requests, credentials, listing, or migration are involved.
- Validate aggregate and single-shop finances separately. A deliberately
  unbound store is outside the active set; an ordinary disconnected or unverified
  store is not a license to present an apparently complete multi-store total.
- Preserve both image tools' visual/browser checks and all workbook and history
  selectors. Closing either editor must not release a physical decode/encode
  while its underlying promise is still running. Reopening the other tool must
  not overlap physical work or accept a stale result.
- Keep the original failing runs: [#357 U4.4 600ms](https://github.com/Fan6512/una-seller/actions/runs/52042198102)
  and [#359 notification ACK](https://github.com/Fan6512/una-seller/actions/runs/52047995379).
  These are different tests. For the latter, 6 of 96 distinct synthetic requests
  returned 503 at concurrency 6. An observation after the response is not a
  successful acknowledgment. No blind resend, retry, time-budget increase, or
  production concurrency change. A passing local run is not proof of the
  original Linux cause.

## Release holds

Keep unbind and worker controls at their existing defaults; no production
migration, API/worker restart, deployment, signing, OTA or real provider call.
Native WebView2/WKWebView, actual store authorization, first listing and live
1688/HXY order validation remain separate acceptance steps. XLSX preview is not
an approved bulk edit. Image tools do not publish or upload originals. Read-only
finance totals, historical market evidence and manual procurement data do not
constitute official settlement, confirmed shipment, or permission to publish.
