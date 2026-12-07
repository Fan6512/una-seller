# WB-06 phase 2B — conversion first slice

Internal pure projection from a verified ImportSource to collections.OwnProduct and ListingFields, retaining the complete raw source observation separately. No write, API route, copy creation, target publication, image download or durable asset binding. The factory that actually inserts OwnProduct will be wired only after conversion, explicit-copy and image readiness gates close.

- Deterministic real site permalink + title + corresponding description, no invented English or localized text; actual language is not established by the site alone. Source prices and image evidence stay in the raw observation, never used as target price/stock/asset IDs.
- Legacy variations retain exact decimal IDs; current UP members each produce one local draft row; closed historical members never produce rows. Common UP facts and varying attributes are projected to existing editable fields. Category rules must later confirm actual hierarchy before publication.
- No invented costs, target net proceeds or stock. No local variant IDs or creation timestamp until the actual server-side save. No remote source URLs in persisted image fields.
- Follow-up: unit-safe package dimensions, canonical source copy/locale mapping, richer official attributes and values (including multivalued), source SKU fallback/coverage, independent assets and actual transaction-local product insert. These are explicit incomplete conversion gates; candidate is not a publishable product. Missing trustworthy permalink, contradictory category/attribute data or invalid field limits return review.
- Tests: UP order independence and current membership, source-reference preservation without target values, exact Legacy variation IDs, invalid permalink rejection. Exact-head CI required; no local full PG17 claim.

## Review follow-up: sealed conversion and packaging

- Conversion entry now requires an unexpired sealed import preflight and rehashes source/history before pure projection; final transaction still verifies authorization. An explicit empty Legacy variations array is the base-product single-spec model, not a manufactured variant; missing/null variations require review. Parent SKU is preserved when explicitly available and conflicting SKU fields are rejected.
- Map explicit PACKAGE_WEIGHT and dimensions to the single workbench measurement fields (g/cm) using existing metric unit factors and exact rational conversion. No duplicate generic package attributes, fractional gram rounding, inferred units, SKU-specific package guessing or silently selected conflicting measurements. Canonical UP and parent observations are compared; partial variant evidence without a product-level measurement requires review. Category publication rules remain a separate gate.
- Locale and multivalued official attribute mapping, independent asset readiness, transaction-local product insert and explicit copy remain incomplete. Exact-head CI and independent review required.
