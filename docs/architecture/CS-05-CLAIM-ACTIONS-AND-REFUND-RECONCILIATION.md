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
4. Partial refund is limited to PDD claims in the claim stage where the seller has `allow_partial_refund` and the buyer's `return_product` expected resolution is still pending. Fetch the available-offers resource and accept only an exact platform-returned percentage. The backend re-fetches and matches that offer immediately before POST; client-supplied arbitrary amounts are never accepted.
5. If the platform returns the documented Model 6 seller restriction, the operation is unavailable. Do not fall back to another undocumented endpoint or infer permission from a cached claim.
6. Any missing/ambiguous seller role, action list, expected resolution, offer, or store/site mapping blocks the write.

## Durable action state

Migration `0046_meli_claim_actions.sql` adds server-only `app.meli_claim_actions` receipts. The table stores scoped request IDs, action type, selected percentage/amount/currency, normalized platform evidence and reconciliation state; it does not store customer message text or raw platform payloads.

States:

- `reserved`: the request ID and operation are committed locally before the platform POST.
- `verifying`: a platform response arrived; read-back is in progress.
- `submitted`: platform evidence shows a pending refund/partial-refund offer or observed mediation action, but not final completion.
- `accepted`: final platform evidence confirms the dispute transition or refund resolution.
- `rejected`: the platform explicitly rejected the operation or the partial offer was rejected.
- `unknown`: transport/read-back evidence is ambiguous.

A partial unique index allows only one unresolved operation (`reserved`, `verifying`, `unknown`, or `submitted`) per claim. `accepted` and `rejected` are terminal receipts, not active locks; a later operation is allowed only if a fresh platform read exposes a new seller action. Reusing the same request ID returns the existing receipt and never replays the POST. A different request ID is blocked while an operation is unresolved.

## Result semantics

- HTTP 2xx is not proof that money was returned.
- A partial refund is only an offer until the buyer accepts it. The UI says it is pending and explicitly does not describe it as money refunded. Final success requires a closed claim with resolution reason `partial_refunded`.
- A full refund is final only when the claim is closed with `payment_refunded` or `reimbursed`. A pending `refund` expected resolution remains submitted.
- A mediation action is accepted only after read-back confirms `stage=dispute` and action history records the seller's `open_dispute`.
- A POST transport error triggers a bounded, GET-only read-back immediately. If evidence is still insufficient, the receipt remains `unknown`.
- Manual recheck only performs GETs. It never resends the original POST. An unknown receipt blocks further claim actions until authoritative evidence resolves it.

## UI behavior

- Claim actions render independently from message-reading permission.
- The partial refund selector shows only platform-approved percentage/amount pairs and currency.
- Each write requires an explicit confirmation.
- Submitted, accepted, rejected and unknown outcomes are displayed distinctly.
- Unknown/submitted operations expose a read-only **核验平台结果** action; no retry button is offered.
- After mediation, the next explicit claim-thread read uses the current stage/action list and routes replies to the mediator. The action panel does not automatically fetch messages, preserving the existing explicit-read behavior.

## Release gates

- Default-off feature flag; no production enablement in this PR.
- PG17 integration coverage for offer matching, seller role/action gates, idempotency, pending-vs-final refund semantics, transport ambiguity, GET-only recovery and mediator routing.
- Migration idempotency, RLS and one-active-operation constraints.
- HTTP route/error mapping and desktop UI tests.
- Exact HEAD CI and independent review.
- Windows native/WebView2/DPI acceptance remains a separate release gate. Production deployment and real seller write verification require separate authorization.
