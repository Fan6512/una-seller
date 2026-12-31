import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { createRequire } from "node:module";
import { compileFunction } from "node:vm";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
const read = file => readFileSync(new URL("../src/" + file, import.meta.url), "utf8");

// This stylesheet uses plain balanced CSS blocks. Strip comments first so a
// brace inside a comment cannot extend the reduced-motion query.
function reducedMotionBlock(css) {
  css = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const query = /@media\s*\(\s*prefers-reduced-motion\s*:\s*reduce\s*\)\s*\{/g;
  const matches = [...css.matchAll(query)];
  assert.equal(matches.length, 1, "expected one reduced-motion media query");
  const start = matches[0].index + matches[0][0].length;
  let depth = 1;
  for (let i = start; i < css.length; i++) {
    if (css[i] === "{") depth++;
    if (css[i] === "}" && --depth === 0) return css.slice(start, i);
  }
  assert.fail("unterminated reduced-motion media query");
}
function assertReducedMotion(css) {
  const block = reducedMotionBlock(css);
  assert.match(block, /\*,\s*\*::before,\s*\*::after\s*\{[^}]*animation:\s*none\s*!important[^}]*transition:\s*none\s*!important/);
  assert.match(block, /dialog::backdrop\s*\{[^}]*animation:\s*none\s*!important[^}]*transition:\s*none\s*!important/);
  assert.doesNotMatch(block, /\*::after,\s*dialog::backdrop/);
}
test("motion tokens and reduced motion are shared and loaded after workbench styles", () => {
  const css = read("motion.css");
  assert.match(css, /--motion-standard:\s*160ms/);
  assert.match(css, /--motion-ease:\s*cubic-bezier/);
  assertReducedMotion(css);
  assert.ok(read("main.tsx").indexOf('import "./motion.css"') > read("main.tsx").indexOf('import "./workbench.css"'));
  for (const file of ["styles.css", "workbench.css", "orders.css", "publishedListings.css", "accountSettings.css", "titleModeSettings.css", "operations.css", "operationsInformation.css", "localImageEditor.css", "productWorkbook.css", "localBackgroundEditor.css"]) {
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
  assert.match(source, /animation\?\.cancel\(\)/);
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
  assert.match(shell, /\.una-feedback-layer \.tst-viewport\s*\{[^}]*inset:\s*var\(--desktop-toolbar-safe-top, 56px\) var\(--desktop-shell-gap, 0px\) 0 var\(--desktop-pane-start, 0px\)\s*!important/);
  assert.match(shell, /\.una-feedback-layer \.tst-viewport\s*\{[^}]*overflow:\s*hidden/);
  assert.match(shell, /--desktop-sidebar-width:\s*188px/);
  assert.match(shell, /--desktop-sidebar-width:\s*56px/);
});


// DS-03A: keep one visual contract; verify static colors and selectors without
// claiming browser rendering or accessibility acceptance.
const visualStyles = ["styles.css", "desktopShell.css", "workbench.css", "orders.css",
  "publicationHistory.css", "publishedListings.css", "operations.css", "operationsInformation.css", "accountSettings.css",
  "titleModeSettings.css", "productPricing.css", "productImage.css", "listingEditorTabs.css", "ui.css", "uiLab.css", "motion.css", "afterSales.css", "localImageEditor.css", "productWorkbook.css", "localBackgroundEditor.css", "tone-fonts.css"];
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
  assert.match(read("ProductPricingSettingsPage.tsx"), /<Button variant="primary" className="product-pricing-save"/);
  assert.match(read("ui.css"), /\.una-button-primary\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("orders.css"), /--order-primary:\s*var\(--ui-primary\)/);
  assert.match(read("orders.css"), /\.orders-tabs button\[aria-pressed="true"\]\s*\{[^}]*color:\s*var\(--ui-accent-text\)/);
  assert.match(read("desktopShell.css"), /\.desktop-alert-action\s*\{[^}]*background:\s*var\(--ui-primary\)/);
  assert.match(read("listingEditorTabs.css"), /\.listing-editor-tabs button\[aria-selected="true"\]\s*\{[^}]*color:\s*var\(--ui-accent-text\)/);
  assert.match(read("accountSettings.css"), /outline:\s*2px solid var\(--ui-focus\)/);
  assert.match(read("styles.css"), /select:focus-visible,\s*textarea:focus-visible/);
});

