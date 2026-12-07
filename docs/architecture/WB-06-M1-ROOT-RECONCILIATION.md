# WB-06 M1: durable root reconciliation (first slice)

Owner approved independent backend reconciliation plus IMG-01A/B in parallel on 2026-12-07.

Migration 0037 introduces a per-owner/merchant Legacy-root work queue with identity FK, RLS, bounded atomic claims, expired lease recovery, fencing generation and persistent cooldown. Seed is idempotent, only unresolved canonical Legacy roots, no product modification. Queue state is scheduling data only; no negative observation grants import.

This slice does not start a background worker or call live APIs. The current fail-closed preflight remains unchanged. Next: official root read with auth proof, atomic positive claim attachment to the existing product with store-lock / lease fencing, conflict recording, negative observations and freshness protocol, background scheduling, then multi-window / actual PG restart / large Family tests. Do not remove full-root proof gate until an approved consistency protocol can handle large all-negative histories without silent duplicates. The 700 GET path is not the final architecture.

Image branch reserves 0038 separately. Both PRs may change migrations.go: integrate in numeric order with each embed and Apply once; recheck open PRs and main before merge. No production migration, route, or auto-publication.
