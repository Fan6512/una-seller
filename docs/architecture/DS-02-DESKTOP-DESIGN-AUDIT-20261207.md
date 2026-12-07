# DS-02 — Desktop design system source audit (2026-12-07 北京时间)

## Scope and evidence

Baseline `7449e975bb86ec52610ab0299414798bda26c9bf` (main). DS-01 #192 merged at a3895937; compared with previous audit baseline 59b99348: only FEATURE-STATUS changed, no desktop source changes. Review against [UNA Design System V1.0](../product/UNA-DESIGN-SYSTEM-V1.0.md) and AGENTS.md. This is a static review, not GUI, deployment or platform acceptance.

Evidence method: fixed-SHA GitHub file reads, entrypoint/import inspection, source/test excerpts and actual open PR file lists. The available connector cannot enumerate a directory/tree and local git network access failed. Thus tracked-file completeness is PARTIAL; inspected paths below are explicit, not a claim that all source files have been read. For reproducible remaining coverage use `git ls-tree -r --name-only 7449e975bb86ec52610ab0299414798bda26c9bf -- apps/desktop` and compare to this inventory; classify all remaining paths (source/test/config/assets/generated), inspect missing executable or style files. DS-03A adds a tracked-file inventory printout and token regression to existing Desktop Frontend CI; evidence is pending until that job runs. No local build, tests, real Windows/macOS screenshots or performance measurements were run in this audit.

## Findings and implementation map

| Area | Static evidence (apps/desktop unless noted) | Disposition |
|---|---|---|
| Tokens | src/styles.css:1–17 nine existing --ui colors, primary blue at 585; distinct literal hex strings in styles.css 141, orders.css 136, workbench.css 33, publishedListings.css 32, accountSettings.css 14, desktopShell.css 7, titleModeSettings.css 5, productPricing.css 4, operations.css 1, motion.css 0. Counts per file include fallback/variable definitions, not defects. | DS-03A: one canonical root; primary carbon vs interactive blue; semantic state pairs and neutral surfaces; migrate role-specific selectors, not blindly replace all colors. |
| Typography/focus/motion | src/styles.css system font stack, focus rules and tabular nums; src/motion.css shared 100/160/200/220ms and reduced motion; productPricing.css:65 independently declares a transition. | Keep native fonts and existing motion; DS-03B address remaining duplication; GUI/contrast verify. |
| Shell | src/App.tsx:606–672 no fixed global topbar; src/DesktopSidebar.tsx navigation + account/settings; src/desktopShell.css:3/50 184/84px vs 188/56; src-tauri/tauri.conf.json native 1100×720, min 780×540. | DS-05 after task PRs, preserve draft guards and scope. No frameless rewrite. |
| Public components | src/App.tsx inline Icon/ProductImage/EmptyState/LoadError; native forms and orders dialog; guard dialog custom markup (768–781); repeated confirm and local filters. | DS-04 extract by actual callers; no universal business table, no full Astryx runtime. UI Lab not established. |
| Workbench | src/workbenchSplit.tsx:3–39 stored 30/50/70, src/workbenchSplitLayout.ts, src/App.tsx inbox selection and approval; src/WorkingDraftEditor.tsx revision save and errors; src/OwnProductsPage.tsx:76 clears list/selection on error; src/ProductGroupsPage.tsx member/CAS guard. | Keep split and data; improve refresh snapshot only within same scope, never show old owner/store data. Product-box filters/bulk/save shortcut later. |
| Listing editor | src/ListingFieldsEditor.tsx:20 three tabs; 415–449 single package input, mapping and pricing; 495–511 labels/numbers/arrows/select ordering, URL editor; 534 new variant quantity null; 568–600 cards + SKU, cost, target, stock, thumbnails and reuse. src/CategoryAttributesForm.tsx managed package attrs, required validation. src/AICopyPanel.tsx candidate scope/revision. | DS-06 split presentation while retaining one editor state; true table, code/stock column bulk, image last, default99 for new SKU only after contract check, image wall cleanup and volumetric display. Do not overwrite existing null quantities or recalculations. |
| Published | src/PublishedListingsPage.tsx separate scope, explicit initialization and guards; src/PublishedListingView.tsx family/gallery/secure image source; src/PublishedListingEditor.tsx rules and draft. | Preserve family/identity/API; common layout and filters later. |
| Orders | src/OrdersPage.tsx:1106 table, 1174/1317 native dialogs; src/ExpectedProfitPanel.tsx and src/OrderActualProfitPanel.tsx distinct finance actions; src/orders.css independent teal styles. | DS-03A basic colors only; #181 separate business UI review first; no FIN semantic changes. |
| Operations | src/OperationsPage.tsx:64–115 30s read-only poll, abort, scope freshness; 148–150 own selectors; 157–208 KPI/todo/activity. src/operationsFinancialDisplay.ts:44–70 three distinct sales/confirmed estimate/billing estimate, coverage, null guard. | DS-07 new aggregate contract before graphs; don't rename confirmed estimate into actual settlement. Retain existing API and scopes. |
| Settings & login | src/Login.tsx form; src/StoresPage.tsx authorization/connectivity; src/AccountSettingsPage.tsx password/AI/translation; src/TitleModeSettingsPage.tsx; src/ProductPricingSettingsPage.tsx; src/DesktopUpdates.tsx separate update controls; CSS accountSettings/titleModeSettings/productPricing. | DS-03A common visual roles; DS-04/06 component/grouping later; don't change auth, pricing, paid calls or updater. |
| After-sales | src/App.tsx:660–667 placeholder navigates to Operations. | Keep gated; no fake replies or empty functionality. |
| Image editor | src/ListingFieldsEditor.tsx 491–522 current preview/link editor, 596–600 SKU mini-images. src/PublishedListingView.tsx:120 read-only gallery. IMG-01A–E/02/004/005 ledger dependencies. Searches ImageStudio/onContextMenu/getContext found no hits, not exhaustive absence proof. | DS-08 local image tools incl. brush/rect/ellipse fill and pipette; non-destructive asset references, official diagnostic and cloud authorization separate. No actual editor claimed. |
| Task progress | src/listingSyncProgress.ts:28–46 switches discovered to processed; 180/200 to 1/200 can regress; src/ListingSyncMonitor.tsx existing poll; src/operationFeedback.ts singleton; src/OperationFeedbackToaster.tsx:30–31 indefinite loading, 5000ms notice. | Existing #186 cumulative work-unit fix and #187 task island; do not implement duplicate task store. |

