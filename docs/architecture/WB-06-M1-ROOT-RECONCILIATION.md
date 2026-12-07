# WB-06 M1: durable root reconciliation (first slice)

Owner approved independent backend reconciliation plus IMG-01A/B in parallel on 2026-12-07.

Migration 0037 introduces a per-owner/merchant Legacy-root work queue with identity FK, RLS, bounded atomic claims, expired lease recovery, fencing generation and persistent cooldown. Seed is idempotent, only unresolved canonical Legacy roots, no product modification. Queue state is scheduling data only; no negative observation grants import.

This slice does not start a background worker or call live APIs. The current fail-closed preflight remains unchanged. Next: official root read with auth proof, atomic positive claim attachment to the existing product with store-lock / lease fencing, conflict recording, negative observations and freshness protocol, background scheduling, then multi-window / actual PG restart / large Family tests. Do not remove full-root proof gate until an approved consistency protocol can handle large all-negative histories without silent duplicates. The 700 GET path is not the final architecture.

Image branch reserves 0038 separately. Both PRs may change migrations.go: integrate in numeric order with each embed and Apply once; recheck open PRs and main before merge. No production migration, route, or auto-publication.

## Independent positive root worker (second slice)

One claimed root now runs the same official migration and Family checks outside a transaction, bounded to 200 GETs / 90s / 16 MiB. Positive evidence is sealed, store authorization and lease are rechecked, canonical/alias claims are attached to the existing Legacy product using the shared identity transaction, and migrated queue state is written in that transaction. No OwnProduct creation or mutation. Other roots need not fit that read budget. A collision rolls back all claims and records a conflict under the same live lease and revalidated authorization. Negative observations are scheduled for recheck only, never import authorization. Durable Retry-After is retained and blocks new root claims for that merchant; queue UUID plus generation prevents stale writes after delete/recreate. Migration 0037 is still Draft and never applied to production; its DDL is extended in place.

HTTP+PG tests exercise one positive root among 101 unresolved roots, negative, 429, conflict and authorization change. This is an internal one-root worker entry, not a started scheduler, multi-window/full all-negative consistency solution, or resumable single large-Family reader. Existing synchronous import proof gate remains. Next: bounded scheduler lifecycle and cancellation, multi-root cumulative progress/restart, finalized negative-evidence contract and segmented Family read. No external provider requests or product/publication endpoints.

## Bounded pass and regression follow-up

A caller can run at most eight due roots per 90-second pass, seeding once. Each root commits independently; a later failure or cancellation cannot roll back completed roots. Added deterministic root priority in HTTP tests, 101 explicit negative observations over multiple Service instances (202 cumulative GETs), 429 blocking unrelated roots of the merchant, lease expiry rollback and delete/recreate ABA fencing. Negative observations remain unusable as final import authorization. No production scheduler is registered. Positive progress across many distinct large migrated Families and actual scheduler/PG restart are still required, as is the final consistency protocol for large negative sets.
