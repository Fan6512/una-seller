# CS-05 · Claim resolution actions and refund reconciliation

Status: Draft implementation in PR #268. Not deployed. The `MELI_AFTER_SALES_CLAIM_ACTIONS_ENABLED` feature flag defaults off. No real seller write has been executed by this change.

## Scope

CS-05 extends the existing CS-01/02/03 after-sales path with three seller actions inside the claim detail workspace:

- Request mediation (`open_dispute`).
- Offer a partial refund (`allow_partial_refund`).
- Execute a full refund (`refund`).

The action controls are independent of the claim-message read flag. The existing claim-thread reader derives its recipient from the live claim stage/action list; after a verified transition to `dispute`, the next explicit thread read selects the mediator. Message reads remain user-initiated and are not triggered automatically by a refund or mediation action.

## Platform contract

The implementation uses the seller-scoped live claim and the documented Global Selling claims resources:

| Purpose | Resource |
|---|---|
| Current claim status, stage, players and seller `available_actions` | `GET /marketplace/v2/claims/{claim_id}` |
| Current expected resolutions | `GET /marketplace/v2/claims/{claim_id}/expected-resolutions` |
| Platform-approved partial refund choices | `GET /marketplace/v2/claims/{claim_id}/partial-refund/available-offers` |
| Request mediation | `POST /marketplace/v2/claims/{claim_id}/actions/open-dispute` |
| Full refund | `POST /marketplace/v2/claims/{claim_id}/expected-resolutions/refund` |
| Partial refund offer | `POST /marketplace/v2/claims/{claim_id}/expected-resolutions/partial-refund` with the selected `percentage` |
| Reconcile seller action | `GET /marketplace/v2/claims/{claim_id}/actions-history` |

Official references:
- [Manage claims messages and resolutions](https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling/manage-claims-messages)
- [Manage claim resolutions](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/manage-claim-resolutions)

## Eligibility and fail-closed rules

1. Never authorize a write from the cached `allowed_actions` field alone. Re-fetch the claim and verify the mapped seller player, seller role, site, store and live `available_actions` immediately before reserving the operation.
2. Mediation is available only while the claim is open, in the claim stage, and the seller's live action list includes `open_dispute`.
3. Full refund is available only when the seller's live action list includes `refund`.
4. Partial refund is limited to PDD claims in the claim stage where the seller has `allow_partial_refund` and the buyer's `return_product` expected resolution is still pending. Fetch the available-offers resource and accept only an exact platform-returned percentage, amount and currency. The client binds the confirmed trio to its request ID; the backend re-fetches and compares all three, rejects drift, invalid percentages outside (0,100), duplicate equivalent percentages and ambiguous counterparties before any POST. The platform POST currently carries percentage only; atomic quote binding at the upstream provider is not established and remains a release-gate contract check.
5. If the platform returns the documented Model 6 seller restriction, the operation is unavailable. Do not fall back to another undocumented endpoint or infer permission from a cached claim.
6. Any missing/ambiguous seller role, action list, expected resolution, offer, or store/site mapping blocks the write.

## Durable action state

Migration `0046_meli_claim_actions.sql` adds server-only `app.meli_claim_actions` receipts. The table stores scoped request IDs, action type, selected percentage/amount/currency, normalized platform evidence and reconciliation state; it does not store customer message text or raw platform payloads.

States:

- `reserved`: the request ID and operation are committed locally before the platform POST.
- `verifying`: the durable dispatch marker was committed before the POST; a write may have reached the platform, and outcome needs read-back.
- `submitted`: platform evidence shows a pending refund/partial-refund offer or observed mediation action, but not final completion.
- `accepted`: final platform evidence confirms the dispute transition or refund resolution.
- `rejected`: definitive no-write refusal, a provably undispatched reservation, fresh matching rejection evidence, or an authoritative closed nonmatching claim outcome.
- `unknown`: transport/read-back evidence is ambiguous.

A partial unique index allows only one unresolved operation (`reserved`, `verifying`, `unknown`, or `submitted`) per physical site/seller/claim across local store connections. A composite foreign key binds the store to its owner. The transaction-scoped PostgreSQL advisory lock serializes execution and recheck before preflight, including across services. A committed dispatch marker precedes the network write; revision CAS and a database trigger enforce immutable receipts and terminal-state protection. Lock loss alone is never proof of no write. `accepted` and `rejected` are terminal receipts, not active locks; a later operation is allowed only if a fresh platform read exposes a new seller action. Reusing the same request ID validates immutable action/offer parameters, returns the committed receipt or explicit unknown/rejection, and never replays the POST. A different request ID is blocked while an operation is unresolved.

### Crash/operations recovery

