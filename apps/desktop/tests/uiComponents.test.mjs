import "./copyReceiptRecovery.cases.mjs";
import assert from "node:assert/strict";
import { test } from "node:test";
import { readFileSync, readdirSync, existsSync } from "node:fs";
import { createRequire } from "node:module";
import { compileFunction } from "node:vm";
import { createElement as h } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";

const read = path => readFileSync(new URL("../" + path, import.meta.url), "utf8");
const require = createRequire(import.meta.url);
const source = read("src/ui.tsx");
const compiled = ts.transpileModule(source, {
  compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
function load(reactOverride) {
  const exports = {};
  compileFunction(compiled, ["require", "exports"])(name =>
    name.endsWith(".css") ? {} : name === "react" && reactOverride ? reactOverride : require(name), exports);
  return exports;
}
const ui = load();
const markup = (Component, props, children) => renderToStaticMarkup(h(Component, props, children));

test("DS-04A Button preserves native type, click contract, loading width and disabled semantics", () => {
  for (const variant of ["primary", "secondary", "outline", "ghost", "destructive"]) {
    const html = markup(ui.Button, { variant }, "动作");
    assert.match(html, /type="button"/);
    assert.ok(html.includes("una-button-" + variant));
    assert.match(html, />动作<\/span>/);
  }
  const click = () => {};
  const button = ui.Button({ type: "submit", loading: true, onClick: click, children: "保存" });
  assert.equal(button.props.type, "submit");
  assert.equal(button.props.disabled, true);
  assert.equal(button.props.onClick, click);
  const html = markup(ui.Button, { loading: true, size: "important" }, "保存");
  assert.match(html, /disabled=""/);
  assert.match(html, /aria-busy="true"/);
  assert.match(html, /una-size-important/);
  assert.match(html, /una-button-label">保存/);
  assert.match(html, /una-button-spinner" aria-hidden="true"/);
  const css = read("src/ui.css");
  assert.match(css, /\.una-button\s*\{[^}]*padding:\s*4px calc\(var\(--ui-space-12\) \+ var\(--ui-space-8\)\)/);
  assert.match(css, /\.una-button-spinner\s*\{[^}]*position:\s*absolute/);
  assert.doesNotMatch(css, /\.una-button-label-loading|\.una-button-loading/);
  assert.match(css, /\.una-button:disabled:not\(\[aria-busy="true"\]\)\s*\{[^}]*background:\s*var\(--ui-disabled-bg\)/);
  assert.match(css, /\.una-button\[aria-busy="true"\]:disabled\s*\{[^}]*cursor:\s*wait/);
  assert.match(read("src/motion.css"), /\.spinner,\s*\.una-button-spinner\s*\{[^}]*animation:\s*una-spin/);
  for (const variant of ["primary", "secondary", "outline", "ghost", "destructive"]) {
    for (const size of ["compact", "standard", "important"]) {
      const normal = ui.Button({ variant, size, children: "保存" });
      const busy = ui.Button({ variant, size, loading: true, children: "保存" });
      const disabled = ui.Button({ variant, size, disabled: true, children: "保存" });
      assert.equal(busy.props.className, normal.props.className);
      assert.equal(disabled.props.className, normal.props.className);
      assert.equal(busy.props.children[0].props.children, "保存");
      assert.equal(busy.props.disabled, true);
      assert.equal(busy.props["aria-busy"], true);
      assert.equal(disabled.props.disabled, true);
      assert.equal(disabled.props["aria-busy"], undefined);
    }
  }
});

test("DS-04A Field binds label, required, unit and descriptions to a stable native control", () => {
  // Use a component directly since Field uses a render prop rather than ordinary children.
  const rendered = renderToStaticMarkup(h(ui.Field, {
    id: "cost", label: "采购成本", unit: "CNY", required: true, hint: "提示", error: "错误",
  }, binding => h(ui.NumberInput, { ...binding, value: "16.80", readOnly: true })));
  assert.ok(rendered.includes('for="cost"'));
  assert.ok(rendered.includes('id="cost"'));
  assert.ok(rendered.includes('aria-describedby="cost-hint cost-error"'));
  assert.ok(rendered.includes('aria-invalid="true"'));
  assert.ok(rendered.includes('id="cost-hint"') && rendered.includes('id="cost-error"'));
  assert.ok(rendered.includes('required=""') && rendered.includes('readOnly=""'));
  assert.match(rendered, /value="16\.80"/);
  assert.ok(rendered.includes("CNY"));
  assert.match(rendered, /id="cost-error" class="una-field-error" aria-live="polite" aria-atomic="true">错误/);
  // Stable live region exists before an error and remains after clearing.
  const clean = renderToStaticMarkup(h(ui.Field, { id: "cost", label: "采购成本", hint: "提示" },
    binding => h(ui.Input, binding)));
  assert.match(clean, /id="cost-error" class="una-field-error" aria-live="polite" aria-atomic="true"><\/small>/);
  assert.match(clean, /aria-describedby="cost-hint"/);
  assert.doesNotMatch(clean, /aria-invalid/);
  assert.match(read("src/ui.css"), /\.una-field-error:empty\s*\{[^}]*margin-block-start/);
  assert.doesNotMatch(read("src/ui.css"), /\.una-field-error:empty\s*\{[^}]*(?:display:\s*none|visibility:\s*hidden)/);
});

test("DS-04A native Input, NumberInput and Select do not coerce values or callbacks", () => {
  const changes = [];
  const onChange = e => changes.push(e.target.value);
  const number = ui.NumberInput({ value: "", min: 0, max: 999, step: ".01", required: true, onChange });
  assert.equal(number.props.value, "");
  assert.equal(number.props.step, ".01");
  assert.equal(number.props.min, 0);
  assert.equal(number.props.type, "number");
  assert.equal(number.props.max, 999);
  assert.equal(number.props.required, true);
  assert.equal(ui.NumberInput({}).props.step, "any");
  // Simulated native event payloads, not claims about WebView lexical editing.
  const values = ["", "0", "0.00", "16.80", "001.20", "1e2", "-3", "1000"];
  for (const value of values) {
    const event = { target: { value } };
    assert.equal(number.props.onChange, onChange);
    number.props.onChange(event);
    assert.equal(event.target.value, value);
  }
  assert.deepEqual(changes, values);
  const raw = markup(ui.NumberInput, { value: "0", min: 0, max: 999, step: ".01", required: true, readOnly: true });
  for (const attr of ['type="number"', 'value="0"', 'min="0"', 'max="999"', 'step=".01"', 'required=""', 'readOnly=""']) assert.ok(raw.includes(attr), attr);
  const input = markup(ui.Input, { value: "ABC", readOnly: true, name: "sku" });
  assert.match(input, /name="sku"/);
  assert.match(input, /readOnly=""/);
  assert.doesNotMatch(input, /disabled/);
  const html = markup(ui.Select, { value: "BR", onChange }, [h("option", { key: "mx", value: "MX" }, "MX"), h("option", { key: "br", value: "BR" }, "BR")]);
  assert.match(html, /<option value="BR" selected="">BR/);
});

test("DS-04A Checkbox and Switch retain native boolean controls and mixed property", () => {
  const html = markup(ui.Checkbox, { label: "全选", checked: false, indeterminate: true, onChange() {} });
  assert.match(html, /type="checkbox"/);
  assert.doesNotMatch(html, /aria-checked/);
  assert.match(html, /全选/);
  const refs = [], node = { indeterminate: false, checked: false };
  let cursor = 0, effect, eventSeen;
  const mock = load({
    useRef: initial => refs[cursor++] ?? (refs[cursor - 1] = { current: initial }),
    useLayoutEffect: (fn, deps) => {
      assert.equal(deps, undefined, "sync on every committed render, not just mixed prop changes");
      effect = fn;
    },
  });
  function commit(indeterminate, onChange) {
    cursor = 0;
    const tree = mock.Checkbox({ label: "全选", indeterminate, checked: false, onChange });
    const input = tree.props.children[0];
    input.props.ref.current = node;
    effect();
    return input;
  }
  let input = commit(true, e => { eventSeen = e; });
  assert.equal(node.indeterminate, true);
  // Model native activation clearing the DOM mixed property before React change.
  node.indeterminate = false;
  node.checked = true;
  const event = { currentTarget: node, target: node };
  input.props.onChange(event);
  assert.equal(eventSeen, event, "original native event forwarded");
  assert.equal(node.checked, true, "wrapper never changes the checked value");
  assert.equal(node.indeterminate, true, "restore last committed mixed state even without a rerender");
  node.indeterminate = false;
  input = commit(true);
  assert.equal(node.indeterminate, true, "same-value commit repairs drift");
  commit(false);
  assert.equal(node.indeterminate, false, "later async business update clears mixed");
  input = commit(true, () => { commit(false); });
  node.indeterminate = false;
  input.props.onChange(event);
  assert.equal(node.indeterminate, false, "synchronous commit cannot be overwritten by stale closure");
  input = commit(true, () => { refs[0].current = null; });
  node.indeterminate = false;
  input.props.onChange(event);
  assert.equal(node.indeterminate, false, "unmount does not restore detached node");
  input = commit(true, () => { throw new Error("consumer failure"); });
  node.indeterminate = false;
  assert.throws(() => input.props.onChange(event), /consumer failure/);
  assert.equal(node.indeterminate, true, "finally restores mixed without swallowing consumer error");
  const sw = markup(ui.Switch, { label: "开关", checked: true, disabled: true });
  assert.match(sw, /type="checkbox"/);
  assert.match(sw, /role="switch"/);
  assert.match(sw, /checked=""/);
  assert.match(sw, /disabled=""/);
  assert.match(sw, /开关/);
});

test("DS-04A badges carry text and all visual roles use existing semantic tokens", () => {
  for (const tone of ["neutral", "success", "progress", "warning", "danger", "ai"]) {
    const html = markup(ui.Badge, { tone }, "实际状态");
    assert.ok(html.includes("una-badge-" + tone));
    assert.ok(html.includes("实际状态"));
    assert.ok(read("src/ui.css").includes("var(--ui-" + tone + "-bg)"));
  }
  assert.doesNotMatch(read("src/ui.css"), /#[0-9a-f]{3,8}\b|--ui-[\w-]+\s*:/i);
});

test("DS-04A UI Lab is isolated from business modules and absent from production artifacts", () => {
  const lab = read("src/UILab.tsx");
  const imports = [...lab.matchAll(/from\s+"([^"]+)"|import\s+"([^"]+)"/g)].map(m => m[1] ?? m[2]);
  assert.deepEqual(imports.sort(), ["./DesktopSidebar", "./DesktopToolbar", "./desktopShell.css", "./Icon", "./motion", "./motion.css", "./styles.css", "./ui", "./uiInteractions", "./uiLab.css", "react", "react-dom/client"].sort());
  assert.match(lab, /if \(import\.meta\.env\.DEV\) createRoot/);
  assert.doesNotMatch(lab, /\bfetch\s*\(|localStorage|sessionStorage|invoke\s*\(/);
  assert.doesNotMatch(read("src/main.tsx") + read("src/App.tsx"), /UILab|ui-lab/);
  assert.match(read("ui-lab.html"), /src="\/src\/UILab\.tsx"/);
  const dist = new URL("../dist/", import.meta.url);
  assert.ok(existsSync(new URL("index.html", dist)), "run npm run build before the test");
  assert.ok(!existsSync(new URL("ui-lab.html", dist)));
  for (const name of readdirSync(dist, { recursive: true })) {
    if (!/\.(js|css|html)$/.test(name)) continue;
    assert.doesNotMatch(readFileSync(new URL(name, dist), "utf8"), /UNA UI Lab|\.una-lab\b|\/src\/UILab\.tsx/, name);
  }
});

test("DS-04A account settings uses the shared Button without changing submit types", () => {
  const page = read("src/AccountSettingsPage.tsx");
  assert.match(page, /import \{ Button \} from "\.\/ui"/);
  assert.equal((page.match(/<Button\b/g) || []).length, 8);
  assert.equal((page.match(/<Button type="submit"/g) || []).length, 3);
  assert.equal((page.match(/<Button type="button"/g) || []).length, 5);
});


test("DS-04A UI Lab derives genuine none, mixed and all selection states", () => {
  const output = ts.transpileModule(read("src/UILab.tsx"), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText.replace("import.meta.env.DEV", "false");
  const values = [];
  let cursor = 0;
  const react = { useState(initial) {
    const i = cursor++;
    if (!(i in values)) values[i] = initial;
    return [values[i], update => { values[i] = typeof update === "function" ? update(values[i]) : update; }];
  }};
  const exports = {};
  compileFunction(output, ["require", "exports"])(name => {
    if (name === "react") return react;
    if (name === "./ui") return ui;
    if (name === "./Icon") return { default: () => null, iconNames: [] };
    if (name === "./motion") return { MotionValue: () => null };
    if (name === "./uiInteractions") return {};
    if (name === "./DesktopSidebar" || name === "./DesktopToolbar") return {};
    if (name.endsWith(".css")) return {};
    return require(name);
  }, exports);
  function checkboxes() {
    cursor = 0;
    const controls = [];
    function visit(node) {
      if (Array.isArray(node)) return node.forEach(visit);
      if (!node || typeof node !== "object" || !node.props) return;
      if (node.type === ui.Checkbox) controls.push(node.props);
      visit(node.props.children);
    }
    visit(exports.UILab());
    return controls;
  }
  function expectSelection(expected) {
    const [all, ...children] = checkboxes();
    const count = expected.filter(Boolean).length;
    assert.equal(all.checked, count === expected.length);
    assert.equal(all.indeterminate, count > 0 && count < expected.length);
    assert.ok(all.label.includes(count + "/" + expected.length));
    assert.deepEqual(children.slice(0, 3).map(c => c.checked), expected);
    return [all, ...children];
  }
  let controls = expectSelection([true, false, false]);
  controls[0].onChange({ currentTarget: { checked: true } });
  controls = expectSelection([true, true, true]);
  controls[0].onChange({ currentTarget: { checked: false } });
  controls = expectSelection([false, false, false]);
  controls[2].onChange({ currentTarget: { checked: true } });
  controls = expectSelection([false, true, false]);
  controls[2].onChange({ currentTarget: { checked: false } });
  expectSelection([false, false, false]);
});


// DS-04B tests execute the actual transpiled component functions and handlers.
// The lifecycle harness models commits and native APIs; it is not a browser
// focus-trap, screen-reader or real WebView integration test.
const interactionCode = ts.transpileModule(read("src/uiInteractions.tsx"), {
  compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
function loadInteractions(overrides = {}) {
  const exports = {};
  const globals = { document: undefined, window: undefined, HTMLElement: undefined,
    HTMLFormElement: undefined, getComputedStyle: () => ({ direction: "ltr" }),
    setTimeout, clearTimeout, ResizeObserver: undefined, ...overrides.globals };
  compileFunction(interactionCode, ["require", "exports", ...Object.keys(globals)])(name => {
    if (name === "react" && overrides.react) return overrides.react;
    if (name === "./ui") return ui;
    if (name === "./Icon") return { default: ({ name }) => h("span", { "aria-hidden": true }, name) };
    if (name === "react-dom" && overrides.portal) return { createPortal: overrides.portal };
    return require(name);
  }, exports, ...Object.values(globals));
  return exports;
}
const interactions = loadInteractions();
function descendants(node, predicate, found = []) {
  if (Array.isArray(node)) node.forEach(child => descendants(child, predicate, found));
  else if (node && typeof node === "object" && node.props) {
    if (predicate(node)) found.push(node);
    descendants(node.props.children, predicate, found);
  }
  return found;
}

test("DS-04B IconButton accessible label, native click/disabled/loading and fixed size", () => {
  const html = markup(interactions.IconButton, { icon: "refresh", label: "刷新", tooltip: "刷新虚构数据" });
  assert.match(html, /type="button"/);
  assert.match(html, /aria-label="刷新"/);
  assert.match(html, /aria-describedby="([^"]+)"/);
  const id = html.match(/aria-describedby="([^"]+)"/)[1];
  assert.ok(html.includes('id="' + id + '" role="tooltip"'));
  assert.ok(html.includes("刷新虚构数据"));
  const described = markup(interactions.IconButton, { icon: "refresh", label: "刷新", "aria-describedby": "existing other existing" });
  const ids = described.match(/aria-describedby="([^"]+)"/)[1].split(" ");
  assert.deepEqual(ids.slice(0, 2), ["existing", "other"]);
  assert.equal(ids.length, 3);
  const generic = renderToStaticMarkup(h(interactions.Tooltip, { text: "通用提示", describedBy: "cell-hint" },
    binding => h("span", { ...binding, tabIndex: 0 }, "表格内容")));
  assert.match(generic, /aria-describedby="cell-hint [^"]+"/);
  assert.match(generic, /表格内容/);
  const click = () => {};
  const wrapped = interactions.IconButton({ icon: "close", label: "关闭", loading: true, onClick: click });
  const button = wrapped.props.children({ ref: { current: null }, "aria-describedby": "hint" });
  assert.equal(button.props.disabled, true);
  assert.equal(button.props["aria-busy"], true);
  assert.equal(button.props.onClick, click);
  assert.equal(button.props["aria-label"], "关闭");
  assert.equal(button.props.children.props.className, "una-button-spinner");
  assert.match(read("src/ui.css"), /\.una-icon-button\s*\{[^}]*width:\s*var\(--una-control-height\)[^}]*padding:\s*0/);
});

test("DS-04B Tooltip geometry clamps and flips; offscreen anchor hides", () => {
  const view = { left: 0, top: 0, right: 320, bottom: 200, width: 320, height: 200 };
  const box = { width: 100, height: 30 };
  const rect = (left, top) => ({ left, top, right: left + 32, bottom: top + 32, width: 32, height: 32 });
  assert.deepEqual(interactions.tooltipPosition(rect(0, 20), box, view), { left: 8, top: 58, ready: true });
  assert.deepEqual(interactions.tooltipPosition(rect(288, 168), box, view), { left: 212, top: 132, ready: true });
  assert.equal(interactions.tooltipPosition(rect(400, 20), box, view), null);
  assert.equal(interactions.tooltipPosition(rect(40, 20), { width: 400, height: 30 }, view), null);
  assert.equal(interactions.tooltipPosition(rect(40, 20), { width: 100, height: 300 }, view), null);
  assert.equal(interactions.tooltipPosition(rect(40, 80), { width: 100, height: 90 }, view), null, "do not cover anchor when neither side fits");
  const offset = { left: 40, top: 50, right: 240, bottom: 250, width: 200, height: 200 };
  assert.deepEqual(interactions.tooltipPosition(rect(40, 60), box, offset), { left: 48, top: 98, ready: true });
});

// Tiny hook harness: model state/ref persistence and effect dependency/cleanup.
function lifecycle() {
  const slots = [], effects = [], pending = [];
  let index = 0;
  function effect(fn, deps) {
    const i = index++;
    const old = effects[i];
    if (!old || !deps || !old.deps || deps.some((d, j) => !Object.is(d, old.deps[j]))) {
      pending.push(() => {
        old?.cleanup?.();
        effects[i] = { deps, cleanup: fn() };
      });
    }
  }
  const react = {
    useId: () => "fixture",
    useRef(initial) { const i = index++; return slots[i] ?? (slots[i] = { current: initial }); },
    useState(initial) {
      const i = index++;
      if (!(i in slots)) slots[i] = typeof initial === "function" ? initial() : initial;
      return [slots[i], next => { slots[i] = typeof next === "function" ? next(slots[i]) : next; }];
    },
    useEffect: effect, useLayoutEffect: effect,
  };
  return {
    react,
    render(fn, attach = () => {}) {
      index = 0;
      const tree = fn();
      attach(tree);
      for (const run of pending.splice(0)) run();
      return tree;
    },
    unmount() { for (const entry of effects) entry?.cleanup?.(); },
  };
}

test("DS-04B Tooltip delay, escape, hover bridge and cleanup execute real handlers", () => {
  const life = lifecycle(), timers = new Map(), listeners = new Map();
  let seq = 0;
  const doc = { body: {}, addEventListener: (type, cb) => listeners.set(type, cb),
    removeEventListener: type => listeners.delete(type) };
  const api = loadInteractions({ react: life.react, portal: node => node,
    globals: { document: doc, setTimeout(fn, delay) { timers.set(++seq, { fn, delay }); return seq; },
      clearTimeout: id => timers.delete(id) } });
  const render = () => life.render(() => api.Tooltip({ text: "短提示", children: binding => h("button", binding, "操作") }));
  const anchor = tree => descendants(tree, n => n.props.className === "una-tooltip-anchor")[0];
  const bubble = tree => descendants(tree, n => n.props.className === "una-tooltip-bubble")[0];
  const runTimer = delay => {
    const item = [...timers.entries()].find(([, v]) => v.delay === delay);
    assert.ok(item, "timer " + delay);
    timers.delete(item[0]); item[1].fn();
  };
  let tree = render();
  assert.equal(listeners.size, 0);
  anchor(tree).props.onPointerEnter({ pointerType: "touch" });
  assert.equal(timers.size, 0);
  anchor(tree).props.onPointerEnter({ pointerType: "mouse" });
  tree = render();
  assert.equal(listeners.size, 1);
  assert.equal(bubble(tree), undefined);
  runTimer(400);
  tree = render();
  assert.ok(bubble(tree));
  anchor(tree).props.onPointerLeave();
  bubble(tree).props.onPointerEnter();
  assert.equal(timers.size, 0, "hover gap does not dismiss tooltip");
  bubble(tree).props.onPointerLeave();
  runTimer(150);
  tree = render();
  assert.equal(bubble(tree), undefined);
  assert.equal(listeners.size, 0);
  anchor(tree).props.onFocus();
  tree = render();
  let prevented = false;
  listeners.get("keydown")({ key: "Escape", isComposing: false, preventDefault() { prevented = true; }, stopPropagation() {} });
  tree = render();
  assert.equal(prevented, true);
  assert.equal(timers.size, 0, "escape cancels pending reveal");
  assert.equal(bubble(tree), undefined);
  anchor(tree).props.onBlur();
  assert.equal(timers.size, 0);
  tree = render();
  anchor(tree).props.onFocus();
  render();
  life.unmount();
  assert.equal(timers.size, 0);
  assert.equal(listeners.size, 0);
});

test("DS-04B Tabs manual activation, wrap, skip disabled, RTL and retained panels", () => {
  const items = [{ id: "a", label: "基本", panel: "草稿" }, { id: "b", label: "禁用", disabled: true, panel: "禁用" },
    { id: "c", label: "图片", panel: "图片草稿" }];
  assert.equal(interactions.nextChoice(items, "a", "ArrowRight"), "c");
  assert.equal(interactions.nextChoice(items, "c", "ArrowRight"), "a");
  assert.equal(interactions.nextChoice(items, "a", "ArrowLeft"), "c");
  assert.equal(interactions.nextChoice(items, "c", "Home"), "a");
  assert.equal(interactions.nextChoice(items, "a", "End"), "c");
  assert.equal(interactions.nextChoice(items, "a", "ArrowDown", true), "c");
  assert.equal(interactions.nextChoice(items, "a", "ArrowLeft", false, true), "c");
  assert.equal(interactions.nextChoice(items, "a", "ArrowDown"), undefined);
  assert.equal(interactions.nextChoice([{ id: "b", label: "禁用", disabled: true }], "b", "Home"), undefined);
  const life = lifecycle(), changed = [], focus = [];
  const api = loadInteractions({ react: life.react });
  const render = value => life.render(() => api.Tabs({ items, value, label: "编辑", onChange: id => changed.push(id) }), tree => {
    descendants(tree, n => n.props.role === "tab").forEach((n, i) => n.props.ref({ focus() { focus.push(items[i].id); n.props.onFocus(); } }));
  });
  let tree = render("a");
  let tabs = descendants(tree, n => n.props.role === "tab");
  assert.deepEqual(tabs.map(n => n.props.tabIndex), [0, -1, -1]);
  assert.deepEqual(tabs.map(n => n.props["aria-selected"]), [true, false, false]);
  let prevented = false;
  const key = { key: "ArrowRight", nativeEvent: { isComposing: false }, currentTarget: {},
    preventDefault() { prevented = true; } };
  tabs[0].props.onKeyDown({ ...key, nativeEvent: { isComposing: true } });
  assert.deepEqual(focus, []);
  tabs[0].props.onKeyDown(key);
  assert.equal(prevented, true);
  assert.deepEqual(focus, ["c"]);
  assert.deepEqual(changed, []);
  tree = render("a");
  tabs = descendants(tree, n => n.props.role === "tab");
  assert.deepEqual(tabs.map(n => n.props.tabIndex), [-1, -1, 0]);
  tabs[2].props.onClick();
  assert.deepEqual(changed, ["c"]);
  tree = render("c");
  const panels = descendants(tree, n => n.props.role === "tabpanel");
  assert.deepEqual(panels.map(n => n.props.hidden), [true, true, false]);
  assert.equal(panels[0].props.children, "草稿");
  assert.equal(panels[0].props["aria-labelledby"], tabs[0].props.id);
  assert.equal(panels[0].props.id, tabs[0].props["aria-controls"]);
});

test("DS-04B SegmentedControl uses native radio groups and caller-owned choice", () => {
  const items = [{ id: "list", label: "列表" }, { id: "grid", label: "图片墙" }, { id: "off", label: "禁用", disabled: true }];
  const html = markup(interactions.SegmentedControl, { items, value: "list", label: "视图", onChange() {} });
  assert.match(html, /role="radiogroup" aria-label="视图"/);
  const life = lifecycle(), changed = [];
  const api = loadInteractions({ react: life.react });
  const tree = life.render(() => api.SegmentedControl({ items, value: "missing", label: "视图", onChange: id => changed.push(id) }));
  const radios = descendants(tree, n => n.props.type === "radio");
  assert.equal(new Set(radios.map(n => n.props.name)).size, 1);
  assert.deepEqual(radios.map(n => n.props.checked), [false, false, false]);
  assert.equal(radios[2].props.disabled, true);
  radios[1].props.onChange({ currentTarget: { checked: false } });
  radios[1].props.onChange({ currentTarget: { checked: true } });
  assert.deepEqual(changed, ["grid"]);
});

test("DS-04B Dialog native modal lifecycle, safe focus, close guard and unsupported fallback", () => {
  class Element {
    constructor(doc) { this.doc = doc; this.isConnected = true; this.disabled = false; this.focused = 0; }
    matches() { return this.disabled; }
    closest() { return null; }
    focus() { this.focused++; this.doc.activeElement = this; }
  }
  class Form { constructor(method) { this.method = method; } }
  const life = lifecycle(), doc = {}, counts = { show: 0, close: 0, request: 0, unavailable: 0 };
  const trigger = new Element(doc), cancel = new Element(doc), heading = new Element(doc);
  const node = { open: false, contains: target => target === cancel,
    showModal() { counts.show++; this.open = true; },
    close() { counts.close++; this.open = false; } };
  doc.activeElement = trigger;
  const api = loadInteractions({ react: life.react, globals: { document: doc, HTMLElement: Element, HTMLFormElement: Form } });
  const props = { title: "确认", description: "仅示例", children: "内容",
    onRequestClose: () => counts.request++, onUnavailable: () => counts.unavailable++, onCloseFailure: error => assert.fail(String(error)),
    initialFocusRef: { current: cancel }, returnFocusRef: { current: trigger } };
  const render = (open, closeDisabled = false) => life.render(() => api.Dialog({ ...props, open, closeDisabled }), tree => {
    tree.props.ref.current = node;
    descendants(tree, n => n.type === "h2")[0].props.ref.current = heading;
  });
  let tree = render(true);
  assert.equal(node.open, true);
  assert.equal(counts.show, 1);
  assert.equal(doc.activeElement, cancel);
  assert.equal(tree.props["aria-labelledby"], "fixture-title");
  let prevented = 0;
  const cancelEvent = { preventDefault() { prevented++; } };
  tree = render(true, true);
  assert.equal(counts.show, 1, "rerender does not reopen modal");
  tree.props.onCancel(cancelEvent);
  assert.equal(counts.request, 0);
  assert.equal(prevented, 1);
  tree.props.onSubmit({ ...cancelEvent, target: new Form("post"), nativeEvent: { submitter: { getAttribute: () => "dialog" } } });
  assert.equal(counts.request, 0);
  assert.equal(prevented, 2);
  tree = render(true);
  tree.props.onCancel(cancelEvent);
  assert.equal(counts.request, 1);
  assert.equal(node.open, true, "only caller state closes");
  render(false);
  assert.equal(counts.close, 1);
  assert.equal(doc.activeElement, trigger);
  cancel.disabled = true;
  render(true);
  assert.equal(doc.activeElement, heading);
  life.unmount();
  assert.equal(node.open, false);
  assert.equal(doc.activeElement, trigger);
  const fail = lifecycle();
  const failed = loadInteractions({ react: fail.react, globals: { document: doc, HTMLElement: Element, HTMLFormElement: Form } });
  fail.render(() => failed.Dialog({ ...props, open: true }), tree => { tree.props.ref.current = { open: false }; });
  assert.equal(counts.unavailable, 1);
  assert.equal(doc.activeElement, trigger);

  // A successful action can remove its original trigger before the dialog
  // cleanup runs. In that case the stable owner-provided fallback receives focus.
  const removed = lifecycle(), removedDoc = {};
  const removedTrigger = new Element(removedDoc), fallback = new Element(removedDoc);
  const removedHeading = new Element(removedDoc), removedCancel = new Element(removedDoc);
  const removedNode = { open: false, contains: target => target === removedCancel,
    showModal() { this.open = true; }, close() { this.open = false; } };
  removedDoc.activeElement = removedTrigger;
  const removedApi = loadInteractions({ react: removed.react, globals: {
    document: removedDoc, HTMLElement: Element, HTMLFormElement: Form,
  } });
  const removedProps = { ...props, returnFocusRef: undefined, initialFocusRef: { current: removedCancel },
    returnFocusFallbackRef: { current: fallback } };
  const renderRemoved = open => removed.render(() => removedApi.Dialog({ ...removedProps, open }), tree => {
    tree.props.ref.current = removedNode;
    descendants(tree, n => n.type === "h2")[0].props.ref.current = removedHeading;
  });
  renderRemoved(true);
  assert.equal(removedDoc.activeElement, removedCancel);
  renderRemoved(false);
  assert.equal(removedDoc.activeElement, removedTrigger, "prefer the original trigger while it remains mounted");
  renderRemoved(true);
  assert.equal(removedDoc.activeElement, removedCancel);
  removedTrigger.isConnected = false;
  removed.unmount();
  assert.equal(removedNode.open, false);
  assert.equal(removedDoc.activeElement, fallback);
});

test("WB-06D copy action retains a stable focus target after its trigger is conditionally removed", () => {
  const source = read("src/CopyToOwnProductAction.tsx");
  assert.match(source, /const focusFallbackRef\s*=\s*useRef<HTMLDivElement>\(null\)/);
  assert.match(source, /return <div className="copy-product-action" ref=\{focusFallbackRef\} tabIndex=\{-1\} role="group" aria-label="商品复制操作">/);
  assert.match(source, /<Dialog open=\{confirming\}[^>]*returnFocusFallbackRef=\{focusFallbackRef\}/);
  const css = read("src/publishedListings.css");
  assert.match(css, /\.copy-product-action:focus\s*\{[^}]*outline:2px solid var\(--ui-focus\)/);
});

test("DS-04B styles consume defined tokens and preserve modal/motion boundaries", () => {
  const css = read("src/ui.css"), tokens = read("src/styles.css"), motion = read("src/motion.css");
  for (const [, name] of css.matchAll(/var\((--ui-[\w-]+)\)/g)) assert.ok(tokens.includes(name + ":"), name);
  assert.match(css, /\.una-tab-panel\[hidden\]\s*\{\s*display:\s*none/);
  assert.match(css, /\.una-segment input:focus-visible \+ span/);
  assert.match(motion, /dialog\.una-dialog\[open\]\s*\{[^}]*animation:\s*una-feedback-in/);
  assert.match(motion, /dialog\.una-dialog\[open\]::backdrop\s*\{[^}]*animation:\s*una-backdrop-in/);
  assert.match(motion, /@keyframes una-backdrop-in\s*\{\s*from\s*\{\s*opacity:\s*0;\s*\}\s*to\s*\{\s*opacity:\s*\.35;\s*\}/);
  assert.match(css, /\.una-dialog::backdrop\s*\{[^}]*opacity:\s*\.35/);
  assert.doesNotMatch(css, /\b(?:transition|animation)\s*:/);
});


test("DS-04B Tooltip active DOM lifecycle tracks movement, viewport, portal, cleanup and escape gap", () => {
  const life = lifecycle(), timers = new Map(), frames = new Map(), portals = [];
  let seq = 0, observer, hidden = false, connected = true, inDialog = false;
  const rect = (left, top, width = 32, height = 32) => ({ left, top, right: left + width, bottom: top + height, width, height });
  let triggerRect = rect(30, 30), bubbleRect = rect(0, 0, 100, 30);
  const events = () => {
    const handlers = new Map();
    return {
      handlers,
      addEventListener(type, fn, capture = false) { handlers.set(type + ":" + capture, fn); },
      removeEventListener(type, fn, capture = false) { assert.equal(handlers.get(type + ":" + capture), fn); handlers.delete(type + ":" + capture); },
      fire(type, event, capture = false) { handlers.get(type + ":" + capture)?.(event); },
    };
  };
  const dialog = { open: true };
  const doc = { ...events(), body: {}, documentElement: { clientWidth: 320, clientHeight: 200 } };
  const viewport = { ...events(), offsetLeft: 0, offsetTop: 0, width: 320, height: 200 };
  const win = { ...events(), visualViewport: viewport,
    requestAnimationFrame(fn) { frames.set(++seq, fn); return seq; },
    cancelAnimationFrame(id) { frames.delete(id); } };
  const trigger = {
    get isConnected() { return connected; },
    getClientRects: () => hidden ? [] : [triggerRect],
    getBoundingClientRect: () => triggerRect,
    closest: selector => inDialog && (selector === "dialog" || dialog.open) ? dialog : null,
  };
  const tip = { style: {}, getBoundingClientRect: () => bubbleRect };
  class Observer {
    constructor(fn) { this.fn = fn; this.targets = []; this.disconnected = false; observer = this; }
    observe(target) { this.targets.push(target); }
    disconnect() { this.disconnected = true; }
  }
  const api = loadInteractions({ react: life.react, portal: (node, host) => { portals.push(host); return node; },
    globals: { document: doc, window: win, ResizeObserver: Observer,
      setTimeout(fn, delay) { timers.set(++seq, { fn, delay }); return seq; },
      clearTimeout(id) { timers.delete(id); } } });
  const anchor = tree => descendants(tree, n => n.props.className === "una-tooltip-anchor")[0];
  const bubble = tree => descendants(tree, n => n.props.className === "una-tooltip-bubble")[0];
  const render = () => life.render(() => api.Tooltip({ text: "短提示", children: binding => h("span", { ...binding, tabIndex: 0 }, "操作") }), tree => {
    descendants(tree, n => n.type === "span" && n.props["aria-describedby"])[0].props.ref.current = trigger;
    if (bubble(tree)) bubble(tree).props.ref.current = tip;
  });
  const runTimer = delay => {
    const [id, item] = [...timers.entries()].find(([, item]) => item.delay === delay);
    timers.delete(id); item.fn();
  };
  const runFrame = () => {
    const [id, fn] = [...frames.entries()][0];
    frames.delete(id); fn();
  };
  function show() {
    let tree = render();
    anchor(tree).props.onPointerEnter({ pointerType: "mouse" });
    render(); runTimer(400); render();
    tree = render();
    assert.ok(bubble(tree));
    assert.equal(bubble(tree).props.style.visibility, "visible");
    assert.equal(doc.handlers.size, 1);
    assert.equal(win.handlers.size, 2);
    assert.equal(viewport.handlers.size, 2);
    assert.deepEqual(observer.targets, [trigger, tip]);
    assert.equal(frames.size, 1);
    return tree;
  }
  function clean() {
    assert.equal(timers.size, 0);
    assert.equal(frames.size, 0);
    assert.equal(doc.handlers.size, 0);
    assert.equal(win.handlers.size, 0);
    assert.equal(viewport.handlers.size, 0);
    assert.equal(observer.disconnected, true);
  }
  let tree = show();
  assert.equal(portals.at(-1), doc.body);
  assert.equal(bubble(tree).props.style.top, 68);
  assert.equal(tip.style.maxWidth, "280px");
  triggerRect = rect(120, 60);
  runFrame();
  tree = render();
  assert.equal(bubble(tree).props.style.top, 98, "pure layout shift");
  triggerRect = rect(120, 80);
  win.fire("scroll", undefined, true);
  tree = render();
  assert.equal(bubble(tree).props.style.top, 118);
  bubbleRect = rect(0, 0, 130, 60);
  observer.fn();
  tree = render();
  assert.equal(bubble(tree).props.style.left, 71);
  viewport.width = 200;
  viewport.fire("resize");
  tree = render();
  assert.equal(tip.style.maxWidth, "184px");
  viewport.offsetLeft = 20;
  viewport.fire("scroll");
  tree = render();
  assert.ok(bubble(tree).props.style.left >= 28);
  anchor(tree).props.onPointerLeave();
  let prevented = 0, stopped = 0;
  const esc = { key: "Escape", isComposing: false, preventDefault() { prevented++; }, stopPropagation() { stopped++; } };
  const oldEscape = doc.handlers.get("keydown:true");
  doc.fire("keydown", { ...esc, isComposing: true }, true);
  assert.equal(prevented, 0);
  doc.fire("keydown", esc, true);
  tree = render();
  assert.equal(prevented, 1);
  assert.equal(stopped, 1);
  assert.equal(bubble(tree), undefined);
  oldEscape(esc);
  assert.equal(prevented, 1, "stale listener cannot consume second Escape");
  clean();

  // The gap has no later pointerleave event. Re-enter directly.
  inDialog = true;
  tree = show();
  assert.equal(portals.at(-1), dialog);
  dialog.open = false;
  runFrame();
  tree = render();
  assert.equal(bubble(tree), undefined);
  clean();
  anchor(tree).props.onPointerLeave(); render();
  inDialog = false; dialog.open = true;
  tree = show();
  hidden = true;
  runFrame();
  tree = render();
  assert.equal(bubble(tree), undefined);
  clean();
  anchor(tree).props.onPointerLeave(); render();
  hidden = false;
  tree = show();
  connected = false;
  runFrame();
  tree = render();
  assert.equal(bubble(tree), undefined);
  clean();
  anchor(tree).props.onPointerLeave(); render();
  connected = true;
  tree = show();
  bubbleRect = rect(0, 0, 100, 400);
  observer.fn();
  tree = render();
  assert.equal(bubble(tree), undefined);
  clean();
  anchor(tree).props.onPointerLeave(); render();
  bubbleRect = rect(0, 0, 100, 30);
  show();
  life.unmount();
  clean();
});

test("DS-04B Tabs invalid and disabled selections expose recovery without changing owner value", () => {
  const life = lifecycle(), changed = [], api = loadInteractions({ react: life.react });
  const items = [{ id: "a", label: "基本", panel: "草稿", panelTabStop: false }, { id: "b", label: "禁用", disabled: true, panel: "敏感面板" },
    { id: "c", label: "图片", panel: "图片" }];
  const render = (value, choices = items) => life.render(() => api.Tabs({ label: "编辑", value, items: choices, onChange: v => changed.push(v) }));
  const panels = tree => descendants(tree, n => n.props.role === "tabpanel");
  const status = tree => descendants(tree, n => n.props.role === "status")[0];
  let tree = render("a");
  assert.equal(panels(tree)[0].props.tabIndex, undefined);
  assert.equal(status(tree), undefined);
  tree = render("c");
  assert.equal(panels(tree)[2].props.tabIndex, 0);
  for (const value of ["b", "missing"]) {
    tree = render(value);
    assert.ok(panels(tree).every(n => n.props.hidden));
    assert.ok(status(tree));
    assert.equal(descendants(tree, n => n.props.role === "tab" && n.props.tabIndex === 0).length, 1);
    assert.equal(changed.length, 0);
  }
  tree = render("c", items.map(item => ({ ...item, disabled: true })));
  assert.ok(panels(tree).every(n => n.props.hidden));
  assert.equal(descendants(tree, n => n.props.role === "tab" && n.props.tabIndex === 0).length, 0);
  assert.equal(status(tree).props.children[0].props.children, "没有可用分区");
  assert.deepEqual(changed, []);
});

test("DS-04B Dialog distinguishes failed open, failed focus and failed native close", () => {
  for (const mode of ["show", "restore", "safe-focus", "close-throws", "close-noop", "retry"]) {
    const life = lifecycle(), doc = {}, failures = [], calls = [];
    class Element {
      isConnected = true;
      matches() { return false; }
      closest() { return null; }
      focus() { doc.activeElement = this; }
    }
    const trigger = new Element(), heading = new Element();
    if (mode === "restore") trigger.focus = () => { throw Error("restore failure"); };
    if (mode === "safe-focus" || mode === "retry") heading.focus = () => { throw Error("heading failure"); };
    let failClose = mode === "close-throws" || mode === "close-noop" || mode === "retry";
    doc.activeElement = trigger;
    const node = { open: false, contains: () => false,
      showModal() { if (mode === "show" || mode === "restore") throw Error("open failure"); this.open = true; },
      close() { if (failClose) { if (mode !== "close-noop") throw Error("close failure"); return; } this.open = false; } };
    const api = loadInteractions({ react: life.react, globals: { document: doc, HTMLElement: Element } });
    const props = { title: "确认", children: "内容", returnFocusRef: { current: trigger }, onRequestClose() {},
      onUnavailable: () => calls.push("unavailable"), onCloseFailure: error => failures.push(error) };
    const render = open => life.render(() => api.Dialog({ ...props, open }), tree => {
      tree.props.ref.current = node;
      descendants(tree, n => n.type === "h2")[0].props.ref.current = heading;
    });
    render(true);
    if (["show", "restore", "safe-focus"].includes(mode)) {
      assert.equal(node.open, false, mode);
      assert.deepEqual(calls, ["unavailable"], mode);
      assert.equal(failures.length, 0, mode);
    } else if (mode === "retry") {
      assert.equal(node.open, true);
      assert.deepEqual(calls, []);
      assert.equal(failures.length, 1);
      failClose = false;
      life.unmount();
      assert.equal(node.open, false);
      assert.equal(doc.activeElement, trigger);
    } else {
      assert.equal(node.open, true);
      render(false);
      assert.equal(node.open, true);
      assert.equal(failures.length, 1);
      assert.deepEqual(calls, []);
      assert.equal(doc.activeElement, heading, "do not claim focus restored while still open");
      failClose = false;
      render(true);
      render(false);
      assert.equal(node.open, false);
      assert.equal(doc.activeElement, trigger);
      assert.equal(failures.length, 1);
    }
  }
});


// Use one module instance for both Tooltip owners, like the actual desktop
// bundle. The hand-written hook lifecycle remains a model, not a React DOM test.
function tooltipActivationFixture() {
  const timers = new Map(), listeners = new Set();
  let seq = 0, current;
  const doc = { body: {},
    addEventListener(type, fn, capture) { assert.equal(type, "keydown"); assert.equal(capture, true); listeners.add(fn); },
    removeEventListener(type, fn, capture) { assert.equal(type, "keydown"); assert.equal(capture, true); listeners.delete(fn); } };
  const react = Object.fromEntries(["useId", "useRef", "useState", "useLayoutEffect", "useEffect"]
    .map(name => [name, (...args) => current.react[name](...args)]));
  const api = loadInteractions({ react, portal: node => node,
    globals: { document: doc,
      setTimeout(fn, delay) { timers.set(++seq, { fn, delay }); return seq; },
      clearTimeout(id) { timers.delete(id); } } });
  function instance(text) {
    const life = lifecycle();
    let tree;
    const render = () => {
      current = life;
      tree = life.render(() => api.Tooltip({ text, children: binding => h("button", binding, text) }));
      return tree;
    };
    render();
    return {
      render,
      unmount() { life.unmount(); },
      anchor: () => descendants(tree, n => n.props.className === "una-tooltip-anchor")[0].props,
      bubble: () => descendants(tree, n => n.props.className === "una-tooltip-bubble")[0],
    };
  }
  function tick(delay) {
    const due = [...timers.entries()].filter(([, item]) => item.delay === delay);
    assert.equal(due.length, 1, "expected exactly one " + delay + "ms timer");
    const [id, item] = due[0];
    timers.delete(id); item.fn();
  }
  function escape() {
    let prevented = 0, stopped = 0;
    const event = { key: "Escape", isComposing: false, defaultPrevented: false,
      preventDefault() { prevented++; this.defaultPrevented = true; },
      stopPropagation() { stopped++; } };
    for (const listener of [...listeners]) listener(event);
    return { prevented, stopped };
  }
  return { instance, tick, escape, timers, listeners };
}

test("DS-04B Tooltip Escape in bridge or portal allows first fresh hover and focus", () => {
  for (const mode of ["gap", "bubble"]) {
    for (const nextActivation of ["hover", "focus"]) {
      const f = tooltipActivationFixture(), tip = f.instance(mode);
      tip.anchor().onPointerEnter({ pointerType: "mouse" });
      tip.render(); f.tick(400); tip.render();
      assert.ok(tip.bubble());
      tip.anchor().onPointerLeave();
      if (mode === "bubble") tip.bubble().props.onPointerEnter();
      assert.deepEqual(f.escape(), { prevented: 1, stopped: 1 });
      tip.render();
      assert.equal(tip.bubble(), undefined);
      assert.equal(f.timers.size, 0);
      assert.deepEqual(f.escape(), { prevented: 0, stopped: 0 });
      // No artificial leave after the removed portal/gap. The first real
      // new activation must show, not the second one.
      if (nextActivation === "hover") tip.anchor().onPointerEnter({ pointerType: "mouse" });
      else tip.anchor().onFocus();
      tip.render();
      f.tick(400); tip.render();
      assert.ok(tip.bubble(), mode + "/" + nextActivation);
      tip.unmount();
      assert.equal(f.listeners.size, 0);
      assert.equal(f.timers.size, 0);
    }
  }
});

test("DS-04B Tooltip Escape suppresses a continuous anchor hover or focus until it ends", () => {
  for (const mode of ["hover", "focus", "both"]) {
    const f = tooltipActivationFixture(), tip = f.instance(mode);
    if (mode !== "focus") tip.anchor().onPointerEnter({ pointerType: "mouse" });
    if (mode !== "hover") tip.anchor().onFocus();
    tip.render(); f.tick(400); tip.render();
    assert.ok(tip.bubble());
    assert.deepEqual(f.escape(), { prevented: 1, stopped: 1 });
    tip.render();
    assert.equal(tip.bubble(), undefined);
    assert.equal(f.timers.size, 0);
    // Repeated focus/hover notifications without ending the same activation
    // must not restart a tooltip after Escape.
    if (mode !== "focus") tip.anchor().onPointerEnter({ pointerType: "mouse" });
    if (mode !== "hover") tip.anchor().onFocus();
    tip.render();
    assert.equal(f.timers.size, 0);
    assert.equal(tip.bubble(), undefined);
    assert.deepEqual(f.escape(), { prevented: 0, stopped: 0 });
    if (mode === "both") {
      tip.anchor().onPointerLeave();
      tip.anchor().onPointerEnter({ pointerType: "mouse" });
      tip.render();
      assert.equal(f.timers.size, 0, "focus remains within dismissed activation");
    }
    if (mode !== "focus") tip.anchor().onPointerLeave();
    if (mode !== "hover") tip.anchor().onBlur();
    tip.render();
    if (mode === "focus") tip.anchor().onFocus();
    else tip.anchor().onPointerEnter({ pointerType: "mouse" });
    tip.render(); f.tick(400); tip.render();
    assert.ok(tip.bubble());
    tip.unmount();
    assert.equal(f.listeners.size, 0);
    assert.equal(f.timers.size, 0);
  }
});

test("DS-04B Tooltip single owner survives superseded instance cleanup", () => {
  for (const phase of ["pending", "visible", "gap", "bubble"]) {
    const f = tooltipActivationFixture(), a = f.instance("A"), b = f.instance("B");
    a.anchor().onPointerEnter({ pointerType: "mouse" });
    a.render();
    if (phase !== "pending") {
      f.tick(400); a.render();
      assert.ok(a.bubble());
    }
    if (phase === "gap" || phase === "bubble") a.anchor().onPointerLeave();
    if (phase === "bubble") a.bubble().props.onPointerEnter();
    b.anchor().onFocus();
    b.render(); a.render();
    assert.equal(a.bubble(), undefined);
    assert.equal(f.timers.size, 1, "only B reveal remains");
    assert.equal(f.listeners.size, 1, "only B consumes Escape");
    f.tick(400); b.render();
    assert.ok(b.bubble());
    if (phase === "gap" || phase === "bubble") {
      // Superseding a portal-only activation must not leave a stale dismiss
      // flag on A. The first new hover transfers ownership back to A.
      a.anchor().onPointerEnter({ pointerType: "mouse" });
      a.render(); b.render();
      assert.equal(b.bubble(), undefined);
      f.tick(400); a.render();
      assert.ok(a.bubble());
      b.unmount();
    } else {
      // A's delayed cleanup must not release B's owner or cancel B's Escape.
      a.unmount();
    }
    const survivor = phase === "gap" || phase === "bubble" ? a : b;
    assert.equal(f.listeners.size, 1);
    assert.ok(survivor.bubble());
    // A third activation proves cleanup preserved the shared owner itself,
    // not merely the current listener: it must dismiss the survivor.
    const c = f.instance("C");
    c.anchor().onFocus();
    c.render(); survivor.render();
    assert.equal(survivor.bubble(), undefined);
    assert.equal(f.listeners.size, 1);
    f.tick(400); c.render();
    assert.ok(c.bubble());
    survivor.unmount();
    assert.equal(f.listeners.size, 1);
    assert.deepEqual(f.escape(), { prevented: 1, stopped: 1 });
    c.render();
    assert.equal(c.bubble(), undefined);
    c.unmount();
    assert.equal(f.listeners.size, 0);
    assert.equal(f.timers.size, 0);
  }
});


const sidebarCode = ts.transpileModule(read("src/DesktopSidebar.tsx"), {
  compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;
function loadSidebar(react, win) {
  const exports = {};
  compileFunction(sidebarCode, ["require", "exports", "window"])(name =>
    name === "react" ? react :
    name === "./Icon" ? { default: () => null } :
    name === "./uiInteractions" ? interactions : require(name), exports, win);
  return exports;
}

test("DS-05A sidebar remembers manual preference and temporarily compacts on narrow windows", () => {
  for (const mode of ["modern", "legacy", "resize"]) {
    const life = lifecycle(), writes = [], listeners = new Set();
    const stored = new Map();
    const media = { matches: false };
    const add = fn => listeners.add(fn), remove = fn => listeners.delete(fn);
    if (mode === "modern") {
      media.addEventListener = (type, fn) => { assert.equal(type, "change"); add(fn); };
      media.removeEventListener = (type, fn) => { assert.equal(type, "change"); remove(fn); };
    } else if (mode === "legacy") {
      media.addListener = add; media.removeListener = remove;
    }
    const win = {
      innerWidth: 1100,
      localStorage: { getItem: key => stored.get(key) ?? null, setItem(key, value) { stored.set(key, value); writes.push(value); } },
      matchMedia(query) {
        assert.equal(query, "(max-width: 1000px)");
        if (mode === "resize") throw Error("unavailable");
        return media;
      },
      addEventListener(type, fn) { assert.equal(type, "resize"); add(fn); },
      removeEventListener(type, fn) { assert.equal(type, "resize"); remove(fn); },
    };
    const api = loadSidebar(life.react, win);
    const render = () => life.render(() => api.useDesktopSidebar());
    const resize = width => {
      win.innerWidth = width; media.matches = width <= 1000;
      for (const fn of [...listeners]) fn();
      return render();
    };
    let state = render();
    assert.equal(state.collapsed, false);
    assert.equal(state.narrow, false);
    assert.equal(listeners.size, 1);
    state.toggle(); state = render();
    assert.equal(state.collapsed, true);
    assert.deepEqual(writes, ["collapsed"]);
    state = resize(780);
    assert.equal(state.collapsed, true); assert.equal(state.narrow, true);
    state.toggle(); state = render();
    assert.deepEqual(writes, ["collapsed"]);
    state = resize(1001);
    assert.equal(state.collapsed, true); assert.equal(state.narrow, false);
    state.toggle(); state = render();
    assert.equal(state.collapsed, false);
    assert.deepEqual(writes, ["collapsed", "expanded"]);
    // The actual current viewport prevents a stale wide toggle on resize.
    win.innerWidth = 1000; media.matches = true;
    state.toggle();
    assert.deepEqual(writes, ["collapsed", "expanded"]);
    state = render();
    assert.equal(state.narrow, true, "stale wide toggle refreshes observed narrow state");
    assert.equal(state.collapsed, true);
    state = resize(1000);
    assert.equal(state.collapsed, true);
    state = resize(1001);
    assert.equal(state.collapsed, false);
    assert.deepEqual(writes, ["collapsed", "expanded"]);
    const stale = [...listeners][0];
    life.unmount();
    assert.equal(listeners.size, 0);
    stale();
    // Reopening reads the persisted manual preference, not a temporary width.
    const reopened = lifecycle(), second = loadSidebar(reopened.react, win);
    assert.equal(reopened.render(() => second.useDesktopSidebar()).collapsed, false);
    reopened.unmount();
    stored.set("una-seller:shell:sidebar", "collapsed");
    const persisted = lifecycle(), third = loadSidebar(persisted.react, win);
    assert.equal(persisted.render(() => third.useDesktopSidebar()).collapsed, true);
    persisted.unmount();
  }
});

test("DS-05A sidebar storage failures keep in-memory choice and malformed values default expanded", () => {
  for (const invalid of ["throw", "unexpected"]) {
    const life = lifecycle(), win = {
      innerWidth: 1200,
      matchMedia: () => ({ matches: false }),
      localStorage: {
        getItem() { if (invalid === "throw") throw Error("storage"); return "unexpected"; },
        setItem() { throw Error("storage"); },
      },
      addEventListener() {}, removeEventListener() {},
    };
    const api = loadSidebar(life.react, win);
    let state = life.render(() => api.useDesktopSidebar());
    assert.equal(state.collapsed, false);
    state.toggle(); state = life.render(() => api.useDesktopSidebar());
    assert.equal(state.collapsed, true);
    life.unmount();
  }
});

test("DS-05A actual sidebar keeps navigation callbacks, accessible labels and footer update state", () => {
  const api = loadSidebar({}, undefined), actions = [];
  const props = { email: "fixture@example.invalid", section: "orders", accountSelected: false,
    settingsSelected: false, updateAvailable: true, collapsed: false, narrow: false,
    onNavigate: id => actions.push(id), onAccount: () => actions.push("account"),
    onSettings: () => actions.push("settings"), onToggle: () => actions.push("toggle") };
  const render = overrides => api.default({ ...props, ...overrides });
  const tooltips = tree => descendants(tree, n => n.type === interactions.Tooltip);
  const buttons = tree => tooltips(tree).map(n => n.props.children({ ref: { current: null }, "aria-describedby": n.props.enabled === false ? undefined : "hint" }));
  let tree = render({});
  assert.equal(tooltips(tree).length, 8);
  assert.ok(tooltips(tree).slice(0, 6).every(n => n.props.enabled === false));
  const nav = buttons(tree).filter(n => n.props.className === "desktop-nav-item");
  assert.ok(buttons(tree).every(n => n.props.title === undefined));
  assert.deepEqual(nav.map(n => n.props["aria-label"]), ["运营中心", "工作台", "已刊登商品", "刊登记录", "订单管理", "售后管理"]);
  assert.equal(nav.filter(n => n.props["aria-current"] === "page").length, 1);
  assert.equal(nav[4].props["aria-current"], "page");
  for (const n of nav) n.props.onClick();
  buttons(tree).find(n => n.props.className === "desktop-profile").props.onClick();
  const settings = buttons(tree).find(n => n.props.className === "desktop-settings-icon");
  assert.equal(settings.props["aria-label"], "设置，有可用更新");
  settings.props.onClick();
  assert.equal(descendants(settings, n => n.props.className === "desktop-update-dot").length, 1);
  let toggle = descendants(tree, n => n.type === interactions.IconButton)[0];
  assert.equal(toggle.props["aria-pressed"], false);
  assert.equal(toggle.props["aria-expanded"], undefined);
  assert.equal(toggle.props.label, "紧凑导航");
  assert.equal(toggle.props.tooltip, "折叠导航");
  toggle.props.onClick();
  assert.deepEqual(actions, ["operations", "collections", "published", "history", "orders", "afterSales", "account", "settings", "toggle"]);
  tree = render({ collapsed: true, narrow: true, section: null, accountSelected: true });
  toggle = descendants(tree, n => n.type === interactions.IconButton)[0];
  assert.equal(toggle.props["aria-pressed"], true);
  assert.equal(toggle.props["aria-disabled"], true);
  assert.equal(toggle.props.tooltip, "窄窗口自动折叠导航");
  assert.ok(tooltips(tree).every(n => n.props.enabled !== false));
  toggle.props.onClick();
  // The owner must re-read the viewport even when the rendered narrow state
  // is stale. The hook, not this presentational component, guards preference writes.
  assert.equal(actions.length, 10);
  assert.equal(actions.at(-1), "toggle");
  assert.equal(buttons(tree).find(n => n.props.className === "desktop-profile").props["aria-current"], "page");
  assert.equal(buttons(tree).filter(n => n.props.className === "desktop-nav-item" && n.props["aria-current"] === "page").length, 0);
  tree = render({ collapsed: true });
  toggle = descendants(tree, n => n.type === interactions.IconButton)[0];
  assert.equal(toggle.props.label, "紧凑导航");
  assert.equal(toggle.props.tooltip, "展开导航");
  assert.equal(toggle.props["aria-pressed"], true);
  toggle.props.onClick();
  assert.equal(actions.at(-1), "toggle");
});

test("DS-05A shell layout preserves original business mounting and Ding anchoring", () => {
  const css = read("src/desktopShell.css"), app = read("src/App.tsx");
  assert.match(css, /\.desktop-shell\s*\{[^}]*--desktop-sidebar-width:\s*188px/);
  assert.match(css, /\.desktop-shell\[data-sidebar-collapsed="true"\]\s*\{\s*--desktop-sidebar-width:\s*56px/);
  assert.match(css, /\.desktop-sidebar\s*\{[^}]*position:\s*sticky[^}]*border-radius:\s*var\(--ui-radius-card\)/);
  assert.match(css, /\.desktop-content\s*\{[^}]*background:\s*var\(--ui-surface\)/);
  assert.match(css, /\.desktop-shell\[data-sidebar-collapsed="true"\] \.desktop-sidebar-footer\s*\{[^}]*flex-direction:\s*column/);
  assert.match(css, /--desktop-pane-start:\s*calc\(var\(--desktop-sidebar-width\) \+ 2 \* var\(--desktop-shell-gap\)\)/);
  assert.match(app, /data-sidebar-collapsed=\{sidebar\.collapsed\} data-window-narrow=\{sidebar\.narrow\}/);
  assert.match(css, /\.desktop-shell\[data-window-narrow="true"\] \.desktop-content > \.main-content\s*\{[^}]*padding:\s*18px 14px 24px/);
  assert.doesNotMatch(css, /@media\s*\(\s*max-width:\s*1000px/);
  assert.match(css, /\.desktop-connection-alert\s*\{[^}]*var\(--desktop-pane-start, 0px\)/);
  assert.match(css, /\.desktop-content > \.main-content\s*\{[^}]*border-radius:\s*inherit[^}]*background-clip:\s*padding-box/);
  assert.doesNotMatch(css, /\.desktop-content\s*\{[^}]*\boverflow\s*:/);
  assert.match(css, /\.desktop-sidebar-nav > \.una-tooltip-anchor\s*\{[^}]*width:\s*100%/);
  assert.match(css, /\.desktop-shell\[data-sidebar-collapsed="true"\] \.desktop-sidebar-footer > \.una-tooltip-anchor\s*\{[^}]*width:\s*34px/);
  assert.match(app, /onNavigate=\{target => \{ if \(settings \|\| target !== section\) requestLeave\(\(\) => \{ setSettings\(false\); setSection\(target\); \}\); \}\}/);
  for (const tab of ["inbox", "groups", "products"]) {
    assert.ok(app.includes('workspaceTab!=="'+tab+'"&&requestLeave(()=>{setChecked(new Set());setWorkspaceTab("'+tab+'");})'));
  }
  assert.match(app, /<div className="desktop-content">\s*<OperationFeedbackToaster sound=\{feedbackSound\} position=\{taskPanelOpen\?"bottom-center":"top-center"\} \/>\s*<ListingSyncMonitor accountId=\{accountId\} taskStore=\{backgroundTasks\} copyTaskStore=\{copyTasks\} \/>/);
  assert.doesNotMatch(app, /key=\{sidebar\.collapsed\}|key=\{sidebar\.narrow\}/);
  const native = JSON.parse(read("src-tauri/tauri.conf.json"));
  assert.equal(native.app.windows[0].minWidth, 780);
  assert.equal(native.app.windows[0].minHeight, 540);
  assert.notEqual(native.app.windows[0].decorations, false);
});


test("DS-05A media registration and cleanup failures degrade safely; partial listeners become inert", () => {
  for (const mode of ["modern-add", "modern-partial", "legacy-add", "modern-remove", "legacy-remove", "resize-remove", "all-add"]) {
    const life = lifecycle(), media = { matches: false };
    const listeners = new Map(), writes = [];
    const win = { innerWidth: 1200, matchMedia: () => media,
      localStorage: { getItem: () => null, setItem: (key, value) => writes.push(value) } };
    const register = kind => fn => {
      listeners.set(fn, kind);
      if (mode === "all-add" || mode === kind + "-add" || (kind === "modern" && mode === "modern-partial")) throw Error("register");
    };
    const remove = kind => fn => {
      if (mode === kind + "-remove" || (kind === "modern" && mode === "modern-partial") || mode === "all-add") throw Error("remove");
      listeners.delete(fn);
    };
    if (["modern-add","modern-partial","modern-remove","all-add"].includes(mode)) {
      media.addEventListener = (_, fn) => register("modern")(fn);
      media.removeEventListener = (_, fn) => remove("modern")(fn);
    }
    if (["modern-add","modern-partial","legacy-add","legacy-remove","all-add"].includes(mode)) {
      media.addListener = register("legacy");
      media.removeListener = remove("legacy");
    }
    win.addEventListener = (_, fn) => register("resize")(fn);
    win.removeEventListener = (_, fn) => remove("resize")(fn);
    const api = loadSidebar(life.react, win);
    const render = () => life.render(() => api.useDesktopSidebar());
    let state = render();
    assert.equal(state.collapsed, false);
    const observed = [...listeners];
    win.innerWidth = 780; media.matches = true;
    if (mode === "modern-partial") {
      observed.find(([, kind]) => kind === "modern")[0]();
      assert.equal(render().narrow, false, "partially registered modern callback is inert");
    }
    for (const [fn] of listeners) fn();
    state = render();
    assert.equal(state.narrow, mode !== "all-add", mode);
    assert.deepEqual(writes, []);
    // Even without any subscription, an attempted toggle rechecks width.
    if (mode === "all-add") { state.toggle(); state = render(); assert.equal(state.narrow, true); }
    assert.doesNotThrow(() => life.unmount());
    win.innerWidth = 1200; media.matches = false;
    for (const [fn] of observed) fn();
    for (const [fn] of listeners) fn();
    assert.equal(writes.length, 0);
    // The harness permits reading state after unmount to prove stale callbacks
    // did not write it; no new effects are scheduled with the same deps.
    assert.equal(render().narrow, true, mode + " cleanup");
  }
});

test("DS-05A optional shared Tooltip keeps anchor stable and releases disabled hint ownership", () => {
  const life = lifecycle(), timers = new Map(), listeners = new Set();
  let seq = 0;
  const doc = { body: {}, addEventListener: (_, fn) => listeners.add(fn), removeEventListener: (_, fn) => listeners.delete(fn) };
  const api = loadInteractions({ react: life.react, portal: node => node, globals: {
    document: doc, setTimeout(fn, delay) { timers.set(++seq, { fn, delay }); return seq; }, clearTimeout(id) { timers.delete(id); },
  } });
  const render = enabled => life.render(() => api.Tooltip({ text: "导航", enabled, describedBy: "existing",
    children: binding => h("button", { ...binding, "aria-label": "导航" }) }));
  const anchor = tree => descendants(tree, n => n.props.className === "una-tooltip-anchor")[0];
  const button = tree => descendants(tree, n => n.type === "button")[0];
  const bubble = tree => descendants(tree, n => n.props.className === "una-tooltip-bubble")[0];
  let tree = render(false);
  const ref = button(tree).props.ref;
  assert.equal(button(tree).props["aria-describedby"], "existing");
  assert.equal(descendants(tree, n => n.props.role === "tooltip").length, 0);
  anchor(tree).props.onFocus();
  assert.equal(timers.size, 0);
  tree = render(true);
  assert.equal(button(tree).props.ref, ref);
  assert.match(button(tree).props["aria-describedby"], /^existing /);
  anchor(tree).props.onPointerEnter({ pointerType: "mouse" });
  tree = render(true);
  assert.equal(timers.size, 1);
  assert.equal(listeners.size, 1);
  // Disable during pending reveal.
  tree = render(false); tree = render(false);
  assert.equal(button(tree).props.ref, ref);
  assert.equal(timers.size, 0);
  assert.equal(listeners.size, 0);
  assert.equal(button(tree).props["aria-describedby"], "existing");
  tree = render(true);
  anchor(tree).props.onPointerEnter({ pointerType: "mouse" });
  render(true);
  const [id, timer] = [...timers][0]; timers.delete(id); timer.fn();
  tree = render(true);
  assert.ok(bubble(tree));
  const oldEscape = [...listeners][0];
  tree = render(false); tree = render(false);
  assert.equal(bubble(tree), undefined);
  let prevented = false;
  oldEscape({ key: "Escape", preventDefault() { prevented = true; }, stopPropagation() {} });
  assert.equal(prevented, false);
  assert.equal(listeners.size, 0);
  life.unmount();
});

test("DS-05A UI Lab exercises real sidebar with isolated simulated width and draft state", () => {
  const life = lifecycle(), api = loadSidebar({}, undefined);
  const output = ts.transpileModule(read("src/UILab.tsx"), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText.replace("import.meta.env.DEV", "false");
  const exports = {};
  compileFunction(output, ["require", "exports"])(name => {
    if (name === "react") return life.react;
    if (name === "./ui") return ui;
    if (name === "./DesktopSidebar") return api;
    if (name === "./DesktopToolbar") return { default: () => null, DesktopToolbarScope: () => null };
    if (name === "./Icon") return { default: () => null, iconNames: [] };
    if (name === "./motion") return { MotionValue: () => null };
    if (name === "./uiInteractions") return interactions;
    if (name.endsWith(".css")) return {};
    return require(name);
  }, exports);
  const render = () => life.render(() => exports.ShellExamples());
  const sidebar = tree => descendants(tree, n => n.type === api.default)[0].props;
  const shell = tree => descendants(tree, n => n.props.className === "desktop-shell una-lab-shell-preview")[0].props;
  const range = tree => descendants(tree, n => n.props.type === "range")[0].props;
  const draft = tree => descendants(tree, n => n.type === ui.Field && n.props.label === "本地草稿")[0].props.children({ id: "draft" }).props;
  let tree = render();
  assert.equal(shell(tree).style.width, 1082);
  assert.equal(sidebar(tree).collapsed, false);
  draft(tree).onChange({ currentTarget: { value: "未保存标题" } });
  sidebar(tree).onToggle(); tree = render();
  assert.equal(sidebar(tree).collapsed, true);
  range(tree).onChange({ currentTarget: { value: "1000" } }); tree = render();
  assert.equal(shell(tree)["data-window-narrow"], true);
  sidebar(tree).onToggle(); tree = render();
  range(tree).onChange({ currentTarget: { value: "1001" } }); tree = render();
  assert.equal(sidebar(tree).collapsed, true);
  sidebar(tree).onToggle(); tree = render();
  assert.equal(sidebar(tree).collapsed, false);
  range(tree).onChange({ currentTarget: { value: "780" } }); tree = render();
  assert.equal(sidebar(tree).collapsed, true);
  range(tree).onChange({ currentTarget: { value: "1082" } }); tree = render();
  assert.equal(sidebar(tree).collapsed, false);
  sidebar(tree).onNavigate("orders"); tree = render();
  assert.equal(sidebar(tree).section, "orders");
  sidebar(tree).onAccount(); tree = render();
  assert.equal(sidebar(tree).accountSelected, true);
  sidebar(tree).onSettings(); tree = render();
  assert.equal(sidebar(tree).settingsSelected, true);
  assert.equal(draft(tree).value, "未保存标题");
  const check = descendants(tree, n => n.type === ui.Checkbox && n.props.label === "长内容 / 吸顶")[0];
  check.props.onChange({ currentTarget: { checked: true } }); tree = render();
  assert.equal(descendants(tree, n => n.props.className === "una-lab-shell-long").length, 1);
});


test("DS-05A actual toggle recovers in both directions when every viewport subscription fails", () => {
  for (const preference of ["expanded", "collapsed"]) {
    for (const initialWidth of [1100, 780]) {
      const life = lifecycle(), writes = [];
      const fail = () => { throw Error("native listener unavailable"); };
      const media = {
        matches: initialWidth <= 1000,
        addEventListener: fail, removeEventListener: fail,
        addListener: fail, removeListener: fail,
      };
      const win = {
        innerWidth: initialWidth, matchMedia: () => media,
        localStorage: { getItem: () => preference, setItem: (key, value) => writes.push([key, value]) },
        addEventListener: fail, removeEventListener: fail,
      };
      const api = loadSidebar(life.react, win);
      const render = () => life.render(() => api.useDesktopSidebar());
      function click(state) {
        const tree = api.default({ email: "", ...state, onToggle: state.toggle, section: "collections",
          accountSelected: false, settingsSelected: false, updateAvailable: false,
          onNavigate() {}, onAccount() {}, onSettings() {} });
        const control = descendants(tree, node => node.type === interactions.IconButton)[0];
        assert.equal(control.props["aria-disabled"], state.narrow || undefined);
        assert.equal(control.props["aria-pressed"], state.collapsed);
        // Exercise the real IconButton binding too, rather than bypassing the
        // sidebar and calling useDesktopSidebar().toggle directly.
        const wrapper = interactions.IconButton(control.props);
        const button = wrapper.props.children({ ref: { current: null }, "aria-describedby": "hint" });
        assert.notEqual(button.props.disabled, true);
        button.props.onClick();
        return render();
      }
      function resizeWithoutNotification(width) {
        win.innerWidth = width;
        media.matches = width <= 1000;
      }
      const savedCollapsed = preference === "collapsed";
      let state = render();
      assert.equal(state.narrow, initialWidth <= 1000);
      assert.equal(state.collapsed, initialWidth <= 1000 || savedCollapsed);
      if (initialWidth === 780) {
        state = click(state);
        assert.equal(state.narrow, true);
        assert.deepEqual(writes, []);
        resizeWithoutNotification(1100);
        state = click(state);
        assert.equal(state.narrow, false, "initially narrow window can recover");
        assert.equal(state.collapsed, savedCollapsed);
        assert.deepEqual(writes, []);
      }
      // No resize callback is delivered in either direction.
      resizeWithoutNotification(780);
      state = click(state);
      assert.equal(state.narrow, true);
      assert.equal(state.collapsed, true);
      assert.deepEqual(writes, []);
      state = click(state);
      assert.equal(state.narrow, true, "genuine narrow click is not a manual toggle");
      assert.deepEqual(writes, []);
      resizeWithoutNotification(1100);
      state = click(state);
      assert.equal(state.narrow, false, "stale narrow button must reach the owner");
      assert.equal(state.collapsed, savedCollapsed);
      assert.deepEqual(writes, [], "recovery must not change the saved preference");
      state = click(state);
      assert.equal(state.collapsed, !savedCollapsed);
      assert.deepEqual(writes, [["una-seller:shell:sidebar", savedCollapsed ? "expanded" : "collapsed"]]);
      life.unmount();
    }
  }
});

test("DS-05B actual scope outlet forwards controlled native filters, hides inactive pages and supports standalone pages", () => {
  const output = ts.transpileModule(read("src/DesktopToolbar.tsx"), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  let outlet = null;
  let target = null;
  const portals = [];
  const Context = { Provider: "mock-provider" };
  const exports = {};
  compileFunction(output, ["require", "exports"])(name => {
    if (name === "react") return {
      createContext: () => Context,
      useContext: () => outlet,
      useState: () => [target, value => { target = value; }],
    };
    if (name === "react-dom") return { createPortal: (children, destination) => { portals.push({ children, destination }); return children; } };
    if (name === "./storeDisplayName") {
      const names = {};
      compileFunction(ts.transpileModule(read("src/storeDisplayName.ts"), { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText, ["exports"])(names);
      return names;
    }
    if (name === "./storeModes") {
      const modes = {};
      compileFunction(ts.transpileModule(read("src/storeModes.ts"), { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText, ["exports"])(modes);
      return modes;
    }
    if (name === "./ui") return ui;
    return require(name);
  }, exports);
  let selected = "MX:remote";
  const filters = h("select", { value: selected, onChange: e => { selected = e.target.value; } });
  const initial = exports.DesktopToolbarScope({ children: filters });
  assert.equal(initial.props.children, filters);
  outlet = { target: null };
  assert.equal(exports.DesktopToolbarScope({ children: filters }), null);
  const frame = exports.default({ pageLabel: "订单管理", children: h("main") });
  const slot = descendants(frame, n => n.props.className === "desktop-toolbar-scope")[0];
  const destination = {};
  slot.props.ref(destination);
  assert.equal(target, destination);
  outlet = { target };
  assert.equal(exports.DesktopToolbarScope({ children: filters }), filters);
  assert.deepEqual(portals, [{ children: filters, destination }]);
  portals[0].children.props.onChange({ target: { value: "BR:fulfillment" } });
  assert.equal(selected, "BR:fulfillment");
  assert.equal(exports.DesktopToolbarScope({ children: filters, visible: false }), null);
  assert.equal(portals.length, 1);
  assert.equal(descendants(frame, n => n.type === ui.Button).length, 0, "global toolbar must not expose store management");
  assert.equal(descendants(frame, n => n.props.className === "desktop-toolbar-actions").length, 0, "unused toolbar slot must be removed");
  assert.equal(descendants(frame, n => n.props.className === "desktop-toolbar-task").length, 1);
  const store = { nickname: "测试店", seller_id: "123", publication_mode: "standard_up", status:"connected", marketplaces_status:"verified", operation_mode_status:"verified" };
  assert.equal(exports.toolbarStoreLabel(store), "测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, display_name: "主店", publication_mode_checked_at: "2026-12-07" }), "主店");
  assert.equal(exports.toolbarStoreLabel({ ...store, publication_mode_checked_at: "2026-12-07" }), "测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, publication_mode: "legacy_candidate", publication_mode_checked_at: "2026-12-07" }), "测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, operation_mode: "fully_managed", listing_mode: "up" }), "全托 · UP · 测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, operation_mode: "self_shipping", listing_mode: "up" }), "自发货 · UP · 测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, operation_mode: "undetermined", listing_mode: "undetermined", publication_mode_checked_at: "2026-12-07" }), "测试店");
  assert.equal(exports.toolbarStoreLabel({ ...store, nickname: "", publication_mode: "undetermined", publication_mode_checked_at: "2026-12-07" }), "123");
});

test("custom store names propagate to operations, listing tasks and publication targets", () => {
  const operations = read("src/OperationsPage.tsx");
  const monitor = read("src/ListingSyncMonitor.tsx");
  const ownProducts = read("src/OwnProductsPage.tsx");
  assert.match(operations, /watchStoreList/);
  assert.match(operations, /displayStoreName\(row\.store_id/);
  assert.match(operations, /displayStoreName\(store\.store_id/);
  assert.match(monitor, /watchStoreList/);
  assert.match(monitor, /watchStoreList\(syncStoreNames\)/);
  assert.match(monitor, /taskStore\.relabel/);
  assert.match(monitor, /\[feedback,accountId,taskStore,copyTaskStore\]/);
  assert.match(ownProducts, /target\.store_name/);
  const orders = read("src/OrdersPage.tsx");
  assert.match(orders, /className="orders-subline" title=\{\(\s*storeDisplayName/);
  assert.match(orders, /Array\.from\(storeDisplayName[\s\S]*?\.slice\(0, 12\)/);
  const stores = read("src/StoresPage.tsx");
  assert.match(stores, /una-visually-hidden/);
  assert.match(stores, /aria-hidden="true"/);
  assert.match(stores, /store-alias-count-over/);
  assert.match(read("src/styles.css"), /\.store-alias-count-over/);
  assert.match(operations, /official_nickname: string/);
});

test("DS-05B preserves real page scope handlers, hidden page boundary, non-overlay toolbar and single task slot", () => {
  const app = read("src/App.tsx"), published = read("src/PublishedListingsPage.tsx");
  const orders = read("src/OrdersPage.tsx"), operations = read("src/OperationsPage.tsx");
  const css = read("src/desktopShell.css");
  assert.match(app, /<DesktopToolbar pageLabel=/);
  assert.match(app, /<PublishedListingsPage[^>]+visible=\{!settings\}/);
  assert.match(app, /\{\(section === "orders" \|\| orderSyncActive\) && <div hidden=\{settings \|\| section !== "orders"\}[^>]*>\s*<OrdersPage beginSync=\{beginOrderSync\}/);
  assert.match(app, /<OrdersPage[^>]+visible=\{!settings && section === "orders"\}/);
  assert.doesNotMatch(app, /onManageStores=/);
  assert.match(app, /const openStoreSettings = \(\) => requestLeave\(\(\) => \{ setSettings\(true\); setSettingsSection\("stores"\); \}\)/);
  assert.match(app, /<PublishedListingsPage[^>]+onOpenStoreSettings=\{openStoreSettings\}/);
  assert.match(app, /<OrdersPage[^>]+onOpenStoreSettings=\{openStoreSettings\}/);
  assert.doesNotMatch(css, /desktop-toolbar-actions/);
  assert.doesNotMatch(read("src/DesktopToolbar.tsx"), /店铺管理/);
  assert.match(published, /<DesktopToolbarScope visible=\{visible\}>/);
  assert.match(published, /if \(!hasUnsaved\(\) \|\| await allowDiscard\(\)\) \{ setStoreId\(next\); setScope\(""\); \}/);
  assert.match(published, /if \(!hasUnsaved\(\) \|\| await allowDiscard\(\)\) setScope\(next\)/);
  assert.match(orders, /<DesktopToolbarScope visible=\{visible\} inlineClassName=/);
  assert.match(orders, /setStoreChoice\(id\); setScopeChoice\(id === "all" \? "all" : ""\)/);
  assert.match(orders, /setScopeChoice\(event.target.value\)/);
  assert.ok(orders.indexOf("<DesktopToolbarScope") < orders.indexOf("<ScopedOrders key="));
  assert.match(operations, /setScope\(e.target.value\); setSite\(""\)/);
  assert.match(operations, /setSite\(e.target.value\)/);
  assert.match(css, /\.desktop-toolbar\s*\{[^}]*position:\s*sticky[^}]*height:\s*var\(--desktop-toolbar-height\)/);
  assert.match(css, /--desktop-toolbar-height:\s*48px/);
  assert.match(css, /scroll-padding-top:\s*var\(--desktop-toolbar-safe-top\)/);
  assert.doesNotMatch(css, /\.desktop-toolbar[^}]*height:\s*0\b/);
  assert.doesNotMatch(read("src/DesktopToolbar.tsx"), /setInterval|setTimeout|\bfetch\(|localStorage/);
  // DS-05C now owns the reserved task outlet; exactly one instance, not a floating sibling.
  assert.equal((app.match(/<BackgroundTaskIsland\b/g) ?? []).length, 1);
  assert.match(app, /task=\{<BackgroundTaskIsland store=\{backgroundTasks\}/);
  assert.doesNotMatch(app, /<ListingSyncMonitor[^>]*\/>\s*<BackgroundTaskIsland/);
});

test("WB-06D single listing copy binds the selected source, durable task and product-library jump",()=>{
  const view=read("src/PublishedListingView.tsx");
  const action=read("src/CopyToOwnProductAction.tsx");
  const app=read("src/App.tsx");
  const products=read("src/OwnProductsPage.tsx");
  const listingCss=read("src/publishedListings.css");
  assert.match(view,/item_id:selected\.id/);
  assert.match(view,/taskStore=\{copyTaskStore\}/);
  assert.match(view,/onOpenProduct=\{onOpenOwnProduct\}/);
  assert.match(action,/taskStore\.begin\(selection,sourceTitle,againFrom\)/);
  assert.match(action,/setConfirmAgain\(entry\.request_id\)/);
  assert.match(action,/确认创建新副本/);
  assert.match(action,/startCopyTask\(copyTaskPayload\(current!\),AbortSignal\.any\(\[lifetime,AbortSignal\.timeout\(12_000\)\]\)\)/);
  assert.match(action,/taskStore\.requestStatus\(current\.request_id/);
  assert.match(action,/onOpenProduct\(productId\)/);
  assert.match(app,/if\(!guard\(\)\)return false;\s*setSettings\(false\);setSection\("collections"\);setWorkspaceTab\("products"\);setInitialOwnProductId\(id\)/);
  assert.match(products,/initialSelectedId/);
  assert.match(products,/getOwnProduct\(selected,c\.signal\)/);
  assert.doesNotMatch(action,/confirmPublication|confirmPublicationTarget/);
  assert.match(listingCss,/\.published-detail-toolbar \.copy-product-button/);
  assert.match(listingCss,/\.published-detail-toolbar \.copy-product-confirm-primary/);
});

test("WB-06D copy-task polling survives an unavailable legacy listing-sync feed",()=>{
  const monitor=read("src/ListingSyncMonitor.tsx");
  const copyPoll=monitor.indexOf("const copyPoll=Promise.all(copyBatch.map");
  const listingPoll=monitor.indexOf('"/api/v1/stores/listing-sync-tasks"');
  assert.ok(copyPoll>=0&&listingPoll>copyPoll,"copy status polling must start independently before listing-feed readback");
  assert.match(monitor,/let listingFailed=false;\s*try\s*\{/);
  assert.match(monitor,/lastListingItems=response\.items/);
  assert.match(monitor,/listingIncomplete=listingFailed\?/);
  assert.match(monitor,/listingFailed\|\|copyIncomplete\.length>0\s*\? 5_000/);
  assert.match(monitor,/missingProductIdentity=copy\.state==="completed"&&!copy\.product_id/);
  assert.match(monitor,/title:"商品入库结果待核实"/);
});

test("WB-06D managed image wall uses saved revision, owner-scoped asset reads and existing gallery gestures",()=>{
  const products=read("src/OwnProductsPage.tsx");
  const editor=read("src/ListingFieldsEditor.tsx");
  const wall=read("src/CopyImageWall.tsx");
  const gallery=read("src/ListingGalleryWall.tsx");
  const api=read("src/ownProducts.ts");
  assert.match(products,/product\.managed_copy_images\?active=><CopyImageWall/);
  assert.match(products,/edit\.expected_revision!==product\.revision/);
  assert.match(products,/next\.revision!==result\.revision/);
  assert.match(products,/copyTaskStore\?\.markStale\(entry\.task_id\)/);
  assert.match(products,/官方刊登暂未开放/);
  assert.match(editor,/renderManagedImages\?renderManagedImages\(activeTab==="images"\)/);
  assert.match(wall,/action:"retry",variant_key:groupKey,position:slots\[index\]\.position/);
  assert.match(wall,/imageGroupEdit\(current,groupKey/);
  assert.match(wall,/getAssetSignedRead\(slot\.asset_id!/);
  assert.match(gallery,/if\(managed\)\{managed\.onReorder\(from,to\);return;\}/);
  assert.match(api,/\/copy-images/);
  assert.match(api,/\/signed-read/);
  assert.doesNotMatch(wall,/startCopyTask|confirmPublication|image_urls:/);
});
test("DS-06 published listing browser uses shared scope, search and view controls", () => {
  const page = read("src/PublishedListingsPage.tsx");
  const view = read("src/PublishedListingView.tsx");
  assert.match(page, /import \{ Button, Input, Select \} from "\.\/ui"/);
  assert.match(page, /<Select className="published-scope-select" aria-label="刊登店铺"/);
  assert.match(page, /<Select className="published-scope-select" aria-label="刊登站点和物流模式"/);
  assert.doesNotMatch(view, /搜索当前页/);
  assert.match(view, /import \{ SegmentedControl \} from "\.\/uiInteractions"/);
  assert.match(view, /label="商品查看方式"/);
  assert.match(page, /<Input type="search" aria-label="搜索本站点全部商品"/);
  assert.doesNotMatch(view, /published-view-switch" role="group"/);
});

// Render the actual store card, not a separately maintained classification.
test("AUTH-02 actual StoresPage renders independent modes and automatic verification states", () => {
  function loadTS(path, resolve) {
    const output = ts.transpileModule(read(path), {
      compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    }).outputText;
    const exports = {};
    compileFunction(output, ["require", "exports"])(resolve ?? require, exports);
    return exports;
  }
  const base = {
    id: "store", nickname: "测试店", seller_id: "123", status: "connected", marketplaces_status: "verified",
    marketplaces: [{ site_id: "MLM", logistic_type: "remote", user_id: 456 }],
    operation_mode: "self_shipping", listing_mode: "up", operation_mode_status: "verified", fti_subtype: "unknown",
    publication_mode: "standard_up", publication_mode_checked_at: "2026-12-19T06:00:00Z",
    operations_enabled: true, messages_enabled: true, read_only_protection: false, publication_enabled: true,
  };
  const fixtures = [
    base,
    { ...base, id: "pending", seller_id: "124", operation_mode: "undetermined", listing_mode: "undetermined", operation_mode_status: "pending" },
    { ...base, id: "active", seller_id: "125", operation_mode: "undetermined", listing_mode: "undetermined", operation_mode_status: "verifying" },
    { ...base, id: "failed", seller_id: "126", operation_mode: "undetermined", listing_mode: "undetermined", operation_mode_status: "failed" },
    { ...base, id: "paused", seller_id: "127", operation_mode: "undetermined", listing_mode: "undetermined", operation_mode_status: "paused" },
    { ...base, id: "publication-missing", seller_id: "128", publication_mode: "undetermined", publication_mode_checked_at: null },
  ];
  const page = loadTS("src/StoresPage.tsx", name => {
    if (name === "./uiInteractions") return interactions;
    if (name === "./auth") return { authLifetime: () => new AbortController().signal };
    if (name === "./StoreSitePreferences") return { useStoreSitePreferences: () => ({ hidden: {}, ready: true, busy: false }) };
    if (name === "./storeSiteVisibility") return { isStoreSiteVisible: () => true };
    if (name === "./DevelopmentDiagnostics") return { recordCacheHit() {} };
    if (name === "./stores") return {
      cachedStores: () => fixtures,
      storeOperationFields: { operations: "operations_enabled", messages: "messages_enabled", read_only: "read_only_protection", publication: "publication_enabled" },
      completeStoreOperationSettings: row => !!row && ["operations_enabled", "messages_enabled", "read_only_protection", "publication_enabled"].every(key => typeof row[key] === "boolean"),
    };
    if (name === "./StorePerformancePanel") return loadTS("src/StorePerformancePanel.tsx", child => {
      if (child === "./auth") return { authLifetime: () => new AbortController().signal };
      if (child === "./marketplaceLabels") return { marketplaceScopeLabel: (a,b) => a+":"+b };
      if (child === "./stores") return {};
      if (child === "./storePerformance") return loadTS("src/storePerformance.ts");
      return require(child);
    });
    if (name === "./storeDisplayName") return loadTS("src/storeDisplayName.ts");
    if (name === "./storeModes") return loadTS("src/storeModes.ts");
    if (name === "./marketplaceLabels") return { sourceSiteLabel: value => value };
    return require(name);
  });
  const html = markup(page.default, {});
  assert.doesNotMatch(html, /解除绑定/);
  fixtures[0] = { ...fixtures[0], can_unbind: true };
  assert.equal((markup(page.default, {}).match(/解除绑定/g) ?? []).length, 1);
  assert.equal((html.match(/class="store-operation-toggle"/g) ?? []).length, fixtures.length * 4);
  assert.equal((html.match(/同步绩效 \/ 额度<\/button>/g) ?? []).length, fixtures.length);
  assert.match(html,/未同步数据待核实/);

  assert.match(html, /aria-hidden="true">自发货<\/span>/);
  assert.match(html, /aria-hidden="true">UP<\/span>/);
  assert.match(html, /经营模式：自发货产品分组/);
  assert.match(html, /FTI 独立身份仍待核实/);
  assert.match(html, /aria-hidden="true">核实中<\/span>/);
  assert.match(html, /aria-hidden="true">核实失败<\/span>/);
  assert.match(html, /经营模式待自动核实/);
  assert.doesNotMatch(html, />核实店铺模式<\/button>/);
  assert.match(html, /aria-hidden="true">已暂停<\/span>/);
  assert.equal((html.match(/>核实刊登模式<\/button>/g) ?? []).length, 1);
});
