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

## Historical A2/A3 research plan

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

## Historical evidence checkpoint (superseded)

At this early checkpoint, extended candidate and run links were pending actual workflow execution. A1 historical PASS did not substitute for extended candidate PASS. See the verified snapshot below. Main B3 publication and REL-04/WB-06E/E1 gates remain unchanged.

## R1–R4 closure candidate and commercial research model (2026-12-17)

This is a future commercial performance design objective, NOT current production user/store count. Historical 7-store/35-map baseline remains the comparison; 100 synthetic owners × 5 stores × 5 mappings = 500 stores/2,500 mappings is the closure experiment; 1,000 owners/5,000 stores is a later research boundary, not current delivery gate. No repeat production survey, real API calls, subscriptions or runtime changes.

Actual historical extended evidence: [specialized 49832172298](https://github.com/Fan6512/una-seller/actions/runs/49832172298), [normal CI 49832172566](https://github.com/Fan6512/una-seller/actions/runs/49832172566), HEAD c55343a4c2e2994eae4c67d459914ca2ed757cd2, file-equivalent checkout d5c4ee88ce6ab2cf45b47fb3ec54ec52f12e89aa. 63/63 leaf cases, zero skips. 500/s scheduled for 2s: 3,000/3,000 HTTP200; 100/s one slot rejection in three rounds. c16/c32: 1,085/1,152 HTTP503, all slot_exhausted per actual logs. Closed-loop fast rejection inflates attempted throughput; mixed-response latency is NOT ACK SLO. PG17 compact receipt+index median 649.68 B/row; real admission cluster WAL delta median 1597.25 B/new (32 rows per round); prune 20 calls median SQL wall 73.168ms, not real scheduler throughput; mock Worker 4 committed projections per 4.2s. These are historical, bounded CI observations.

Intermediate HEAD 41935e725e7bf837199d0967a08d3b8e701c6c1c [specialized 49843434113](https://github.com/Fan6512/una-seller/actions/runs/49843434113), [normal CI 49843434039](https://github.com/Fan6512/una-seller/actions/runs/49843434039): actual logs show 21 A1 + 36 traffic + 9 diagnostic cases, no skips. 36 accounting and 36 latency lines. The previous workflow printed outdated 11-traffic count and did not gate the 12th case; the closure candidate fixes that. No-monitor 100/s sample was 600/600 HTTP200 across three rounds; not a general observer overhead correction.

### Historical R1–R4 candidate methodology
- R1: scheduled/sent/drop/unresolved/confirmed-new/duplicate/rejected accounting, success and failure latency separated, launch/drain durations and client peak in 7-store cases. Test-only sink records typed persistence outcomes; pre_enqueue_503 stays generic (slot exhaustion, disabled topic or read/deadline paths) unless separate actual log evidence establishes the cause. Transport/unknown persistence outcomes fail the diagnostic, not presumed rollback. Burst comparison uses common release barrier and 16/32/64 offered requests, existing active slots=8, fail-fast vs waiters=8/16/32 and wait=10/25/50ms paired configurations. Outer test gate includes waiting in 400ms context, real receiver retains existing slots and durability; gate-only fake handler returns 204, no ACK claim. This is an isolated prototype, not a production implementation or FIFO guarantee.
- R2: compare complete receipt identity set (store/owner/parent/app/child/topic/resource/hashed official ID); seed snapshot plus exact successful input identities; check duplicate generation and per-resource generation conservation when no Worker consumes jobs. With Worker, generation resets on completed jobs, so verify union of outstanding jobs and committed synthetic projections against admitted resource scope, do not equate generations across completed jobs. Worker paced completion uses persisted projection rows, not precommit callbacks; explicit cancellation during mock read must preserve job and allow lease-expiry recovery. Scope probes require same opaque ID across owners stays independent, ambiguity/revocation/unknown fail closed and disabled/unsupported topics never ACK.
- R3: new 100-owner/500-store/2,500-map fixture; fresh physical relations for A1 and each commercial case; 30s scheduled 100/s, uniform empty and 18,000 retained receipt near-full; 10,000 retained receipts with 80% hot owner (same resource for core notifications), remaining 99 owners sampled, mixed disabled/unsupported product-like input, real single-flight Worker and synthetic projection in same DB pool. Existing 20k capacity unchanged; capacity 503 and overload are diagnostic outcomes, not success targets. Log each offered tenant's success/failure/latency, lock samples and pool wait, full admission plans at empty/10k/18k via rollback, queue/committed projection evidence. Fixed windows bounded; not a seven-day sustained SLO or a proof of production fairness.
- R4: PG17 fsync/full_page_writes/synchronous_commit all on, actual runner/Go/pool and 7-store no-monitor sample. Dedicated workflow gates 7 A1 + 12 traffic + 3 diagnostics + 3 commercial + 12 burst + 2 contract leaf cases per round, 3 rounds = 117 leaf cases; worker cancellation evidence and exact identity lines required. Historical evidence does not substitute for new candidate. Remaining uncertainty: true production workload/quotas, large-table long-term storage and WAL, longer steady-state/failure recovery, concurrent phase attribution; gates for subsequent B–G remain separate. No production configuration or architecture decision is authorized by this diagnostic.

### Capacity planning (hypotheses, not actual production)
At 500 stores with 100/1,000/10,000 unique receipts per store per day: 50k/500k/5M daily; average 0.58/5.79/57.87 new/s; illustrative 10x peaks 5.79/57.87/578.70/s. Seven days 350k/3.5M/35M receipts; using historical synthetic 649.68 B/row, about 0.23/2.27/22.74 decimal GB receipt table+indexes, excluding jobs, backups, bloat and operational reserve. WAL write volume at 1597.25 B/new is not retained disk occupancy. Existing 20k global retained-receipt cap is structurally incompatible with these sustained models. PERF-B/C/D evaluate independent retained/active/dead budgets, indexed scope and admission, safe transaction concurrency; E/F bounded ingress, fair core capacity and quota-aware Worker. No new infrastructure assumed; actual B–G commercial SLOs require separate experiments.

## R5–R8 — historical failure evidence and diagnostic extension (2026-12-17)

Historical anchor: HEAD aca5d11268259b263c0101cec1a27cfa3e68382b, checkout 874f5b038d9db901b98a2d2f891d23bb6d6bbebe, [normal CI 49940175181](https://github.com/Fan6512/una-seller/actions/runs/49940175181) PASS; [specialized 49940175053](https://github.com/Fan6512/una-seller/actions/runs/49940175053) FAIL at round 2 hot80_worker. [Actual job log](https://github.com/Fan6512/una-seller/actions/runs/49940175053/job/153925866107). A1 and A2/A3 three rounds passed; closure round 1 passed all 17 leaf cases. Round 2 uniform and near-full passed, hot80_worker failed, remaining burst/scope/round 3 not run. Commercial uniform 6,000/6,000 new ACK; near-full each round 2,000 new, 1,000 capacity 503, final 20,000. Hot round 1: 2,700 new, 300 intentional disabled/unsupported rejections, 29 committed mock finishes. Round 2: 2,663 ACK, 337 rejected (148 pre-enqueue 400, 181 pre-enqueue 503, 8 persistence_unresolved). These are bounded synthetic observations, not production events.

### R5 historical phase evidence (actual)
The eight deadline logs form one short episode. First COMMIT phase 396ms (total 400ms); next five failures at admission, with lock phase 400/399/395/19/21ms; last two at receipt_sql. Last four had acquisition 380/379/377/378ms. Total elapsed 399–401ms. Source: the production Enqueue transaction takes the global advisory lock before receipt SQL, holds it until transaction completion, and uses synchronous_commit=on. The observed temporal sequence is consistent with cascading lock/pool congestion; the reason for the initial COMMIT stall is not established. No historical per-event ID correlation or durable-state snapshot exists, so the original eight cannot be retroactively classified as committed or rolled back. No inference of a Worker-caused deadlock, disk fault, or data loss.

### Historical R5–R8 diagnostic methodology (validated in the snapshot below; final review found gaps)
- R5: test-only pgx QueryTracer on a copied isolated pool configuration, per-request context, observe actual begin/admission/receipt_sql/commit statements, approximate acquisition before begin and sanitized failure class; preserve failing phase through cleanup. No new production logging, no raw SQL arguments or secrets. Per-event stage and timing in synthetic response headers on failure. Sampling cannot reconstruct the old eight or prove server-side WAL cause; traces not attached to other uninstrumented pools.
- R6: identical hot80 load with/without the mock Worker (same 30s 100/s, 500 synthetic stores, 10k initial rows, same pool limit); sampled advisory, transactionid/tuple, IO and WAL wait counts plus existing pool metrics. Controlled pool exhaustion, held global admission lock and held existing job row lock force real receiver deadlines; verify each phase, no receipt at fenced snapshot, then explicit retry and generation. No production lock, timeout, schema, capacity or pacing changes. Controlled row lock illustrates possible coupling, not proof of historical causation.
- R7: after handlers and mock Worker drain, acquire unchanged admission lock in a fresh bounded transaction and read complete receipt identities; compare acknowledged/known-rejected/uncertain input sets to the persisted set. Log each uncertain synthetic request index/owner/event hash/phase/error and state at fence. Keep present-without-ACK separate from HTTP200; absent at fence is not knowledge of rollback at response time. Check job/projection coverage. Original zero-unresolved gate remains FAIL even when later readback resolves durable state. Inject synthetic sink-boundary lost response with/without actual commit and verify explicit later same-identity delivery creates or dedupes exactly one generation. This is not a real network COMMIT interruption; future fault gate remains separate.
- R8: retain fail-fast vs three bounded-wait pair configurations, every 16/32/64 burst in all three rounds. Historical first round with wait32/50ms yielded 16/16, 22/32, 22/64 ACK vs 8/16, 8/32, 8/64 fail-fast; insufficient to choose default. Closure workflow continues independent tests/rounds after actual test failure, accumulates nonzero status and fails at end; evidence/skip gates remain mandatory. Planned 7 A1 + 12 traffic + 3 diagnostics + 4 commercial + 12 burst + 2 contract + 3 contention + 2 readback leaf cases per round = 135 across 3. No rerun substitutes a failed sample. At this historical checkpoint the candidate was not yet accepted. Production untouched; 100 owners/500 stores is a future synthetic design target only. PERF-B implementation, real network fault injection, long-term capacity and deployment remain gated.

## Verified R1–R8 snapshot — 22cef95e (diagnostic PASS, not commercial SLA)

Exact historical candidate `22cef95e299ebb341a26490abf9c15c51c9f6544`, file-equivalent merge checkout `06301d0f1bbe1bee58942091f0e0882bfde8e554` (tree diff zero), main `bfc2ccac43090e4f653d286fed880469593d64dd`, behind=0. At that snapshot 9 new files/+2,191 lines, 7 Go test files, no runtime change. [Specialized run 49947759987](https://github.com/Fan6512/una-seller/actions/runs/49947759987), [actual job log](https://github.com/Fan6512/una-seller/actions/runs/49947759987/job/153951689322), [normal CI 49947760046](https://github.com/Fan6512/una-seller/actions/runs/49947760046) 5/5 PASS; Windows actual build scope-skipped. PG17.12, Go1.26.11, pool=4, fsync/full_page_writes/synchronous_commit=on. Actual three rounds: A1 21, traffic 36, diagnostics 9, commercial 12, burst 36, contracts 6, controlled contention 9, readback 6 = 135/135 leaf cases, zero skips/fails. All commercial unresolved=0, no uncertain_receipt branch actually exercised. This historical PASS remains valid, but does not substitute for the F1–F6 candidate.

Commercial fixed arrival 100/s ×30s ×3 per case, synthetic 100 owners/500 stores/2,500 mappings, NOT current production scale. Below: medians of the three per-round success-only percentile estimates; max is maximum observed across three rounds (ms), not pooled percentile.

| Case | ACK / scheduled | Rejected | P50 ms | P95 ms | P99 ms | Max ms |
|---|---:|---:|---:|---:|---:|---:|
| uniform_100 | 9000/9000 | 0 | 2.804 | 3.308 | 3.717 | 41.673 |
| near_full_100 | 6000/9000 | 3000 capacity | 3.888 | 4.348 | 4.692 | 62.703 |
| hot80_worker | 8100/9000 | 900 topic mix | 4.292 | 4.924 | 5.302 | 14.557 |
| hot80_no_worker | 8100/9000 | 900 topic mix | 3.405 | 4.142 | 4.726 | 11.231 |

Total 36,000 scheduled, 31,200 confirmed new, 4,800 rejected, 0 client drops, 0 unresolved. Near-full ends exactly at 20,000 retained receipts; 20 owners zero ACK each round because sequential input order exhausts the global capacity, not proof of a particular tenant-targeting algorithm. Hot with Worker 30/30/29 committed mock finishes; 573/573/574 pending jobs at end vs 601 without Worker. Each hot case round 150 unsupported 400 +150 disabled 503; historical generic pre-enqueue classification limits attribution, see F6.

Burst 16/32/64: median ACK count fail-fast 8/8/8; wait8/10ms 9/9/9; wait16/25ms 13/12/12; wait32/50ms 16/23/23, max success latency 72.294ms for the last configuration. Candidate 32/50ms increases burst absorption but is not an authorized runtime default. Controlled pool/global lock/job row lock: phase classification 9/9; absent-at-fence and explicit retry generation 1/1/2. Synthetic lost-reply readback false/true 6/6, but checker branch not exercised. Historical 396ms COMMIT stall and 8 unknown outcomes from aca5d112 did not recur; cause and original event outcomes remain UNKNOWN, not fixed by this test-only PR. No proof of sustained seven-day throughput, real API quotas, or long-term commercial readiness.

## F1–F6 final review closure candidate (verification pending)

Reviews [6383480743](https://github.com/Fan6512/una-seller/pull/285#pullrequestreview-6383480743) and [6383516860](https://github.com/Fan6512/una-seller/pull/285#pullrequestreview-6383516860) concur: F1/F2/F5 P1, F3/F4/F6 P2. Scope remains test/workflow/doc only; no runtime change or new architecture phase.
- F1: same perfCommercialReconcile and requireConfirmed path for actual workloads and injected lost reply; exact present/absent counts, original 503 and original uncertainty failure preserved; explicit same-ID repeat and wrong scope rejection. Synthetic response loss, not real network commit fault.
- F2: deterministic Prepare barrier, late notification from another authorized child of the same store advances leased generation 1 to 2; duplicate does not increment; old finish leaves pending latest generation/child; next claim commits exact child/generation projection and removes job. Broad coexistence checks exclude dead jobs and assert no dead rows.
- F3: acquisition failure elapsed captured instead of 0, unreached phases N/A; test checks 300ms lower bound for controlled 400ms timeout. Traced pool replaces and closes unused old pool. Tracing is test-only and approximate client-side timing; do not infer server WAL latency.
- F4: recheck actual wait deadline after obtaining active slot; deterministic reservation callback covers full wait area, slot available before/after expiry, original parent deadline, and release/reuse; no FIFO promise or production change. Small in-memory wait contract tests also run in ordinary CI by design; PG load tests opt-in.
- F5: this immutable historical snapshot records exact evidence and bounds. Final F1–F6 candidate still needs its own exact checkout/CI logs, and a minimal review; update PR evidence after execution. Historical plan sections are not current assertions.
- F6: controlled commercial workload asserts exact capacity and topic-rejection distributions, distinguishes valid-core pre-enqueue 503 from typed capacity and flags unexpected outcomes, retains original zero-uncertainty gate. Closure workflow missing evidence now accumulates failure while collecting independent remaining rounds; no retry masks any failure.

New planned leaf count 144 = 135 + 3 late-generation + 6 wait-boundary, three rounds, no skips required in specialized run. No new production probes, no runtime receiver/Worker/lock/capacity changes, no PERF-B implementation. Research objectives for B–G remain unchanged.
