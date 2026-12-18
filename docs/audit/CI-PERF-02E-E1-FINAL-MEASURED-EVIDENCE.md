# CI-PERF-02E — E1 final measured checkpoint and E2/E3 evidence

Status: E1_EXECUTION_8_OF_8_PASS / PERFORMANCE_GATE_PASS / R03_CONDITIONAL_NOT_SCHEDULED / E2_PARTIAL / E3_MEASUREMENT_PASS_BILLING_UNVERIFIED / E4_HOLD / CUTOVER_HOLD.
Source de674ed1d33551514971bf62bfd63245c108c6a9. Owner-approved accelerated contract: CI-PERF-02E-ACCELERATED-ACCEPTANCE-AMENDMENT.md. R01 ABBA, R02 BAAB. All eight attempt records re-read from GitHub; 80/80 jobs and all workflow steps success. No failed, cancelled or omitted experiment.

| Pair | Arm | Run/attempt | Wall s | Backend longest job s | Backend elapsed from run start s | Backend job span s | Runner sum s |
|---|---|---|---:|---:|---:|---:|---:|
| R01 cold | A | 50302614980/1 |1604|1571|1594|1571|1947|
| R01 cold | B | 50319400979/1 |532|490|509|491|2525|
| R01 warm | A | 50302614980/2 |1386|1351|1375|1351|1823|
| R01 warm | B | 50319400979/2 |464|432|454|437|2031|
| R02 cold | A | 50356558819/1 |1668|1614|1659|1614|1962|
| R02 cold | B | 50353008680/1 |500|472|490|473|2513|
| R02 warm | A | 50356558819/2 |1408|1377|1399|1377|1840|
| R02 warm | B | 50353008680/2 |480|430|469|432|2038|

Wall from attempt run_started_at to final mandatory job completed_at; backend elapsed from same start to last backend completion includes scope and scheduling waits; backend span from first backend job start to last backend finish; longest job is not entire critical path. Runner sums use job start/end, not invoiced minutes. Exact workflow commits A1 b66f94dc, B1 ef995093, A2 5274c098, B2 fc4cfd3f. GitHub URLs: https://github.com/Fan6512/una-seller/actions/runs/<run-id>/attempts/<attempt>.
Cold wall median A 1636s (range 1604–1668), B 516s (500–532), reduction 68.46%. Warm A 1397s (1386–1408), B 472s (464–480), reduction 66.21%. B backend elapsed median cold 499.5s, warm 461.5s; all four <600s, all four full walls <600s. Stretch 420s not met. Paired speedups 3.015, 2.987, 3.336, 2.933. Conservative relative B wall spread using min denominator: cold 6.4%, warm 3.45%; paired speedup spread cold 10.64%, warm 1.84%, below 20% trigger. Sum runner seconds A 7572, B 9107, +20.27%. No billing evidence or tail inference from two pairs/cohort. No attribution solely to caching. Corrections to preliminary chat values: R01 warm A 1386s not 1387s, R02 cold B runner sum 2513s, final R02 B wall 480s not API updated time 481s.

## E2 actual coverage checkpoint
All eight attempts have same source, recorded Ubuntu image ubuntu26/20261214.36.1, pinned toolchain and PG fixture in measured lanes; cold experimental misses and saves 24/24 (2+10 per round), warm exact restores 24/24. No cached Go package-result lines in inspected lane logs; WB phase evidence 107/107 PASS 0 SKIP in all eight. Static backend/desktop block parity 47/47. R02 warm raw logs compared across A backend job 155371514006 and all eight B backend jobs: 437 visible verbose Go PASS records per arm (417 unique names), matching name multiplicities; 2 visible SKIP records per arm, matching names, no FAIL. Scope-specific skips in general media run: TestCopyImageWorkerPostgresRestart requires actual restart phases; TestDisposableS3PrivateRoundTrip requires enabled disposable loopback S3. Both explicitly PASS in dedicated S3 and all three actual restart phases in both arms; B jobs 155388788998 and 155388789046. No omitted validation inferred. A desktop job 155371513935 vs B 155388789251 + 155388789052: 257/257 visible named TAP ok entries, identical names and counts, no nonzero skip/todo summary. Visible package success names match (12 unique detected with strict duration parser); nonverbose Go output cannot establish a full per-case inventory, and name-only Go aggregation is not package/step-qualified. This is strong scoped parity evidence, not exhaustive all-package or all-attempt case coverage. E2 independent review, ordinary PR/push scope and #289/#295 approved inventory reconciliation remain outstanding. No claim of zero test-level skips; zero workflow step skips.
## R03 decision
Performance and observed cache/repetition conditions pass. Do not schedule R03 now. Final waiver is conditional on E2/E3 review and independent review under the approved amendment; if material discrepancy or reviewer insufficiency appears, run targeted correction and R03 as applicable. No self-certification as independent reviewer.
## E4 / E5
Existing shadow aggregate remains diagnostic. Trusted verifier implementation and negative tests, administrator branch policy evidence, ordinary PR/main parity, approved #289/#295 integration inventory, rollback proof and owner approval remain blockers. No required-check change.
Preflight at final observation: main unchanged, #289 703c18e7 and #295 fbab9273 exact-head workflows all completed success; queued/in_progress/waiting/requested/pending counts zero. No business PR changes or production activity.
