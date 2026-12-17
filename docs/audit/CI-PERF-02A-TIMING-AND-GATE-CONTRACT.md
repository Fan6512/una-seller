# CI-PERF-02A — CI timing and validation contract (design candidate)

Status: DESIGN / HOLD — no active CI changes; measurements NOT RUN.
Frozen base: bfc2ccac43090e4f653d286fed880469593d64dd
Date: 2026-12-17

## 1. Scope and non-interference

This document is the design-only first slice of CI-PERF-02A. Do not edit active workflows, test selection, branch protection, required checks, production, release/OTA, or existing PRs. No new measurement run until separately scheduled. Use an isolated branch and unique workflow concurrency group including workflow name and PR/ref; never cancel or rerun other PRs. Current main CI triggers PRs to main and pushes to main; Windows Desktop Build triggers PRs to main, manual dispatch and desktop tags. A normal branch commit without a PR does not match these triggers. Opening a draft PR does trigger PR checks and may share runner capacity; defer opening while existing performance acceptance is active. Do not use production credentials. GitHub branch protection GET returned 403 for integration; rulesets list was empty, which does not establish required checks. Verify actual protection before any gate transition.

## 2. Frozen historical baseline

Reference [CI run 3101](https://github.com/Fan6512/una-seller/actions/runs/49947760046), [main run 3078](https://github.com/Fan6512/una-seller/actions/runs/49820423217), [CI 3094](https://github.com/Fan6512/una-seller/actions/runs/49939330525).
Original 20 runs 3109..3090: 2 success, 17 cancelled, 1 in progress at snapshot; 96 started jobs, queue p50=2s, p95=6s (nearest rank); cancelled workflow runner sum=1518s. Supplemental 11 successful backend runs: backend median=1359s, desktop median=374s (10 runs). Main wall=1525s, backend=1511s. Main Meli normal 352.034s, Race 381.272s, WB default pacing 227.393s, WB PG evidence 181.363s. Historical regular Go/Race nonverbose output cannot reconstruct each case. npm primary cache hit 26/26 observed, 24/26 completed restore; Go setup cache disabled, no observed cached package results in 11 successful logs. S3 step on main ~121s, includes pinned MinIO source build. No measured cold/warm improvement yet.
Baseline run IDs for successful backends: 49947760046, 49940175181, 49843434039, 49832172566, 49823750083, 49820423217, 49812828776, 49806580614, 49771348454, 49765650539, 49763446276. Do not pool scope-different runs into a performance comparison.

## 3. Instrumentation specification

For initial measurement, preserve workflow job topology, order, command options, environment, timeouts, fixture isolation, platform stubs, all assertions and gates. Instrument in an isolated experiment, not in the existing required workflow.
- Record run ID/attempt, event, PR/head SHA, actual checkout SHA (PR merge checkout can differ), base SHA, workflow blob, test inventory hash, runner label/OS/arch, CPU count, RAM, Go/Node/Chromium/PG versions and image digest, effective scope inputs, cache policy and key/hit/restore, start/end UTC, monotonic elapsed, exit code.
- Workflow wall = last required job completed minus run created; job queue = started minus created (exclude jobs without a runner); dependency waiting reported separately; distinguish cancelled jobs from completed jobs, aggregate runner-seconds separately. Use nearest-rank p50/p95 with n and range; do not mix cancelled and completed or scopes, and do not compare attempts with different source/environment silently.
- Instrument Go normal and Race with go test -json, preserving existing flags; retain stdout/stderr/exit status via pipefail and capture raw JSONL. Do not enable result-cache changes during the baseline observation; explicitly use -count=1 in later cache experiment and prove actual execution. Capture separate timings for startup tag variants, vet, test, build; log package run/pass/fail/skip and per-test/subtest elapsed; no summing nested child and parent elapsed. Test output can contain sensitive values: redact before any public upload; never archive env dumps, DB URLs with credentials, access tokens, or test secret material.
- Record process/fixture setup separately; MinIO download/build/version verification/start/readiness/test, PG image pull and readiness, node install, browser fixture startup/build/test. Chromium timing evidence must use same browser version, viewport and original sample count; do not use instrumentation results as a replacement for existing performance gates without equivalence verification.
- Parse Go JSON action start/run/pause/cont/pass/fail/skip/output with package and test names; distinguish package-level terminal from per-test, panic/build failure, duplicate invocations, missing end, cached package, intentional skip. For each invocation use a stable mode ID (normal, race, tagged startup, default pacing, fast pacing, restart phase, etc.). No test-name-only deduplication. Preserve command exit status even if parser fails. Fail closed for malformed/incomplete evidence in an instrumented candidate. Record measurement overhead in paired experiment before adopting instrumentation.
- Collect inventories via go list and go test -list under identical build tags, package scope and configuration (top-level test names only, subtests may be runtime generated). Compare against JSON observed terminal records. Node test inventory and browser mandatory case names must also be checked; preserve existing per-case zero-skip gates.
- Evidence artifact: run-manifest.json, invocations.jsonl, test-events.jsonl (redacted), cases.csv, job-steps.csv, gate-summary.json, and checksums. Identity tuple: repository + run ID + attempt + PR head + tested checkout + workflow revision + scope + package + case + mode + fixture contract. Artifact absence, stale identity, missing required case/terminal status, or an unknown mode cannot satisfy a required check. Artifacts are supplementary evidence, not proof by themselves; required gate relies on trusted current-run job conclusions and validated manifests, not PR-supplied success files.

## 4. Preserve current contract / initial inventory

Current ci.yml at frozen base: Documentation consistency, Changed Files, Go Backend, Desktop Frontend, Browser Extension MV3. Keep Windows scope/validation independent, do not relax existing Windows evidence semantics.
| Group | Required current contract |
|---|---|
| Scope | Existing changed-scopes.sh, test-scopes.sh, missing base/unknown path fail closed; backend/desktop/extension/persistence/wb06d33/wb06d34b flags retained. |
| Go base | module tidy/verify/diff, gofmt, normal + wb06_isolated startup tests, vet, go test -p 1 ./..., build. |
| WH-01B3 | 7 named Race cases no skip/fail, benchmark 5 x 100ms, ACK capacity candidate and conditional base comparison using same fixture. |
| CS-05 | Per-file dynamic inventory, minimum 24 Meli /4 HTTP /1 migration, exact case PASS and no skip/fail. |
| WB-06 | D3.3 conditional full matrix; default-pacing 7 required named PASS; D3.4B/D3.5 A-F conditional inventory >=107, phase minima 28/4/14/42/3/7/9 and exact named PASS plus populated legacy migration replay. |
| PG17/S3 | Migration serialization/lock, original asset immutability, disposable MinIO + HTTP upload exact PASS, finance evidence, cancellation/test DB guard, persistence before/down/after conditionally. |
| Race | full internal/meli and internal/media (committed worker env); retain standalone WH Race and explicit lifecycle evidence. |
| Desktop | existing npm ci, all named Node tests, Chrome discovery, eight named CS-05 browser PASS with no skips/todo, CBT/category and DS-06C dev+production performance, version check, TypeScript/Vite build, optional-file guards unchanged pending inventory review. |
| MV3 | syntax, parser tests, ZIP package and upload. |

Do not weaken 100-member Family <=90s, P95 two 100ms pacing slots + existing 10ms measurement tolerance, exact per-phase counts or any failure semantics. Distinguish approved scope exclusion, environment-specific skip with matching same-checkout specialist PASS, and unexpected skip. Existing Media Race skips TestCopyImageWorkerPostgresRestart and TestDisposableS3PrivateRoundTrip are not universal exemptions: require their corresponding specialist evidence whenever applicable. Other skips must be classified from source, not blanket approved.

## 5. Future unified gate (design only)

A stable aggregate job with always() depends on every mandatory candidate job; evaluate scope output from successful scope job, expected job set, current attempt/checkouts, and each result. Required failure/cancelled/unexpected skipped/missing/timed-out/neutral -> fail, malformed or missing manifest -> fail, scope failure -> fail. Only allow known scope skips with explicit reason. Scope fail-closed must run all or fail gate. Do not treat a cancelled workflow as green; preserve any prior job failure in report. GitHub may cancel aggregate before it runs; missing gate cannot satisfy merge requirement. Required checks migration needs verified branch protection and explicit approval; preserve old checks until candidate demonstrated equivalent and transition authorized. No change to merge permissions in 02A.
Gate tests: all-pass, required fail, required cancel, missing job, scope fail, unknown scope, justified scope skip, unexpected skip, missing case, duplicate/mismatched identity, old HEAD/attempt, cached mandatory case, missing artifact, truncated JSON, tagged-mode mismatch, restart-phase mismatch, actual merge checkout vs PR head, optional scope regression. Test that failed/cancelled original commands cannot become successful through tee/parser.

## 6. Measurement and rollout gates

02A implementation acceptance (NOT RUN): exact current candidate SHA, test inventory generated from actual source, raw JSON evidence with no missing terminal for mandatory cases, normal/Race original command success and equivalent case coverage, gate fixture tests, and unchanged existing workflows. Run candidate experiment only after explicit safe scheduling and capacity check. Compare repeated same-source baseline/instrumented measurements (at least 3 per arm initially; 10 or more for meaningful tail estimates), identical scope/env and separate fresh/warm cache cohorts. Report median, p95 (small sample caveat), runner-seconds, coverage diff, skips and errors; no performance claim before data. Ensure no production secrets, endpoints, writes, Windows signing or OTA. If scope, baseline or inventory drifts, stop and re-freeze.
02B: only after 02A gate passes; independent PG17 per job; preserve before/down/after in same job/service; parallel correctness tests, Race and specialist tests; no perf-sensitive co-location on same runner.
02C: cache experiment with actual executions, pinned MinIO provenance and verification, and duplicate evidence mapping. Two fixed-pacing candidate cases (Family 75s + P95 40s) are candidates only; retain distinct default/1ms modes and all ordinary/Race coverage until equivalence approved.
02D: front-end performance separation and precise scope mapping, with existing mandatory gates and unknown path fail-closed.
02E: controlled A/B, independent review, protection transition only by approval. Target <=10min first and <=7min eventual are hypotheses, not guarantees.

## 7. Current decision

Design-only candidate; no claim that instrumentation, per-case inventory, gate implementation or parallel isolation has passed. No changes to active workflows, required checks, or production. No PR opened and no experiment triggered by this design. Next implementation must remain isolated and must not disturb active #285 or other business CI. 
