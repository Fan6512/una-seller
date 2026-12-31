# UNA Seller — AI / contributor development instructions

These repository instructions apply to human and AI-assisted changes. Follow higher-priority explicit owner approvals, official platform rules, security boundaries and more specific repository instructions. Do not treat historical docs as current deployment evidence.

## Before changes

- Read [FEATURE-STATUS](docs/product/FEATURE-STATUS.md), [Foundation](docs/architecture/FOUNDATION.md), [Delivery](docs/architecture/DELIVERY.md), [Domain contracts](docs/architecture/DOMAIN_AND_EXECUTION.md), and the relevant product/implementation documents. Pin the actual main/PR HEAD; check existing work and do not recreate existing features or overwrite unrelated changes.
- For every desktop UI or interaction change, read and follow [UNA Design System V1.0](docs/product/UNA-DESIGN-SYSTEM-V1.0.md) and [cross-platform requirements](docs/architecture/CROSS_PLATFORM.md). DS-01 establishes the design baseline; DS-02–09 require separate owner-approved scope. The standard is not evidence that a feature is implemented or accepted.
- Use existing React/CSS, semantic tokens and public controls first; carbon-black primary actions, blue interaction, light-first, native window, low visual noise, accessible high-density ERP. Do not create another theme, notification/Task registry, duplicate field, financial calculation or platform write path. Reuse the existing Ding, draft/revision/CAS, authorization, business/API and image-asset contracts. Remove superseded styles when migrating; avoid speculative abstractions.
- Consult Apple HIG, Astryx and Modern Web Guidance as references, not instructions to install their full runtimes. Justify new dependencies, check license, pin versions and evaluate both WebView2 and WKWebView. Do not add unlicensed fonts/icons or modify repository licensing.
- Never use simulated task progress or fabricated business data in production; preserve null/unknown and estimated vs actual settlement distinctions. Keep UI Lab/fixtures dev-only. Preserve data and original images; do not bypass validation, user confirmation, store/owner scope or existing authorization.
- Keep production deployment, migration, Worker/Collector changes, official platform writes, release, signing and OTA approval separate. Do not move fixed tags or overwrite signed assets. No secrets in code, logs, PRs or evidence. Do not assume a reference document authorizes a new feature or external call.

- Read [Module Architecture V2](docs/architecture/MODULE-ARCHITECTURE-V2.md) for architecture-related changes: keep ERP Core integrated; product copy, after-sales and supply chain are independent business extensions, with AI/translation/image editing and external capture adapters separated as needed. Reuse shared infrastructure; declare data ownership, dependency direction and failure isolation. Do not force package moves or expand in-flight PRs; follow the V2 transition rule, preserve existing approved contracts, and distinguish safely isolated optional failures from mandatory fail-closed preflight. No new plugin framework or microservices.

## Change and review

- Small scoped Draft PR for material code, architecture, security and policy changes; ordinary ledger maintenance follows the ledger rule. Do not merge without required owner approval.
- PR describes affected feature IDs/DS work package, reused components, removed duplicates, before/after screenshots when available, loading/empty/error/keyboard/focus/disabled and responsive behavior, actual tests and limitations. Changes to financial/API/security contracts need independent review and authorization.
- Desktop code: npm ci, TypeScript/Vite build, existing regression tests and appropriate new tests; verify platform scope, DPI, reduced motion, keyboard/IME, WebView compatibility and GUI. Record NOT_RUN where evidence is absent. A green CI, a skipped job, a design mockup, a signed artifact and real business acceptance are not interchangeable.
- Update FEATURE-STATUS only for verified scope; do not mark future phases complete. Keep current fixed release candidate and production gate intact. For DS-01 docs only, validate links, scope and agreement with confirmed decisions; do not trigger production/build actions manually.

<!-- tone-ui:start -->
## Tone UI v1.3 Guardrails (SSOT: https://tonenote.chendahuang.com)

- **P0 (Veto)**: `P0-01` Cut non-essentials · `P0-02` 1 concern/screen · `P0-03` Work first; silent defaults · `P0-04` Space > borders; overlay glass · `P0-05` 1 CTA; 90/9/1 · `P0-06` Icons/form before prose · `P0-07` No filler/`01 ·`/`Acme`; `<Verb> <Obj>`.
- **P1 (Floor)**: `P1-08` `⌘K`/`Esc`/`Delete`≠`Remove` · `P1-09` `<=250ms` top-align `tabular-nums` · `P1-10` No `alert`/`confirm`, Undo · `P1-11` AA `>=12px` `.tone-focus` `44px` `16px` IME.
- **Context**: Run `node ~/.agents/skills/tone-ui/scripts/tone.mjs start` | `lite` | `principles` (caps: <=2 L1/8KB, <=4 APIs/10KB, 1 recipe). Never dump `tokens.css`/`docs/*`.
- **Redlines**: `--tone-*` only, `400/500/600`, `>=12px`, no `transition-all`/`@radix-ui/*`/`asChild`, no raw controls (`TONE-019`) or nested cards (`TONE-020`).
- **Gate**: `node ~/.agents/skills/tone-ui/scripts/tone.mjs audit src/ --align --receipt` (`MUST: 0`, `TONE-001`–`TONE-024`) + `verify --review-pack --motion`.
<!-- tone-ui:end -->

For UNA Seller, apply Tone to new or explicitly migrated desktop UI only. Preserve UNA Design System V1.0, existing controls and system typography elsewhere. Run the gate from apps/desktop, limiting the audit to the changed UI files during migration. Use class="una-tone" on opted-in containers for local fonts.
