# UNA Seller — AI / contributor development instructions

These repository instructions apply to human and AI-assisted changes. Follow higher-priority explicit owner approvals, official platform rules, security boundaries and more specific repository instructions. Do not treat historical docs as current deployment evidence.

## Before changes

- Read [FEATURE-STATUS](docs/product/FEATURE-STATUS.md), [Foundation](docs/architecture/FOUNDATION.md), [Delivery](docs/architecture/DELIVERY.md), [Domain contracts](docs/architecture/DOMAIN_AND_EXECUTION.md), and the relevant product/implementation documents. Pin the actual main/PR HEAD; check existing work and do not recreate existing features or overwrite unrelated changes.
- For every desktop UI or interaction change, read and follow [UNA Design System V1.0](docs/product/UNA-DESIGN-SYSTEM-V1.0.md) and [cross-platform requirements](docs/architecture/CROSS_PLATFORM.md). DS-01 establishes the design baseline; DS-02–09 require separate owner-approved scope. The standard is not evidence that a feature is implemented or accepted.
- Use existing React/CSS, semantic tokens and public controls first; carbon-black primary actions, blue interaction, light-first, native window, low visual noise, accessible high-density ERP. Do not create another theme, notification/Task registry, duplicate field, financial calculation or platform write path. Reuse the existing Ding, draft/revision/CAS, authorization, business/API and image-asset contracts. Remove superseded styles when migrating; avoid speculative abstractions.
- Consult Apple HIG, Astryx and Modern Web Guidance as references, not instructions to install their full runtimes. Justify new dependencies, check license, pin versions and evaluate both WebView2 and WKWebView. Do not add unlicensed fonts/icons or modify repository licensing.
- Never use simulated task progress or fabricated business data in production; preserve null/unknown and estimated vs actual settlement distinctions. Keep UI Lab/fixtures dev-only. Preserve data and original images; do not bypass validation, user confirmation, store/owner scope or existing authorization.
- Keep production deployment, migration, Worker/Collector changes, official platform writes, release, signing and OTA approval separate. Do not move fixed tags or overwrite signed assets. No secrets in code, logs, PRs or evidence. Do not assume a reference document authorizes a new feature or external call.

- Read [Module Architecture V2](docs/architecture/MODULE-ARCHITECTURE-V2.md) for architecture-related changes: keep ERP Core integrated; product copy, after-sales and supply chain are independent business extensions, with AI/translation/image editing and external capture adapters separated as needed. Reuse shared infrastructure; declare data ownership, dependency direction and failure isolation. Do not force package moves or expand in-flight PRs; no new plugin framework or microservices.

## Change and review

- Small scoped Draft PR for material code, architecture, security and policy changes; ordinary ledger maintenance follows the ledger rule. Do not merge without required owner approval.
- PR describes affected feature IDs/DS work package, reused components, removed duplicates, before/after screenshots when available, loading/empty/error/keyboard/focus/disabled and responsive behavior, actual tests and limitations. Changes to financial/API/security contracts need independent review and authorization.
- Desktop code: npm ci, TypeScript/Vite build, existing regression tests and appropriate new tests; verify platform scope, DPI, reduced motion, keyboard/IME, WebView compatibility and GUI. Record NOT_RUN where evidence is absent. A green CI, a skipped job, a design mockup, a signed artifact and real business acceptance are not interchangeable.
- Update FEATURE-STATUS only for verified scope; do not mark future phases complete. Keep current fixed release candidate and production gate intact. For DS-01 docs only, validate links, scope and agreement with confirmed decisions; do not trigger production/build actions manually.
