# WH-05 / OPS-02 responsibility reconciliation

Source: [production field audit](WH-05-CLAIM-FIELD-AUDIT-20261130.md#5-2026-11-30-生产全量专项审计本节替代上文待执行状态), base 837259f9.

- Real resource 200 / detail 206 with respondent mapped to seller and null detail deadline is a known mandatory todo with incomplete evidence. Preserve the resource deadline. Do not count it twice.
- Only a uniquely mapped seller role or uniquely identified other claim participant may be normalized from respondent/complainant; explicit seller/buyer/mediator values are supported. Unknown roles remain unresolved. Optional actions are not mandatory.
- Resource mandatory remains actionable when its date is missing/invalid; a valid detail-only seller deadline may be used without altering the resource deadline. Both missing means no invented deadline. Conflicting responsibility or two valid unequal seller deadlines retain resource evidence and mark conflict. A partial/unavailable detail must never erase confirmed resource obligation. Closed claims never contribute to pending.
- The extra GET is only for opened claims, uses the existing shared order read gate, and never invokes actions. Optional detail failures record incomplete evidence, with no independent retry scheduler; a subsequent notification may re-observe it. No raw descriptions, personal information or unbounded payloads stored.
- Migration 0027 is additive and idempotent. No historical backfill. Legacy due_at is still affirmative resource evidence; new metadata is current only when claim_evidence_checked_at equals checked_at, so a legacy writer cannot silently reuse old detail. Old binary can run against additive schema; deploy migration before candidate binary. Production migration NOT_RUN.
- The card and bounded todo list use one SQL predicate; raw status/open_claims preserved for compatibility. Uncertain may overlap pending; UI must not imply all uncertain rows are extra excluded cases.
- Tests cover real-shaped 206 + null deadline, seller complainant role, contradictory detail responsibility, missing/invalid mandatory deadline, detail-only seller pending, buyer exclusion, legacy writer guard, and existing scope/closed/stale protection. Real buyer/mediator/undated examples, live topic activation, API/GUI verification remain NOT_RUN.
- Search site_id requirement is recorded in field audit; no new search/bootstrap or history replay in this PR. Existing claims topic remains disabled; initial authorized snapshot and topic activation need separate approval.

No production config, data, subscription, migration, deploy or release changes in this PR.