- Before the dispatch marker: only a new owner of the advisory lock may terminate the undispatched reservation with revision CAS; a late former owner cannot mark dispatch.
- After the marker (including ambiguous commit, process/network failure, and possible lock loss): only the original sender records the durable transport-return timestamp and whether a 2xx response was obtained. Recheck must retain the active fence without contacting the provider while return is unproven. A lost DB session is not transport completion. A crashed sender without that marker requires manual reconciliation; no timed unlock or resend. Once returned, use GET-only evidence bounded by the DB dispatch timestamp, not reservation creation. An ambiguous transport or non-2xx cannot release an open claim based on rejection/mediation evidence alone.
- If no matching receipt is visible after a lost client response, the explicit owner-scoped `/claim-actions/recover` endpoint takes the claim advisory lock and the same claim notification row lock used by reservation. It returns either the exact committed receipt or a durable no-dispatch seal in `app.meli_claim_action_seals`. Late HTTP delivery and late reservation both check the seal, and cannot send. Another request's receipt never clears the original request ID. A failed/unavailable recovery retains local pending. No manual SQL reset/delete, blind retry, or automated refund is authorized.
- Long-lived unknowns require seller-center/manual reconciliation and explicit documented review of evidence; no production intervention is authorized by this PR.

## Result semantics

- HTTP 2xx is not proof that money was returned. No verified action-specific HTTP 400 response contract is available: all 400s are ambiguous, including messages containing a rejection phrase. Only the exact documented Model 6 403 envelope is treated as a direct no-write refusal; other outcomes use readback.
- A partial refund is only an offer until the buyer accepts it. The UI says it is pending and explicitly does not describe it as money refunded. Final success requires a closed claim with resolution reason `partial_refunded`, one new matching accepted expected resolution (role, seller, percentage, amount, currency), and fresh action history absent from the persisted baseline.
- A full refund is final only when the claim is closed with `payment_refunded` or `reimbursed`. A pending `refund` expected resolution remains submitted. Before dispatch, normalized hashes of history/expectation identity are persisted; stale or ambiguous events cannot release the fence. Final claim outcome is not the same as action-history attribution: do not invent `action_history_seen`. Closed nonmatching resolutions take precedence over pending history.
- A mediation action is accepted only after read-back confirms `stage=dispute` and action history records the seller's `open_dispute`.
- A POST transport error triggers bounded GET-only readback after recording sender return. Insufficient or conflicting evidence remains `unknown`. A closed full refund may confirm the claim outcome, not attribution to this operation; the receipt reason and UI explicitly distinguish the two.
- Manual recheck and exact recovery never perform provider POSTs. Exact recovery may persist a local seal for a missing receipt. An unknown receipt blocks further claim actions until safe evidence resolves it.

## UI behavior

- Claim actions render independently from message-reading permission. The local list includes the default-off capability; disabled entries are hidden and opening or paginating the list makes zero claim-action platform requests. Enabled entries load only on explicit click.
- The partial refund selector shows only platform-approved percentage/amount pairs and currency.
- Each write requires an explicit confirmation. Request ID is persisted locally before dispatch; storage failure prevents submit. A synchronous guard, scope-keyed component, read abort and permission invalidation prevent duplicate and stale submissions. Ambiguous outcomes retain their request ID across remount; only matching terminal receipts, a matching committed server seal, or definitive pre-write refusals release it.
- Submitted, accepted, rejected and unknown outcomes are displayed distinctly.
- Unknown/submitted operations expose a read-only **核验平台结果** action; no retry button is offered.
- After mediation, the next explicit claim-thread read uses the current stage/action list and routes replies to the mediator. The action panel does not automatically fetch messages, preserving the existing explicit-read behavior.

## Release gates

- Default-off feature flag; no production enablement in this PR.
- PG17 integration coverage for offer matching, seller role/action gates, idempotency, pending-vs-final refund semantics, transport ambiguity, GET-only recovery and mediator routing.
- Migration idempotency, RLS and one-active-operation constraints.
- HTTP route/error mapping, authenticated default-off and cross-owner API tests; PG17 deterministic cross-service dispatch barrier, stale CAS, crash recovery, offer drift, old evidence, final partial evidence and nonprivileged RLS checks. Headless Chrome behavior tests exercise default-off, explicit load, failed refresh, scope change, bound confirmation, duplicate click, ambiguous response and recovery across remount. Exact runtime evidence is required from CI; source tests alone do not establish PASS.
- Exact HEAD CI and independent review.
- Windows native/WebView2/DPI acceptance remains a separate release gate. Production deployment and real seller write verification require separate authorization.

## Evidence boundary

F1–F8 corrective candidate: CI must verify each current top-level Go case and browser subcase with no skips. This is a draft-only correction of unreleased migration 0046, not a migration of existing production data. Provider contract fixtures are synthetic: actual Global Selling endpoint/role/currency/timestamp/history semantics and provider quote atomicity require separate authorized release-gate verification; no live write or production deployment is included. Native Windows/WebView2 remains NOT RUN unless separately evidenced.

## R1 / R2 / P2-A corrective scope

Add deterministic PG17 fault injection by terminating the specific advisory-lock backend while the synthetic provider POST is paused. Assert recovery performs no upstream call and a second request cannot POST before the sender-return marker. Verify stale pre-dispatch evidence, ambiguous 400, exact Model 6, missing receipt sealing and delayed reservation; browser scenarios cover matching, mismatched and unavailable recovery. This is draft-only and must retain exact-head CI plus final source review. Synchronization with main is deliberately deferred until #272 completes per owner instruction.
