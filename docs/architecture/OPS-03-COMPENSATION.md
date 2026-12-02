# OPS-03 phase A — known-resource compensation (candidate)

Disabled by default. Same durable queue and shared GET coordination, no cursor mutation. At most eight hints per sweep, once per minute in the single approved API process. Paid known orders 30m, non-final known shipments 60m, deduplicated by shipment. Exact current mapping required, admission binds original store/owner/parent and suppresses outstanding jobs, recent receipts/dead letters, global/store cooldown or backlog >=32. 0018 records source separately. Internal compensation receipts are retained for two hours: this covers the longest 60-minute sweep cadence plus a dedupe buffer, while active/recent-dead jobs provide the separate 24-hour retry suppression. All non-compensation receipts retain seven days (currently official Webhook and missed-feed); future sources default to the same conservative seven-day window. No billing, procurement, historical scan or official writes.

Discovery of orders absent from the database remains pending: independent persisted search windows/cursor, overlap and bounded paging. Do not reuse the manual historical cursor. WH-06 missed-feed contract and coverage remain separate. Acceptance: tests, restart, queue contention, revoked scope, 429, source provenance, 30/60m boundaries and load with pool 6 before enable. Multi-process sweep budget is not yet supported (admission still deduplicates/caps backlog).

## 2026-11-26 acceptance

- PASS: bounded known-order/shipment sweep, 30/60 minute gate, inbox/job dedup, source provenance, store/child/site revalidation, shared read coordination suppression, 32-job backlog cap and new-process persistence. `TestCompensationCooldownBacklogAndRestart` covers cooldown, backlog and restart on PostgreSQL; existing `TestKnownResourceCompensation` covers 429 coordination, dedup and terminal shipment exclusion.
- FAIL: orders absent from the local database are never discovered, and there is no persisted search window/cursor with bounded paging or overlap. Manual priority is only the in-process foreground gate; it was not measured under concurrent compensation.
- NOT_RUN: real official search/GET budget, multi-process sweep, production 429, load at pool 6.

## Phase B — discovery of orders absent locally

One private checkpoint per app/owner/store/parent/site/child/logistic scope (0019), independent of manual sync. First scan covers roughly 24 hours; subsequent windows overlap 30 minutes and end two minutes behind current DB time; catch-up advances at most 24 hours/window. Use creation-time filtering and date_asc to reduce movement caused by order status changes; all statuses, no paid-only discovery. Official contract: https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/manage-orders-cbt . Exact CBT date filter and pagination behavior require live read-only acceptance. Offset pagination is not a provider snapshot: late indexing beyond overlap or changing results can still miss records; WH-06 missed-feed replay and manual historical sync remain necessary.

One page (3 pack envelopes, at most 120 IDs) per minute across the single process, persist exact IDs before draining up to 8 per tick. Already-local or durable active/recent-dead work covers a discovered ID; otherwise admit with compensation provenance and exact scope. Capacity/cooldown is NOT success. Advance page only after all IDs have durable outcomes; window only after final page. A crash between enqueue and cursor update replays the same IDs safely. No provider call under discovery transaction, no new worker system, no raw search payload, no manual cursor writes. Known-resource sweep still runs separately (up to 8 hints/minute); includes payment-pending status so a lost paid transition can be corrected. Max 16 new hints/minute across both sweeps, backlog gate 32, shared rate coordinator and single scheduler. Existing login health check remains; continuous server discovery does not depend on login. Desktop now reads the first idle order page's local cache every 30 seconds while visible; no official search, manual cursor reload, dialog interruption, or automatic image restart. Hidden window/settings, active search/pagination, busy action or dialog stop polling. Local errors retain the last visible snapshot. Windows/rapid-navigation UI acceptance is pending. Default disabled.

Limitations: malformed/unstable provider pages retain checkpoint (no automatic skip); monitor stuck windows before activation. Initial history older than 24h is manual sync territory. No guarantee of recovering events outside API retention/overlap. Current authorization and mapping checked before search and before admission/progress. A dead-letter remains an unresolved event, not a successful order sync.

If the provider reports total below the current offset, rewind the same fixed window to offset zero; retain the watermark. No other malformed response is interpreted as an empty page. Restart CI extends the original before/down/after fixture to include a partially drained discovery checkpoint.

## 2026-11-26 final acceptance update

- Prior PASS: b3930bc CI and local PG17 evidence. Follow-up replaces destructive
  deletion of foreign test stores with a fail-fast guard. Use a fresh isolated
  database, serial packages (`go test -p 1 ./...`), and never stop PostgreSQL
  during the full suite. New E2E candidate calls the actual search adapter,
  enables shared coordination, checks the search watermark at durable admission
  (not worker completion), forces a detail 503, and verifies retry/commit/delete.
- Shared queue follow-up: a distinct delivery creates a fresh generation budget
  without stealing an existing lease. A stale generation's terminal failure
  or exhausted lease cannot dead-letter the newer delivery. Real rate-limit
  cooldown remains effective; duplicate receipt does not reset attempts.
  No new migration or queue. New exact-HEAD CI and local PG verification pending.
- Desktop idle refresh reads only local SQL by source inspection; actual
  timed UI interactions and Windows acceptance remain NOT_RUN.
- NOT_RUN: live official `date_created.from/to`, `date_asc`, `offset`/`limit`
  and pack envelope checks. The stored access token expired at
  2026-11-25T23:10:46Z and refreshing it is out of scope; the endpoints and
  pack shape were only re-verified against documentation and the existing
  parser fixtures.

## 2026-11-26 fixture lifecycle follow-up

Exact HEAD 889cd8e CI 45750091142 failed five discovery guards; local clean PG17 reproduction confirms fixtures can leak even in serial suites. Source review identifies a concrete root cause in TestSharedOrderReadRequiresDatabase: closing the fixture pool to inject a database outage makes setupRefreshTest's later cleanup fail silently. Use a separate fault-injection pool and keep the fixture pool open. Refresh and HTTP listing fixture cleanup now reports errors and deletes only the generated owner’s data. Preserve non-destructive discovery guards, generation regression and stronger E2E. No runtime code or migration changes in this follow-up. Fresh exact-HEAD CI/full PG17 validation required; if additional fixture leaks are reported, fix their owner-scoped cleanup rather than clearing unrelated stores. Actual official search and Windows interaction remain NOT_RUN.
