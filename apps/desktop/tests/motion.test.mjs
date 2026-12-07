import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
const read = file => readFileSync(new URL("../src/" + file, import.meta.url), "utf8");
test("motion tokens and reduced motion are shared and loaded after workbench styles", () => {
  const css = read("motion.css");
  assert.match(css, /--motion-standard:\s*160ms/);
  assert.match(css, /--motion-ease:\s*cubic-bezier/);
  assert.match(css, /prefers-reduced-motion:\s*reduce[\s\S]*animation:\s*none\s*!important[\s\S]*transition:\s*none\s*!important/);
  assert.ok(read("main.tsx").indexOf('import "./motion.css"') > read("main.tsx").indexOf('import "./workbench.css"'));
  for (const file of ["styles.css", "workbench.css", "orders.css", "publishedListings.css", "accountSettings.css", "titleModeSettings.css"]) {
    assert.doesNotMatch(read(file), /\b(?:animation|transition)\s*:/, file);
  }
});
test("no layout transitions, blanket compositor hints, or animated table rows", () => {
  const css = read("motion.css").replace(/\/\*[\s\S]*?\*\//g, "");
  const allowed = new Set(["background-color", "border-color", "color", "opacity", "transform"]);
  for (const [, properties] of css.matchAll(/transition-property:\s*([^;]+);/g)) {
    for (const property of properties.split(",").map(s => s.trim())) assert.ok(allowed.has(property), property);
  }
  assert.doesNotMatch(css, /will-change\s*:|transition:\s*all\b/);
  assert.doesNotMatch(css, /(?:tbody\s+tr|product-card-grid\s+article)[^{]*\{[^}]*animation\s*:/);
});
test("numeric cues keep exact text and cancel on reduced motion or unmount", () => {
  const source = read("motion.tsx");
  assert.match(source, /\{value\}<\/span>/);
  assert.match(source, /running\.current\?\.cancel\(\)/);
  assert.match(source, /prefers-reduced-motion: reduce/);
  assert.doesNotMatch(source, /requestAnimationFrame|setInterval|setTimeout/);
});


test("Ding is anchored to the responsive desktop content pane rather than the removed topbar", () => {
  const app = read("App.tsx");
  const shell = read("desktopShell.css");
  const adapter = read("OperationFeedbackToaster.tsx");
  assert.match(app, /className="desktop-content">\s*<OperationFeedbackToaster\b/);
  assert.equal((app.match(/<OperationFeedbackToaster\b/g) ?? []).length, 1);
  assert.doesNotMatch(app, /className="topbar\b/);
  assert.doesNotMatch(adapter, /\.topbar|--una-feedback-top|ResizeObserver/);
  assert.match(shell, /\.una-feedback-layer \.tst-viewport\s*\{[^}]*inset:\s*0 0 0 var\(--desktop-sidebar-width, 0px\)/);
  assert.match(shell, /\.una-feedback-layer \.tst-viewport\s*\{[^}]*overflow:\s*hidden/);
  assert.match(shell, /--desktop-sidebar-width:\s*184px/);
  assert.match(shell, /--desktop-sidebar-width:\s*84px/);
});


// DS-03A: keep one visual contract; verify static colors and selectors without
// claiming browser rendering or accessibility acceptance.
const visualStyles = ["styles.css", "desktopShell.css", "workbench.css", "orders.css",
  "publishedListings.css", "operations.css", "accountSettings.css",
  "titleModeSettings.css", "productPricing.css", "listingEditorTabs.css", "motion.css"];
const rootTokens = () => new Map([...read("styles.css").matchAll(/(--ui-[\w-]+):\s*([^;]+);/g)]
  .map(([, name, value]) => [name, value.trim()]));
function luminance(hex) {
  assert.match(hex, /^#[\da-f]{6}$/i);
  const channels = hex.slice(1).match(/../g).map(value => parseInt(value, 16) / 255)
    .map(value => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4);
  return channels[0] * .2126 + channels[1] * .7152 + channels[2] * .0722;
}
function contrast(a, b) {
  const [lo, hi] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (hi + .05) / (lo + .05);
}
test("DS-03A uses one light-first semantic token source and separates actions from selection", () => {
  const tokens = rootTokens();
  assert.equal(tokens.get("--ui-primary"), "#1d1d1f");
  assert.equal(tokens.get("--ui-accent"), "#0071e3");
  assert.equal(tokens.get("--ui-accent-text"), "#0066cc");
  assert.equal(tokens.get("--ui-focus"), "var(--ui-accent)");
  assert.match(read("styles.css"), /color-scheme:\s*light/);
  for (const file of visualStyles.slice(1)) {
    assert.doesNotMatch(read(file), /--ui-[\w-]+\s*:/, file);
  }
  const defined = [...read("styles.css").matchAll(/(--ui-[\w-]+):\s*([^;]+);/g)];
  assert.equal(defined.length, tokens.size, "duplicate root token");
  for (const file of visualStyles) {
    for (const [, name] of read(file).matchAll(/var\((--ui-[\w-]+)\s*\)/g)) {
      assert.ok(tokens.has(name), file + ": " + name);
    }
  }
});
test("DS-03A candidate text and control colors meet static contrast targets", () => {
  const tokens = rootTokens();
  const pairs = [
    ["text", "surface"], ["muted", "surface"], ["muted", "elevated"], ["muted", "canvas"], ["muted", "selection"], ["muted", "hover"],
    ["neutral", "navigation"], ["neutral", "hover"], ["accent-text", "surface"],
    ["accent-text", "selection"], ["on-primary", "primary"], ["on-primary", "primary-hover"], ["on-primary", "primary-pressed"],
    ["disabled-text", "disabled-bg"], ["on-primary", "warning"],
    ...["success", "progress", "warning", "danger", "neutral", "ai"].map(role => [role, role + "-bg"]),
  ];
  for (const [fg, bg] of pairs) {
    const ratio = contrast(tokens.get("--ui-" + fg), tokens.get("--ui-" + bg));
    assert.ok(ratio >= 4.5, fg + "/" + bg + ": " + ratio.toFixed(3));
  }
  for (const fg of ["accent", "control-border"]) {
    for (const bg of ["surface", "elevated"]) {
      const ratio = contrast(tokens.get("--ui-" + fg), tokens.get("--ui-" + bg));
      assert.ok(ratio >= 3, fg + "/" + bg + ": " + ratio.toFixed(3));
    }
  }
});
test("DS-03A existing primary actions, order filters and focus use their semantic roles", () => {
  assert.match(read("styles.css"), /\.login-submit,\s*\.primary-button,\s*\.page-actions button\.primary-action,\s*\.published-sync-actions button\.primary-action\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("styles.css"), /\.login-submit:disabled,\s*\.primary-button:disabled,[^{]*\{[^}]*background:\s*var\(--ui-disabled-bg\)/);
  assert.match(read("workbench.css"), /\.workbench-guard-actions \.workbench-guard-save\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("publishedListings.css"), /\.published-save-button\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("productPricing.css"), /\.product-pricing-save\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("orders.css"), /--order-primary:\s*var\(--ui-primary\)/);
  assert.match(read("orders.css"), /\.orders-tabs button\[aria-pressed="true"\]\s*\{[^}]*color:\s*var\(--ui-accent-text\)/);
  assert.match(read("desktopShell.css"), /\.desktop-alert-action\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("listingEditorTabs.css"), /\.listing-editor-tabs button\[aria-selected="true"\]\s*\{[^}]*color:\s*var\(--ui-accent-text\)/);
  assert.match(read("accountSettings.css"), /outline:\s*2px solid var\(--ui-focus\)/);
  assert.match(read("styles.css"), /select:focus-visible,\s*textarea:focus-visible/);
});

test("DS-02 tracked desktop inventory evidence in repository CI", { skip: process.env.GITHUB_ACTIONS !== "true" }, () => {
  const cwd = fileURLToPath(new URL("../../../", import.meta.url));
  const raw = execFileSync("git", ["ls-files", "-z", "--", "apps/desktop"], { cwd, encoding: "utf8" });
  const paths = raw.split("\0").filter(Boolean).sort();
  assert.ok(paths.includes("apps/desktop/src/main.tsx"));
  assert.ok(paths.includes("apps/desktop/src-tauri/tauri.conf.json"));
  assert.equal(new Set(paths).size, paths.length);
  assert.deepEqual(paths.filter(path => path.startsWith("apps/desktop/src/") && path.endsWith(".css")),
    visualStyles.map(file => "apps/desktop/src/" + file).sort(), "tracked CSS must be covered by the visual contract test");
  // Current tracked-path snapshot, not a fixed file-count gate or proof of review.
  // New source files are expected; subsequent audits reconcile their own baseline.
  console.log("DS02_TRACKED_DESKTOP_COUNT=" + paths.length);
  console.log("DS02_TRACKED_DESKTOP_PATHS=" + JSON.stringify(paths));
});

test("DS-03A full-store sync action has shared default, hover, pressed and disabled styles", () => {
  const source = read("PublishedListingsPage.tsx");
  assert.match(source, /<div className="published-sync-actions">\s*<button className="primary-action"[^>]*onClick=\{\(\) => void start\(\)\}/);
  // Check selector and declarations in the same rule, not just token presence.
  const css = read("styles.css");
  for (const [suffix, bg, fg] of [
    ["", "primary", "on-primary"],
    [":hover:not(:disabled)", "primary-hover", "on-primary"],
    [":active:not(:disabled)", "primary-pressed", null],
    [":disabled", "disabled-bg", "disabled-text"],
  ]) {
    const selector = ".published-sync-actions button.primary-action" + suffix;
    const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter(([, selectors]) =>
      selectors.split(",").some(value => value.trim() === selector));
    assert.equal(rules.length, 1, selector);
    const declarations = rules[0][2];
    assert.ok(declarations.includes("background: var(--ui-" + bg + ")"), selector);
    assert.ok(declarations.includes("border-color: var(--ui-" + bg + ")"), selector);
    if (fg) assert.ok(declarations.includes("color: var(--ui-" + fg + ")"), selector);
  }
});
test("DS-03A exception colors stay distinct from neutral cancellation", () => {
  const css = read("orders.css");
  assert.match(css, /\.orders-status\s*\{[^}]*background:\s*var\(--ui-neutral-bg\)[^}]*color:\s*var\(--ui-neutral\)/);
  assert.match(css, /\.orders-status\.refunded,\s*\.orders-status\.logistics_exception\s*\{[^}]*background:\s*var\(--ui-danger-bg\)[^}]*color:\s*var\(--ui-danger\)/);
  assert.doesNotMatch(css, /\.orders-status\.cancelled\s*\{/);
});
test("DS-03A pricing tier uses shared motion and search focus has one outline", () => {
  assert.match(read("motion.css"), /\.product-pricing-tier,[^{]*\{[^}]*transition-property:\s*background-color,\s*border-color,[^}]*transition-duration:\s*var\(--motion-standard\)/);
  assert.doesNotMatch(read("productPricing.css"), /\btransition\s*:/);
  const focus = [...read("styles.css").matchAll(/\.search-box:focus-within\s*\{([^}]*)\}/g)];
  assert.equal(focus.length, 1);
  assert.match(focus[0][1], /outline:\s*2px solid var\(--ui-focus\)/);
  assert.doesNotMatch(focus[0][1], /box-shadow/);
});
