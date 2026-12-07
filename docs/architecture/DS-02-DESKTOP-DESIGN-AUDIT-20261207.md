# DS-02 — Desktop design system source audit (2026-12-07 北京时间)

## Scope and evidence

Baseline `7449e975bb86ec52610ab0299414798bda26c9bf` (main). DS-01 #192 merged at a3895937; compared with previous audit baseline 59b99348: only FEATURE-STATUS changed, no desktop source changes. Review against [UNA Design System V1.0](../product/UNA-DESIGN-SYSTEM-V1.0.md) and AGENTS.md. This is a static review, not GUI, deployment or platform acceptance.

Evidence method: pinned-SHA GitHub file reads and targeted source/test inspection; open PR file lists. Initially directory enumeration and local Git network were unavailable. The missing denominator is now recovered from the DS-03A existing Desktop Frontend CI: [job 146308642995](https://github.com/Fan6512/una-seller/actions/runs/47721065655/job/146308642995), HEAD ebd20da2, test "DS-02 tracked desktop inventory evidence in repository CI" PASS, 101 tracked paths. Compare 7449e975..ebd20da2 has only modified files (no added/deleted/renamed paths); main was still 7449e975 at reconciliation, so the manifest applies to the pinned audit baseline. All 101 paths are accounted for below. All 69 front-end source files and 17 test sources have been fetched and inspected for this design scope, as have 13 native/config/doc/asset/license files; two generated lockfiles have identity/header review only. This is file-level static coverage, not exhaustive line-by-line business/security/dependency validation. No local build, real Windows/macOS screenshots or performance measurements were run. The separate DS-03A candidate's first hosted npm ci, existing tests, new visual tests, and TypeScript/Vite build passed; Windows native build skipped by scope.

## Findings and implementation map

| Area | Static evidence (apps/desktop unless noted) | Disposition |
|---|---|---|
| Tokens | src/styles.css:1–17 nine existing --ui colors, primary blue at 585; distinct literal hex strings in styles.css 141, orders.css 136, workbench.css 33, publishedListings.css 32, accountSettings.css 14, desktopShell.css 7, titleModeSettings.css 5, productPricing.css 4, operations.css 1, listingEditorTabs.css 0, motion.css 0. Counts per file include fallback/variable definitions, not defects. | DS-03A: one canonical root; primary carbon vs interactive blue; semantic state pairs and neutral surfaces; migrate role-specific selectors, not blindly replace all colors. |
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

## File coverage reconciliation (101/101 tracked paths classified)

The 101-path manifest is a point-in-time snapshot for fixed audit baseline `7449e975`, not a permanent file-count gate. New components and other tracked files are expected to change the denominator. CI emits the current manifest and checks stylesheet coverage; a later audit must regenerate and reconcile its own pinned inventory rather than claim ongoing 101/101 coverage or require a fixed count.

| Group | Count | Coverage |
|---|---:|---|
| Front-end source | 69 | Source read; entrypoint, pages, helper/API contracts, all 11 CSS files reviewed for design impact |
| Test sources | 17 | Test intent/coverage read; hosted execution evidence for DS-03A separate |
| Tauri | 7 | Config/permissions/build/tracking/version boundaries inspected; Cargo.lock header only |
| Other | 8 | Entry HTML, package manifest, TS/Vite config, README, icon, Ding license inspected; package-lock.json header only |
| Total | 101 | Exact path-set reconciliation, 99 source/config/test/doc/asset paths inspected in design scope, two lockfiles metadata-only |

Additional findings from remaining files:
- listingEditorTabs.css was the missing stylesheet: already uses root tokens, but selected tab uses neutral text/surface; DS-03A adds the approved blue selection and shared focus/radius. All 11 tracked stylesheets included in visual test; no new theme.
- editorUx.ts retains first-image normalization and SKU image reuse; listingFields.ts keeps typed limits and NFC title counts; variantCombinationPreview.ts marks duplicate/incomplete combinations. Reuse; no API/cost/validation rewrite.
- publishedGalleryLayout.ts, publishedImageSource.ts, publishedMetadataLabels.ts, publishedDraftGuard.ts retain geometry, HTTPS cover/fallback, identifier-safe translations and discard guard. productDateFilters.ts retains Beijing day/date semantics.
- operationFeedbackContext.ts, motion.tsx and DevelopmentDiagnostics.tsx are existing shared feedback/context, reduced-motion numeric cue and gated development diagnostics, not a new UI Lab. OrderProfitCard.tsx composes distinct estimate/actual panels; TranslatedOrderTitle.tsx uses session-scoped cache and abort. Keep boundaries.
- accountServices/auth/collections/ownProducts/productPricing/orders/orderPurchases/stores/API errors/storeLoginCheck/titleModePreference/workbenchGuard/workbenchRules are existing request, scope, storage, save and error contracts; no DS-03A business TS changes. operationsMessageDisplay keeps unknown/partial counts separate.
- Tauri entry and tracking implement native commands/updater and constrained official carrier navigation; permissions/config, icon/license and lockfiles stay untouched. New UI features must not expand native capability or network/CSP without separate review.
- 17 test sources classified; existing coverage for category/form, workbench, images, financial display, scope, version, API errors, progress and motion retained. DS-03A adds static token contrast/selector/inventory checks in existing motion test without new workflow. It is not screenshot or native UI testing.

<details>
<summary>Exact tracked path manifest — relative to apps/desktop/</summary>

```text
README.md
app-icon.svg
index.html
package-lock.json
package.json
public/ding.LICENSE.txt
src-tauri/Cargo.lock
src-tauri/Cargo.toml
src-tauri/build.rs
src-tauri/capabilities/default.json
src-tauri/src/main.rs
src-tauri/src/tracking.rs
src-tauri/tauri.conf.json
src/AICopyPanel.tsx
src/AccountSettingsPage.tsx
src/App.tsx
src/CategoryAttributesForm.tsx
src/DesktopSidebar.tsx
src/DesktopUpdates.tsx
src/DevelopmentDiagnostics.tsx
src/ExpectedProfitPanel.tsx
src/ListingFieldsEditor.tsx
src/ListingSyncMonitor.tsx
src/Login.tsx
src/OperationFeedbackToaster.tsx
src/OperationsPage.tsx
src/OrderActualProfitPanel.tsx
src/OrderProfitCard.tsx
src/OrdersPage.tsx
src/OwnProductsPage.tsx
src/ProductGroupsPage.tsx
src/ProductPricingSettingsPage.tsx
src/PublishedListingEditor.tsx
src/PublishedListingView.tsx
src/PublishedListingsPage.tsx
src/StoresPage.tsx
src/TitleModeSettingsPage.tsx
src/TranslatedOrderTitle.tsx
src/WorkingDraftEditor.tsx
src/accountServices.ts
src/accountSettings.css
src/apiErrors.ts
src/auth.ts
src/collections.ts
src/desktopShell.css
src/desktopVersion.ts
src/editorUx.ts
src/listingEditorTabs.css
src/listingFields.ts
src/listingSyncProgress.ts
src/main.tsx
src/motion.css
src/motion.tsx
src/operationFeedback.ts
src/operationFeedbackContext.ts
src/operations.css
src/operationsFinancialDisplay.ts
src/operationsMessageDisplay.ts
src/orderPurchases.ts
src/orders.css
src/orders.ts
src/ownProducts.ts
src/productDateFilters.ts
src/productPricing.css
src/productPricing.ts
src/publishedDraftGuard.ts
src/publishedGalleryLayout.ts
src/publishedImageSource.ts
src/publishedListings.css
src/publishedMetadataLabels.ts
src/storeLoginCheck.ts
src/stores.ts
src/styles.css
src/titleModePreference.ts
src/titleModeSettings.css
src/variantCombinationPreview.ts
src/vite-env.d.ts
src/workbench.css
src/workbenchGuard.ts
src/workbenchRules.ts
src/workbenchSplit.tsx
src/workbenchSplitLayout.ts
tests/apiErrors.test.mjs
tests/categoryAttributes.test.mjs
tests/desktopVersion.test.mjs
tests/editorUx.test.mjs
tests/listingFields.test.mjs
tests/listingSyncProgress.test.mjs
tests/motion.test.mjs
tests/operationFeedback.test.mjs
tests/operationsFinancialDisplay.test.mjs
tests/operationsMessageDisplay.test.mjs
tests/ordersScope.test.mjs
tests/ownProductsUiCopy.test.mjs
tests/productGroupsUiCopy.test.mjs
tests/productPricingUi.test.mjs
tests/publishedImageSource.test.mjs
tests/variantCombinationPreview.test.mjs
tests/workbenchRules.test.mjs
tsconfig.json
vite.config.ts
```

</details>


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
3. DS-02 tracked-file inventory and design-scope static coverage COMPLETE (101/101 classified; lockfile metadata only). Real screen evidence on Windows/macOS, DPI/IME/focus/error, runtime performance and business write acceptance NOT_RUN; dependency/security audit not claimed. No release/production calls, migrations, tags, signing or OTA changes. DS-01 stays completed within its documentation scope; DS-03A explicitly authorized and tracked in #195; do not mark either merged or GUI-accepted until evidence/approval. #193 remains Draft for independent review.

