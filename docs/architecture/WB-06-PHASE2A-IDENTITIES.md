# WB-06 phase 2A — durable source identity and transactional claims

Base: main `f633303d6833b95b36d16890825d6b1c3bf590d4`, #180 merged and Main CI passed.

## Scope
This independent Draft introduces migration 0034 and a private meli transaction primitive. No HTTP route, client, worker, real import factory, source conversion, image downloads, or publication. No live-store or production action. Do not wire the primitive to a public caller until the next substage validates live evidence and image readiness.

- One identity table, owner + CBT merchant + kind + value unique. Canonical Legacy CBT parent or UP Family, Siteless UP per SKU, CBT parent and site Item/UP aliases, old migration evidence retained. Composite product-owner FK prevents cross-owner references; deletion cascades claims, no source store FK so disconnect/rebind does not erase provenance. Explicit copies will not replace or claim canonical identities (copy request idempotency is a later gate).
- Existing store row locks the merchant transaction and verifies current connected/verified/valid-token state. All writers must use this primitive. No network calls while a transaction is open. Product factory only for new identity, inside the same transaction; the transaction reserves a new UUID, requires the factory to insert that exact ID, and rejects a factory that omits it or tries to reuse an existing product. The factory is trusted internal code, not a sandbox; a repeat import adds claims and never edits existing OwnProduct fields, timestamps or revision.
- For UP, caller must supply fresh official checks for exactly the current set of unresolved imported Legacy parents. No implicit nil-as-not-started; missing checks, a changed unresolved-root set, or inconsistent identity evidence fail closed. Phase 2A does not check the age of an observation or bind it to an authorization snapshot. The write transaction rechecks the unresolved set under lock, validates completed migration member/parent evidence, requires equal Siteless member sets for same-Family reads and consistent ownership of all shared aliases (including across multiple historical reads), preserves old identities and reuses the same product. Different products or Family conflicts reject, never merge/delete. Already resolved Legacy roots are not rescanned here.
- No external call in this PR constructs those checks. Phase 2B must gather them with the phase1 GET-only authorization and migration contract, bind evidence to the source authorization snapshot, record official observation times and enforce freshness before write (the phase 2A regression only detects changes in the unresolved-root set, not temporal expiry), and reconcile historical identities in the selected batch. An internal struct is not a security proof by itself. No claim that a platform change between official GET and DB commit can be made atomic. Keep actual writes disabled until these gates and independent image persistence are satisfied.
- Phase 2B/2C: authoritative preflight, source-to-OwnProduct mapping, explicit copy semantics, resumable large Family reads with whole-candidate validation (do not raise 200-call budget blindly). Stage3 connects independent image assets and batch orchestration, stage4 UI, stage5 real acceptance.
- Migration number 0034 follows current repository registry 0033. Production migration history and any parallel/fork numbering must be verified separately before any deployment. No schema applied to production.

Performance: keep the current SQL path for typical 10–20-SKU Families; retain the 100-SKU ceiling. Batch SQL optimization is deferred until measured transaction time/lock waits justify it. No Redis or new distributed coordination.

## Transaction lock order

Any transaction that touches both a store connection and an OwnProduct must acquire
row locks in this order: **`meli_store_connections` → `own_products`**.
Only then may it lock dependent approval, publication-attempt, or identity rows.
`commitImportIdentity` and `reservePublication` follow this contract;
`lockListingTaskScope` also takes the store row before its task row. Do not
introduce a product-first path. In particular, `FOR KEY SHARE` on an OwnProduct
conflicts with the publication path's `FOR UPDATE`, so reversing the order
can deadlock when an import and publication reservation overlap.

Keep these transactions short and free of network calls. The store row is shared
coordination state with listing workers and publication; do not perform official
GET/POST requests, image processing, or other unbounded work while holding it.

`own_products_id_owner_idx` is intentionally retained even though `id` is
already the primary key: PostgreSQL requires a unique referenced key for the
composite `(id, owner_user_id)` foreign key used by the import-identity table.
This index enforces the database-level owner/product pairing; its additional
write cost is accepted for that invariant.
