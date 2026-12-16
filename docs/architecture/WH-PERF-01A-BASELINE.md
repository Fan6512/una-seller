# WH-PERF-01A — isolated performance baseline

> 2026-12-16 · relates to [WH-01 / #281](https://github.com/Fan6512/una-seller/issues/281) and [B3 / #284](https://github.com/Fan6512/una-seller/pull/284). Research/test-only; no production behavior change. Initial source baseline: `bfc2ccac43090e4f653d286fed880469593d64dd`.

## Status and boundaries

Owner authorized PERF-A and explicitly requested reuse of existing production measurements, no repeat production survey. Reuse [WH-01A controlled-audit receipt](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7763406075), [B1/B2 field receipt](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7764854743), prior REL-04A read-only preflight, and their controlled evidence. Production exact numbers and raw logs remain outside the repository. Record historic production revision and time window separately from candidate/CI measurements. No new production/API request, DB connection, replay, migration, deployment, configuration, subscription, token refresh, Worker activation or OTA. B–G and WH-01 release gates remain separate.

The earlier evidence confirms historical resource headroom, no backlog at snapshot time, and predominant rejected/disabled-topic traffic; it does not establish unique-event rate, peak valid-event rate, sustained Worker throughput, platform quota or current production performance. Where controlled measurements are unavailable to the reviewer, mark UNKNOWN, not zero; reuse existing reports if accessible, do not run new production probes to fill gaps. B3 counters are process-local and not a durable ledger.

## Source-derived constraints (not measured throughput)

| Constraint | Existing implementation | Implication |
|---|---|---|
| Inbox | 20,000 global receipts, official/missed feed 7 days; compensation 2 hours | 20,000 / 604,800 = 0.03307 new official receipts/s (about 1.98/min) at steady state in the all-official ideal-pruning case. Short bursts differ; mixed retention and prune lag alter the bound. |
| Jobs | Global 20,000 rows including dead rows; coalescing existing active resource at job capacity allowed if Inbox admits | Need distinct retained-receipt, active and dead budgets; never silently ACK when capacity prevents job creation. |
| Admission | One transaction advisory lock, four SQL/transaction phases, synchronous commit on, OFFSET 19,999 capacity probes | Measure before selecting index/counter/shard design; no removal of lock in A. |
| Receiver | 8 in-flight slots, 400 ms internal budget, provider 500 ms target | Saturation/503 vs successful durable throughput must be reported separately. |
| Worker | Single-flight, at most one claim per second per process | Not one completed job/s guarantee; API/handler duration, merge ratio, retries and shared limits matter. |
| Pruning | Up to 500 receipts and 500 old dead jobs per minute per maintenance tick | Ideal steady expiry service at most 8.33 rows/s for each; 10/s retained new receipts already exceeds that ideal if continuously expired. Retain dedupe semantics. |

## Fixed synthetic workload — initial A1

Use existing testDatabase guard (loopback dedicated test DB, ownership marker, fresh schema); no external network or platform handler. The independent workflow provisions disposable PostgreSQL 17, records exact checkout, Go/runner resources and runs three process-isolated rounds with the same 96 loopback HTTP requests, concurrency 6, two synthetic owners/stores with child mappings. Each process recreates its guarded database; subcases reuse the DB with fixture cleanup. This is a closed-loop short saturation sample, not open-loop constant-arrival or a sustained SLO test.

| Case | Initial retained receipts | Initial dead jobs | Expected |
|---|---:|---:|---|
| empty_distinct | 0 | 0 | 96 new, 96 active jobs |
| half_distinct | 10,000 | 0 | 96 new |
| near_full_distinct | 19,904 | 0 | 96 new, exactly at inbox cap |
| full_inbox_duplicate | 20,000 including 1 seeded live receipt | 0 | 96 duplicate ACKs, no new receipt or generation |
| full_inbox_new | 20,000 | 0 | 96 capacity 503s, no new receipt/job |
| full_dead_jobs_new | 0 | 20,000 | 96 capacity 503s, no new receipt/job |
| hot_resource | 0 | 0 | 96 new, 2 independent jobs, generation 48 each |

Record wall time, offered requests/s, confirmed new/s, HTTP200/503, new/duplicate deltas, P50/P95/P99/max, counts and generation. Record table/index sizes and EXPLAIN ANALYZE BUFFERS JSON for the two isolated OFFSET probes. Table sizes are physical high-water values in a reused test DB; do not treat them as compact per-row storage or a production estimate. Plans for standalone probes do not establish the full admission CTE execution plan. The main regression remains authoritative for ACK <500ms; A1 records observed timings and gates correctness, not a new latency SLO.

A1 gate: all 7 cases in each of 3 rounds, no skipped/failed cases, exact source checkout (or file-equivalent merge checkout), all requested diagnostic lines, zero receipt/job/generation mismatch, PG17, synchronous commit on. Standard go test without WH_PERF_01A=1 intentionally skips this expensive opt-in test; dedicated workflow must not skip. Normal repository CI and #284 main CI are separate.

## A2/A3 before declaring complete

- A2: use production-shaped synthetic 7-store/35-map fixture (no real IDs), core topic mix, varying duplicate/resource-coalescing ratios, open-loop fixed rates and bursts (10/100/s, progressively to saturation), concurrency 1/6/8/16+, pool metrics, per-phase acquisition/lock/SQL/commit histograms, whole admission SQL plans, worker coexistence and rejection path. Do not change receiver slots or worker pace to manufacture baseline; distinguish 503 from confirmed useful throughput. Record run seed, durations, resource utilization and at least 3 repetitions.
- A3: compact storage per row with fresh fixtures, WAL and cleanup capacity/disk headroom, mock-only Worker claim/completion and merge ratio, synthetic rate-limit/cooldown model; retain previous production evidence and mark real platform quota UNKNOWN if unsupported. Compare current query scan and lock waiting to decide B/C/D implementation. No live API probing.
- A complete requires evidence plus independent review, not merely successful A1 workflow; explicitly list gaps and whether B design can proceed.

## Absolute research targets and storage planning

All are proposed isolated ingress load targets, not production promises, downstream API throughput or required capacity on current hardware. At sustained unique new receipts and seven-day retention:

| Level | New/s | 7-day rows | Example at 512 bytes per receipt+indexes (decimal GB) |
|---|---:|---:|---:|
| L1 | 10 | 6,048,000 | 3.10 |
| L2 | 100 | 60,480,000 | 30.97 |
| L3 | 1,000 | 604,800,000 | 309.66 |

512 bytes is an illustrative assumption, not measured. Add WAL, dead jobs, active jobs, backups, bloat, business data and operational free-space margin. Choose actual disk budget after measurement. Do not shorten the 7-day dedupe window or raise production caps to hit a target. L3 is a research boundary, not a release requirement. Proposed ACK P99 <=50ms (L1/L2), <=100ms (L3); preserve existing 400/500ms contract. Zero confirmed receipt loss, wrong owner/business writes, capacity leakage; future concurrency fault tests include unknown commit, disconnect, restart, disk-full and contention. Report admitted-new, duplicate, HTTP errors, task completion, API usage and end-to-end lag independently.

## Following stages (not authorized in A)

B: separate receipt retention/storage budget, active jobs (including leased, cooling and retry), dead retention. C: remove expensive OFFSET only with exact atomic capacity preservation; measure partial-index approach before selecting counters/reservations. D: remove global lock only with concurrency proof, preserve synchronous commits, measure PG group commit. E: duplicate fast path after scope verification; receipt insert, job creation/generation and reservation remain atomic. F: worker/API fairness, actual verified rate limits, no extra external requests. G: sustained and fault/recovery/release evidence. Freeze application microbatch, identity mapping normalization and extra infrastructure until profiling demonstrates need. No fixed feature ID added.

## A1 actual evidence — historical validated candidate

[Specialized run 49823750029](https://github.com/Fan6512/una-seller/actions/runs/49823750029), [actual job log](https://github.com/Fan6512/una-seller/actions/runs/49823750029/job/153512955271), PR HEAD `46bd344c9f2bce4c76aa4fea98305774832efadd`, checkout `fba567872f4afbf61744c66005c555d8083ea4d7` (remote comparison: zero changed files). PG17.12, Go 1.26.11, pool max=4, synchronous_commit=on. Three rounds, 21/21 cases PASS, zero skips. [Normal CI 49823750083](https://github.com/Fan6512/una-seller/actions/runs/49823750083) and [#284 main CI 49820423217](https://github.com/Fan6512/una-seller/actions/runs/49820423217) SUCCESS. These are historical results for the anchored candidate; do not substitute for extended candidate CI.

| Case | Median offered/s | Median confirmed new/s | Median p95 ms | Median p99 ms | HTTP200/503 each round |
|---|---:|---:|---:|---:|---|
| empty_distinct | 755.52 | 755.52 | 14.955 | 19.842 | 96/0 |
| half_distinct | 559.15 | 559.15 | 16.823 | 22.455 | 96/0 |
| near_full_distinct | 446.42 | 446.42 | 21.620 | 28.381 | 96/0 |
| full_inbox_duplicate | 443.38 | 0 | 26.012 | 26.292 | 96/0 |
| full_inbox_new | 446.65 | 0 | 21.796 | 30.099 | 0/96 |
| full_dead_jobs_new | 465.12 | 0 | 19.170 | 26.170 | 0/96 |
| hot_resource | 168.99 | 168.99 | 54.008 | 58.576 | 96/0 |

Inbox standalone OFFSET plans actually scanned 0/10,000/19,904/20,000 rows as seeded; median execution time approximately 0.007/1.058/2.167/2.380 ms (full-inbox duplicate scenario). With dead-job fill, empty logical Inbox still had physical bloat and plans took 5.284–11.359 ms. Hot-resource p99 range 25.968–302.195 ms. The near-full median admitted rate is 40.9% lower than empty in this particular sequential fixture; cannot isolate causal attribution to row count, lock or bloat. The old workload has shared physical relations across cases, small sample size and closed-loop arrivals. Do not treat rejected HTTP or duplicate ACK as new throughput; do not treat this as production or sustained-rate evidence.

## A2/A3 implemented candidate — pending actual execution

The extended workflow reruns A1 and executes each extended test in a separate Go process (fresh guarded database) in each of three rounds. A2 traffic uses exactly seven synthetic stores and 35 child mappings, core orders/shipments/claims; fresh TRUNCATE of isolated notification tables between scenarios, 192 closed-loop arrivals at concurrency 1/6/8/16/32, and two-second scheduled arrivals at 10/50/100/500/s. Duplicate variants at 100/s use deterministic 50%/90% targets and 105 preseeded identities; offered, HTTP200/503, client-side drops, confirmed new, duplicates and generation conservation are separately verified. No automatic retry is counted. The client bounds outstanding requests at 32; open-loop client drops and launch-lag p99 are recorded, not hidden. Pool wait stats and sampled advisory waiters use separate connection; sampling overhead and short-wait misses limit attribution. Verify every resource's generation matches receipt count and owner mapping. The direct 32-transaction phase diagnostic reproduces the existing admission statements with synchronous commit, but is not instrumentation of the HTTP load. Full admission EXPLAIN ANALYZE BUFFERS WAL runs inside a rolled-back isolated transaction.

A3 uses freshly truncated synthetic receipt relations for physical table/index bytes, bulk fixture WAL delta plus separate 32 real admission WAL delta, 20 direct prune calls over 10,000 expired receipts and 10,000 dead jobs (fresh receipts/jobs remain). Cluster WAL delta includes background WAL and is not a precise per-record WAL charge. Direct prune calls quantify SQL execution, not actual minute-paced scheduler throughput. Mock-only Worker tests the actual claim/finish transaction against synthetic projection, one simulated 429 with cross-store progress and controlled cooldown expiry, then actual single-flight Run ticker for 4.2 seconds with 24 distinct receipts coalesced to eight resources. No platform API requests, real business projection, or production worker change.

Remaining evidence: longer sustained runs/arrival models, repeated near-full admission plans, concurrent phase timing attribution, live Worker coexistence and real platform quota; do not claim complete A2/A3 or approve capacity algorithm until actual evidence and review. The initial proposed workload is deliberately bounded to fit an isolated CI run.

## Evidence

Extended candidate and run links: pending actual workflow execution. A1 historical PASS is not extended candidate PASS. Main B3 publication and REL-04/WB-06E/E1 gates remain unchanged.
