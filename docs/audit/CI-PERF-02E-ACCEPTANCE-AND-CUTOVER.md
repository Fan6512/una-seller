# CI-PERF-02E — Acceptance and cutover contract

Date: 2026-12-18. Status: DESIGN ONLY / EXPERIMENT HOLD / CUTOVER HOLD.
Frozen main: de674ed1d33551514971bf62bfd63245c108c6a9. #293 merged; main CI 50205674277 SUCCESS.
Owner approved staggered execution (Option A); stop and ask before an action that may affect #289 or #295.

## E0 — Isolation
- #289 Draft HEAD 703c18e77b431304f7a27379d99a42cd91349ab9, base 9b210fe4, CI 50296343869 and isolated PG17 baseline 50296342902 in progress at snapshot.
- #295 Draft HEAD fbab9273f526f4c7206ecedcbc8e2b831c14c56d, base de674ed1, CI 50296169991 in progress.
- Recheck both PR HEADs, active/queued runs and main before each experiment batch. No experimental runner jobs while either is running or queued. Terminal failure is not permission to interfere with remediation. Stop and ask owner on overlap, contract conflict or changed acceptance requirements.
- No edits to either PR, their branches, shared workflows, protection, runner settings, shared caches or scheduling; no cancellations/retries.
- Inspected five workflows on frozen main: CI push only main; Windows push only desktop tags; remaining automatic triggers are PR events. This document-only non-main branch has no PR and matches none of those triggers.

## E1 — Controlled A/B
Freeze identical source tree, scope, actual checkout, approved workflow revisions, runner class and toolchain. Pin Go 1.26.12 with GOTOOLCHAIN=local, Node 22.24.0 and the shadow PostgreSQL 17 image digest; record effective runner image, CPU/RAM, browser and fixture identities. Historical regular CI had different toolchains and is not a controlled baseline.
A: serial topology preserving original checks. B: eight isolated backend lanes and two desktop lanes. Include identical docs, scope and MV3 requirements in both whole-workflow measurements. Preserve normal/Race, WB pacing and phases, WH/CS05, S3, restart before/down/after in the same PG service. Execute all relevant checks in both arms; normal Go tests use -count=1 in both.
At least three paired observations per arm per cold/warm cohort, alternating AB/BA order, one workflow at a time. Separate cache namespaces by arm/cohort/lane/toolchain/dependency identity; verify cold miss and warm exact-key restore, never delete shared caches. Record failed/cancelled/drifted runs; no selective reruns or discarding outliers. Freeze measurement rules before sampling. Hold on scope, environment, coverage or resource drift.
Primary target full backend median <=10 min; stretch <=7 min. Separately report whole-workflow wall time. No reduction of correctness gates to attain target.

## E2 — Coverage/cache
47/47 historical verification blocks are a reference, not proof for new source. Derive inventory from actual approved source and compare package/test/mode/tag/fixture, mandatory specialist cases and phase execution. Reject cached mandatory Go test results, unexpected skips, missing phases and unsupported scope. Verify cache key/provenance and dependency hashes. Keep WB 107-case and existing performance thresholds; Windows independent validation unchanged.
#289 adds a shared ci.yml WH-PERF isolated evidence step: strict required-fixture checks, named PASS and no SKIP/FAIL, Race for TestPERFC2DBRevisionFence and TestPERFC2FifthWriterInventory, SQLSTATE/source-state evidence and concurrency/RLS subcases. Shared step also covers #288 and #290. This delta is absent from frozen main and historical shadow. Reconcile latest approved C2/UNKNOWN contract before cutover; never silently omit it.
#295 actual diff adds procurement repository, credential cipher, integration tests, testdata schema and physical contract. Verify actual PG17 integration execution and no unexpected skip, not merely compilation. PR description is not proof of a production migration. Do not import unmerged business source into A/B baseline without approval. Repeat parity when either line changes the approved inventory.

## E3 — Resource acceptance
Record wall time, backend critical path, queue and dependency waits, runner-seconds, median/range, and p95 with sample-size caveat (>=10 observations for meaningful tail estimates). Separate cancelled jobs, cache benefit, setup duplication and billing estimates from actual costs. Never claim runner-duration sum is billing. If new #289/#295 work overlaps an experiment, stop further scheduling and ask; do not cancel their jobs. Owner reviews cost/performance tradeoff.

## E4 — Trusted gate
Existing shadow aggregate is diagnostic, checks workflow-supplied job conclusions, lacks independent current run/attempt binding and ordinary push/main parity, and does not cover docs/MV3 itself. Do not directly promote it.
Use reviewed verifier from immutable protected revision, independently derive approved scope/inventory, bind repo/event/run/attempt/head/base/checkout/workflow identity and authentic current GitHub job results. Reject missing/duplicate/unexpected required jobs, stale attempts, failure/cancel/timeout, malformed/missing evidence and unapproved skips. No privileged execution of PR source or dependencies. Verify ordinary PR/main parity, stable check name mapping and Windows semantics.
Branch API protected=false; historical protection GET 403 and rulesets empty. This does not establish effective policy. Administrator must verify protection, rulesets, required check names/app identities, bypass policy, authorized actors and rollback access. No protection mutation pending independent review and exact owner approval.

## E5 — Cutover and rollback
Existing CI remains authoritative through E1-E4. Negative controls: required failure, cancel, missing job, stale attempt, unexpected skip, tampered evidence, wrong checkout, altered scope and verifier drift. Verify parity and safe rollback; reconcile latest #289 shared workflow and #295 integration inventory. Recheck main and active runs. Explicit owner approval before any impact on either PR or final gate transition. No gap/weakening between old and new required checks; rollback to known-good workflow/protection snapshot if false green, false skip, missing gate, parity failure or unacceptable cost.
Archive exact revisions, administrator evidence, runs, coverage, cost and rollback proof. No production, migrations, worker enablement, real platform writes, release or OTA.

E0 read-only preflight complete. E1-E5 execution NOT RUN. No formal acceptance or cutover.