test("DS-08 local image editor uses the shared modal, bounded preview and accessible controls", () => {
  const css = read("localImageEditor.css");
  const editor = read("LocalImageEditor.tsx");
  // Keep the editor styling local and the checkerboard a preview background,
  // not a second visual theme or an image transformation.
  assert.match(editor, /import "\.\/localImageEditor\.css"/);
  assert.match(css, /\.una-dialog:has\(\.local-image-studio\)\s*\{[^}]*width:\s*min\(940px,\s*calc\(100vw\s*-\s*32px\)\)/);
  assert.match(css, /\.local-image-canvas\s*\{[^}]*background-color:\s*var\(--ui-surface\)[^}]*background-image:\s*repeating-conic-gradient\(var\(--ui-outline\)/);
  assert.match(css, /\.local-image-canvas canvas\s*\{[^}]*max-width:\s*100%[^}]*max-height:\s*48vh[^}]*object-fit:\s*contain/);
  assert.match(css, /@media\s*\(max-width:\s*680px\)\s*\{\s*\.local-image-workspace\s*\{[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\)\s*;?\s*\}/);
  assert.doesNotMatch(css, /#[\da-f]{3,8}\b|\b(?:animation|transition|will-change|filter)\s*:|outline\s*:\s*(?:none|0\b)/i);
  assert.match(editor, /import \{ Button, Field, NumberInput, Select \} from "\.\/ui"/);
  assert.match(editor, /import \{ Dialog \} from "\.\/uiInteractions"/);
  assert.match(editor, /<Dialog open title="本地图片编辑"[\s\S]*?returnFocusRef=\{trigger\}/);
  assert.match(editor, /<canvas ref=\{canvas\} aria-label=\{compare\?"原图预览":"编辑结果预览"\}/);
  assert.match(editor, /<Button variant="outline"[^>]*aria-pressed=\{compare\}/);
  assert.match(editor, /e\.nativeEvent\.isComposing[^\n]*e\.target instanceof HTMLInputElement[^\n]*e\.target instanceof HTMLSelectElement/);
  assert.match(editor, /disabled=\{compare\|\|pending\|\|!!issue\|\|!!paintFault\|\|busy\}/);
  assert.match(editor, /role="status"/);
});

