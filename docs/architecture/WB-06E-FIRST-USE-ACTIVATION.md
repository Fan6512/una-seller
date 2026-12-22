# WB-06E E4 first-use activation (operator runbook)

This is a proposed code/operations change, not permission to activate production. Beta.3 source `95890693` and the 2026-12-22 deployment receipt establish E3 closed-mode deployment; they do not establish E4. On that exact source the formal policy parser exists but 0048 starts with contract_version=0, maintenance=true; only test fixtures published version one. The signed beta.3 workflow does not set the compile-time desktop copy UI flag.

## Preconditions

- Explicit owner approval of **one owner + explicitly selected, connected and verified source store(s)**, test product-library destination, limited copy count, and maintenance window. No wildcard policy, no official listing or publication.
- Confirm receipt of 0043, 0048, 0049 on actual deployed revision, backup/restore evidence, database role/resources, actual session affinity (reuse existing #283 proof only if target role/DSN mode unchanged), and available connection-pool budget for the dedicated Worker session. The CLI samples session affinity again; this is not proof of future affinity or of global capacity.
- Stop API and every old/non-cooperating Worker process; verify no supervisor can respawn them and no other API/Worker instance exists. The advisory lock covers only cooperating binaries. Never publish based on an assumed systemd process count. No pending slot or previous batch/task/receipt may exist: the first-use command deliberately refuses nonempty copy domains.
- Use exact reviewed standard build containing the proposed CLI. Do **not** use the isolated tag, manual fixture UPDATE, or legacy batch env. Stage production configuration without starting service:
  - UNA_SELLER_COPY_CONTROL_MODE=on
  - UNA_SELLER_COPY_SESSION_MODE=direct or verified_session (actual operator evidence)
  - UNA_SELLER_COPY_POLICY_VERSION=1
  - UNA_SELLER_COPY_ACCESS_POLICY=approved owner_uuid:store_uuid pairs
  - Legacy batch switch absent or 0; no unrelated flag changes.
  - Never commit actual UUIDs, DSN or credentials. Preserve original env backup.

## Execution and readback

Use the actual deployed API binary and the same configuration/DSN as the service (no alternate database). The candidate command `api copy-contract-open check` performs affinity sampling, acquires and verifies the real Worker session lock, verifies task/batch/epoch schema and triggers, takes the runtime row and copy-domain table locks, and rolls back without publishing. It rejects any non-pristine epoch/state or unverified store. A successful check is not a production authorization.

Only after separate approval and offline proof, execute `api copy-contract-open apply-after-offline-approval`. This rechecks all gates in the same invocation, binds policy version one to the exact digest, releases maintenance and publishes contract version one, leaving mode=off and health NULL. It does not run a Worker or start the API. The command refuses any second publication; a failed/ambiguous COMMIT is **unconfirmed**, not grounds for retry. Inspect the authoritative singleton row read-only using the actual target role; require contract_version=1, maintenance=false, epoch=0, mode=off, policy_version=1 and configured policy digest, no pending attempt or lease. If the row is not precisely the intended state, keep service/feature off and investigate. No reset, no evidence removal.

Restart only the approved standard backend with the staged exact policy; verify running revision, one process, backend health and the actual epoch/policy, fresh heartbeat and no pending slot. Require the existing authenticated capability endpoint to show admission for exactly the approved store(s) and to reject out-of-policy accounts/stores. If the Worker cannot become ready, stop and diagnose; do not bypass the guarded contract.

## Pilot desktop

The current signed beta.3 build has no source-controlled enabled UI flag; verify the actual installed artifact rather than infer from source. The proposed Windows signing workflow accepts `WB06_COPY_BATCH_PILOT=true` only in the protected desktop-production test-tag build path and passes `VITE_COPY_BATCH_ENABLED=true`. Default, stable and isolated smoke builds stay false. A **new** approved test version/tag and signed draft artifact are required if beta.3 UI is OFF. Do not rebuild/replace its existing signed tag or publish OTA. Server capability/allowlist remains authoritative.

Use the normal signed client, first single item then five and twenty with independent user approval/observed data as required. Record identity, authorization, successful data vs images pending, idempotency, pause/cancel/continuation, fresh real source behavior, queue health, limits and any unknown outcome. Do not auto-publish or enable unseen media settings. Real thresholds remain owner-approved; CI parity is not a real-platform result.

## Stop and rollback

Stop admission immediately on authorization or identity drift, unknown receipt, worker lock loss, degraded health/limits, duplicate data or any unexpected write. Use the formal configuration DRAIN/OFF path; preserve known batch history, immutable receipts, epoch/contract version and cooldown. Never downgrade contract version to zero or reset a pending attempt. Do not reopen a used/non-pristine contract with the first-use CLI. Stop old and current process before any migration or incompatible binary rollback; actual active work must be drained/cancelled or conclusively reconciled, then confirm DB/runtime and process state. If maintenance=true is needed, retain contract version and watermarks under the existing reviewed maintenance protocol. No destructive down migration or raw SQL repair. The initial CLI intentionally does not provide a post-use recovery or maintenance reopen command.
