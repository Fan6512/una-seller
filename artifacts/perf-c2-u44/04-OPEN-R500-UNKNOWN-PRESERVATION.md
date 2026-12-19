# WH-PERF open_r500 UNKNOWN evidence preservation

Original failing run: https://github.com/Fan6512/una-seller/actions/runs/50452428847
Job: https://github.com/Fan6512/una-seller/actions/runs/50452428847/job/155673393957
Original tested PR HEAD: da0ad8b137047d24f29e613aaeba2820a4e27397
Actual workflow merge checkout: 68367960c4d0491776dfc127bf3accde1602416d

## Original outcome (immutable)

- Test: TestNotificationPostgresPerformanceTraffic/open_r500
- Scheduled/sent: 1000/1000
- HTTP 200: 286
- HTTP 503: 714
- persistence_unresolved: 8
- pre_enqueue_503: 706
- client drops: 0
- Peak client inflight: 10
- All eight original outcomes remain UNKNOWN.

## Per-request identities and fenced readback

| Request | Topic | Resource | Fenced receipt present |
|---:|---|---:|---|
| 61 | marketplace_shipments | 3000061 | yes |
| 62 | marketplace_shipments | 3000062 | no |
| 63 | marketplace_shipments | 3000063 | no |
| 64 | marketplace_shipments | 3000064 | no |
| 65 | marketplace_shipments | 3000065 | no |
| 66 | marketplace_shipments | 3000066 | no |
| 67 | marketplace_shipments | 3000067 | no |
| 125 | marketplace_orders | 3000125 | no |

The exact event-key hashes and full synthetic identities are retained in the original Actions job log (see link above). No request is replayed and no original outcome is reclassified.

## What the original log does and does not prove

- All eight are logged as stage=untraced, backend unavailable, error=deadline, phases unavailable.
- The one present receipt proves event data exists at the fenced readback, not that the original client received a successful commit acknowledgement.
- The seven absent receipts prove absence at that fenced snapshot only, not an affirmative rollback response.
- No per-attempt transaction PID or COMMIT response evidence was captured for this untraced open_r500 arm.

## Diagnostic plan

A separate opt-in test case open_r500_traced is gated by WH_PERF_R500_DIAGNOSTIC=1. It uses the same 500 rps / 32 client slots / 1000 request shape, installs the existing test-only pgx query tracer, and records per-request stage, backend PID and acquire/begin/admission/receipt/commit phase timings. It is run in a separate focused workflow, not by rerunning the full WH-PERF suite.

This diagnostic instrumentation is test-only. It does not change production receiver code, ACK deadline, receiver slots, or pool sizing. Tracing may perturb timing; a non-reproduction is therefore not proof that the original event was spurious. The diagnostic's purpose is to identify which transaction phase owns any reproduced UNKNOWN, not to retroactively reclassify the original eight.