test("IMG-02 pure background tool uses local semantic styles and shared modal controls",()=>{
  const css=read("localBackgroundEditor.css"),editor=read("LocalBackgroundEditor.tsx");
  assert.match(css,/\.una-dialog:has\(\.background-editor\)\s*\{[^}]*width:\s*min\(940px,\s*calc\(100vw\s*-\s*32px\)\)/);
  assert.match(css,/\.background-preview\s*\{[^}]*background-color:\s*var\(--ui-surface\)[^}]*background-image:\s*repeating-conic-gradient\(var\(--ui-outline\)/);
  assert.match(css,/\.background-preview canvas\s*\{[^}]*max-width:\s*100%[^}]*max-height:\s*40vh[^}]*object-fit:\s*contain/);
  assert.match(css,/@media\s*\(max-width:\s*680px\)\s*\{\s*\.background-previews,\.background-fields\s*\{[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\)\s*;?\s*\}/);
  assert.doesNotMatch(css,/#[\da-f]{3,8}\b|\b(?:animation|transition|will-change|filter)\s*:|outline\s*:\s*(?:none|0\b)/i);
  assert.match(editor,/import \{ Button, Field, NumberInput, Select \} from "\.\/ui"/);
  assert.match(editor,/import \{ Dialog \} from "\.\/uiInteractions"/);
  assert.match(editor,/<Dialog open title="本地背景去除（纯色）"[\s\S]*?returnFocusRef=\{trigger\}/);
  assert.match(editor,/aria-label="原图预览"/);assert.match(editor,/aria-label="背景去除预览"/);
  assert.match(editor,/disabled=\{busy\|\|!selection\?\.removed\|\|!selection\?\.remaining\|\|!!paintError\}/);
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
  const actions = source.match(/<div className="published-sync-actions">([\s\S]*?)<\/div>/)?.[1];
  assert.ok(actions, "full-store sync action container");
  // The independent collapse control may precede the original primary action.
  assert.match(actions, /<button className="primary-action" type="button" onClick=\{\(\) => void start\(\)\}\s*disabled=\{store\.operations_enabled===false \|\| !verified \|\| installingUpdate \|\| busy \|\| loading \|\| !!active \|\| !!needsReview\}>/);
  assert.match(actions, /<Button size="compact" variant="secondary" onClick=\{\(\) => setExpandedRun\(expanded \? null : status!\.id\)\}\s*aria-expanded=\{expanded\}>/);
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


// DS-03B: render the actual typed icon module with the existing React/TS
// toolchain; this checks output semantics without claiming native GUI coverage.
test("DS-03B shared SVG icons render decorative currentColor line artwork at approved sizes", () => {
  const output = ts.transpileModule(read("Icon.tsx"), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const exports = {};
  compileFunction(output, ["require", "exports"])(createRequire(import.meta.url), exports);
  const names = exports.iconNames;
  assert.ok(names.length > 0);
  assert.equal(new Set(names).size, names.length);
  // Names are derived from the actual glyph registry, never a frozen count.
  console.log("DS03B_ICON_RENDER_COMBINATIONS=" + names.length * 5);
  for (const name of names) {
    for (const size of [14, 16, 18, 20, 24]) {
      const markup = renderToStaticMarkup(createElement(exports.default, { name, size }));
      assert.ok(markup.startsWith("<svg "), name);
      for (const expected of ['width="' + size + '"', 'height="' + size + '"',
        'viewBox="0 0 24 24"', 'fill="none"', 'stroke="currentColor"',
        'stroke-width="1.8"', 'stroke-linecap="round"', 'stroke-linejoin="round"',
        'aria-hidden="true"', 'focusable="false"']) assert.ok(markup.includes(expected), name + ": " + expected);
      assert.match(markup, /<(?:path|circle|rect)\b/, name);
      assert.doesNotMatch(markup, /<title|<script|<image|href=|tabindex=/i);
    }
  }
});
test("DS-03B existing shell and editor icons share one renderer and keep accessible controls", () => {
  for (const file of ["App.tsx", "DesktopSidebar.tsx", "ListingFieldsEditor.tsx", "PublishedListingView.tsx", "OrdersPage.tsx"]) {
    const source = read(file);
    assert.match(source, /import Icon from "\.\/Icon"/, file);
    assert.doesNotMatch(source, /<svg\b|function (?:NavIcon|Icon)\(/, file);
    for (const [, size] of source.matchAll(/<Icon\b[^>]*size=\{(\d+)\}/g)) {
      assert.ok([14, 16, 18, 20, 24].includes(Number(size)), file + ": " + size);
    }
  }
  assert.match(read("DesktopSidebar.tsx"), /aria-label=\{item\.label\}[\s\S]*?<Icon name=\{item\.id === "history" \? "orders" : item\.id === "published" \? "box" : item\.id\}/);
  assert.match(read("OrdersPage.tsx"), /aria-label="关闭订单详情" onClick=\{closeOrder\}><Icon name="close"/);
  assert.match(read("OrdersPage.tsx"), /aria-label="关闭采购关联"[^>]*onClick=\{closePurchase\}><Icon name="close"/);
  const gallery=read("ListingGalleryWall.tsx");
  assert.match(gallery,/import \{ Dialog, IconButton \} from "\.\/uiInteractions"/);
  assert.match(gallery,/<IconButton[^>]*icon="close"[^>]*label=\{"删除第 "\+\(i\+1\)\+" 张图片"\}/);
  assert.match(gallery,/aria-label=\{"预览第 "\+\(i\+1\)\+" 张商品图片"/);
  assert.match(gallery,/<Field label="展示位置">/);
  assert.doesNotMatch(gallery,/<svg\b|listing-gallery-actions|listing-gallery-number/);
  assert.doesNotMatch(read("motion.css"),/listing-gallery-actions|listing-gallery-preview/);
  assert.match(read("styles.css"), /\.una-icon\s*\{[^}]*flex:\s*none;[^}]*vertical-align:\s*middle/);
});
test("DS-03B reduced motion is scoped and detects displaced backdrop rule", () => {
  const css = read("motion.css");
  assert.match(css, /--motion-hover:\s*120ms/);
  assert.match(css, /:hover:not\(:active\):not\(:disabled\)\s*\{[^}]*transition-duration:\s*var\(--motion-hover\)/);
  assertReducedMotion(css);
  const backdrop = reducedMotionBlock(css).match(/dialog::backdrop\s*\{[^}]*\}/)[0];
  const outside = css.replace(backdrop, "") + "\n" + backdrop;
  assert.throws(() => assertReducedMotion(outside), { name: "AssertionError" });
  assert.throws(() => assertReducedMotion(css.replace(backdrop, "")), { name: "AssertionError" });
});

// Execute the actual transpiled MotionValue effects with a small synchronous
// hook harness; no DOM or new test dependency. This is API/cleanup behavior
// testing, not native WebView or React scheduler integration testing.
function motionHarness(options = {}) {
  const refs = [], effects = [], animations = [], removed = [];
  let refIndex = 0, effectIndex = 0, pending = [], listener;
  let matches = !!options.reduced;
  let registrations = 0;
  const add = callback => {
    registrations++;
    listener = callback;
    if (options.addThrows) throw new Error("register");
  };
  const remove = callback => {
    removed.push(callback);
    if (options.removeThrows) throw new Error("remove");
    if (listener === callback) listener = undefined;
  };
  const media = {
    get matches() {
      if (options.matchesThrows) throw new Error("matches");
      return matches;
    },
    ...(options.listener === "none" ? {} : options.listener === "legacy"
      ? { addListener: add, removeListener: remove }
      : { addEventListener: (_, cb) => add(cb), removeEventListener: (_, cb) => remove(cb) }),
  };
  const window = options.noWindow ? undefined : options.noMatchMedia ? {} : {
    matchMedia: () => {
      if (options.queryThrows) throw new Error("query");
      return media;
    },
  };
  const node = options.noAnimate ? {} : {
    animate: (frames, timing) => {
      if (options.animateThrows) throw new Error("animate");
      const a = { frames, timing, playState: "running", cancels: 0, cancel() {
        this.cancels++;
        if (options.cancelThrows) throw new Error("cancel");
        this.playState = "idle";
      }};
      animations.push(a);
      return a;
    },
  };
  const react = {
    useRef(initial) {
      const i = refIndex++;
      if (!refs[i]) refs[i] = { current: initial };
      return refs[i];
    },
    useLayoutEffect(setup, deps) {
      const i = effectIndex++;
      const old = effects[i];
      if (!old || deps.some((v, j) => !Object.is(v, old.deps[j]))) {
        pending.push(() => {
          old?.cleanup?.();
          effects[i] = { deps, cleanup: setup() };
        });
      }
    },
  };
  const require = createRequire(import.meta.url);
  const output = ts.transpileModule(read("motion.tsx"), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const exports = {};
  compileFunction(output, ["require", "exports", "window", "getComputedStyle"])(
    name => name === "react" ? react : require(name), exports, window,
    () => {
      if (options.styleThrows) throw new Error("computed style");
      return { opacity: ".8", getPropertyValue: key => key === "--motion-standard" ? "160ms" : "ease-out" };
    });
  return {
    animations, removed,
    registrations: () => registrations,
    listener: () => listener,
    render(value) {
      refIndex = effectIndex = 0;
      pending = [];
      const element = exports.MotionValue({ value });
      assert.equal(element.props.children, value, "exact value before effects");
      refs[0].current = node;
      for (const run of pending) run();
      return element.props.children;
    },
    reduce(value) { matches = value; listener?.(); },
    unmount() { for (const effect of effects) effect.cleanup?.(); },
  };
}

test("DS-03B MotionValue executes modern and legacy subscriptions and cancels on preference change or unmount", () => {
  for (const listener of ["modern", "legacy"]) {
    const h = motionHarness({ listener });
    assert.equal(h.render(10), 10);
    assert.equal(h.animations.length, 0);
    assert.equal(h.registrations(), 1);
    assert.equal(h.render(11), 11);
    assert.equal(h.animations.length, 1);
    assert.equal(h.animations[0].timing.duration, 160);
    h.render(12);
    assert.equal(h.animations[0].cancels, 1);
    assert.equal(h.animations[1].frames[0].opacity, .8);
    h.reduce(true);
    assert.equal(h.animations[1].cancels, 1);
    h.render(13);
    assert.equal(h.animations.length, 2);
    h.reduce(false);
    h.render(14);
    assert.equal(h.animations.length, 3);
    h.unmount();
    assert.equal(h.animations[2].cancels, 1);
    assert.equal(h.removed.length, 1);
    assert.equal(h.listener(), undefined);
  }
});

test("DS-03B MotionValue remains static with unavailable or throwing motion APIs", () => {
  for (const options of [
    { noWindow: true }, { noMatchMedia: true }, { listener: "none" }, { reduced: true },
    { queryThrows: true }, { matchesThrows: true }, { addThrows: true },
    { listener: "legacy", addThrows: true }, { noAnimate: true },
    { animateThrows: true }, { styleThrows: true },
    { addThrows: true, removeThrows: true },
  ]) {
    const h = motionHarness(options);
    assert.equal(h.render("before"), "before");
    assert.equal(h.render("after"), "after");
    assert.equal(h.animations.length, 0, JSON.stringify(options));
    h.unmount();
    if (options.addThrows) assert.equal(h.removed.length, 1, "attempt partial registration cleanup");
  }
});

test("Product workbook reuses shared modal, controls and semantic table boundaries without custom motion", () => {
  const css = read("productWorkbook.css");
  const view = read("ProductWorkbookAction.tsx");
  assert.match(css, /\.product-excel-panel fieldset,\.product-excel-diff\{[^}]*overflow:auto;[^}]*border:1px solid var\(--ui-control-border\)/);
  assert.match(css, /\.product-excel-panel td,\.product-excel-panel th\{[^}]*white-space:pre-wrap/);
  assert.doesNotMatch(css, /(?:animation|transition|will-change|outline)\s*:/);
  assert.match(view, /import \{ Button \} from "\.\/ui"/);
  assert.match(view, /import \{ Dialog \} from "\.\/uiInteractions"/);
  assert.match(view, /returnFocusRef=\{trigger\}/);
  assert.match(view, /<Button ref=\{trigger\} variant="outline" size="compact" disabled=\{disabled\}/);
});

test("DS-03B MotionValue cleanup attempts cancellation despite failing removal or cancellation", () => {
  for (const options of [
    { removeThrows: true }, { listener: "legacy", removeThrows: true },
    { cancelThrows: true }, { removeThrows: true, cancelThrows: true },
  ]) {
    const h = motionHarness(options);
    h.render(1);
    h.render(2);
    const stale = h.listener();
    h.unmount();
    assert.equal(h.removed.length, 1);
    assert.equal(h.animations[0].cancels, 1);
    stale?.();
    assert.equal(h.animations[0].cancels, 1, "late callback is inert");
  }
});
