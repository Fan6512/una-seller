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
  assert.deepEqual(imports.sort(), ["./Icon", "./motion", "./motion.css", "./styles.css", "./ui", "./uiInteractions", "./uiLab.css", "react", "react-dom/client"].sort());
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