## Source coverage supplement

In addition to the page paths above, inspected src/main.tsx (entry and CSS load order), package.json (React19/Tauri2/Ding0.0.9, no full UI/chart library), src/workbench.css, src/publishedListings.css, src/operations.css, src/motion.css. Additional CSS reads cover accountSettings.css, titleModeSettings.css, productPricing.css. Tests inspected: tests/editorUx.test.mjs, listingSyncProgress.test.mjs, operationsFinancialDisplay.test.mjs, motion.test.mjs, workbenchRules.test.mjs, listingFields.test.mjs; existing CI .github/workflows/ci.yml Desktop Frontend runs npm ci, explicit node tests, TypeScript/Vite build. These are source inspections only. Full inventory and remaining helpers, Rust, assets, test files, and runtime interactions are not certified. New inventory output must be checked against pinned baseline, not used as proof of semantic review by itself.

## Open PR coordination

| PR | Inspected HEAD | Scope |
|---|---|---|
| #186 | 0644b258 | progress formula/tests, monitor/toaster/published page |
| #187 | 56167467 | BackgroundTaskIsland/store/monitor/App/desktopShell.css; depends on #186 |
| #181 | cb0d1fdc | orders detail/ExpectedProfitPanel/orders.css/test |
| #179 | b7936156 | AI-03 backend contract only; separate |
| #156 | 786ea082 | release script; separate |
| #171 | 1a0eff29 | older completion audit; historical baseline eb691c6e; reconcile before merge |

All six open Draft at inspection. DS-03A CSS touches desktopShell/orders/workbench styles; coordinate #181/#187 when rebasing, preserve their behavior and do not merge them here. #186/#187 can proceed separately.

## Phases / acceptance

1. DS-03A root semantic tokens, common primary/focus/neutral/semantic state colors and representative existing CSS consumers; no layout, TS business, dependencies, native config or finance changes. Regression checks on token values, contrast, primary selectors and inventory; existing Desktop Frontend CI. No claim of complete style migration.
2. DS-03B icon/motion cleanup, DS-04 controls/UI Lab, DS-05 shell, DS-06 page migration, DS-07 aggregate-backed graphs, DS-08 Image Studio, DS-09 GUI/compatibility/performance/business acceptance. Each independent approval.
3. Remaining audit gate: retrieve actual tracked inventory, inspect gaps; screen evidence on Windows/macOS, DPI/IME/focus/error and runtime performance NOT_RUN. No release/production calls, migrations, tags, signing or OTA changes. DS-01 stays completed within its documentation scope; DS-02 static audit PARTIAL until full evidence, DS-03A can start under explicit owner authorization on bounded static findings.

