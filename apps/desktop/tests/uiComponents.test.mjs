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
  assert.match(html, /una-button-label-loading">保存/);
  assert.match(html, /aria-hidden="true">…/);
  assert.match(read("src/ui.css"), /\.una-button-label-loading\s*\{\s*opacity:\s*0/);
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
});

test("DS-04A native Input, NumberInput and Select do not coerce values or callbacks", () => {
  const changes = [];
  const onChange = e => changes.push(e.target.value);
  const number = ui.NumberInput({ value: "", min: 0, step: ".01", onChange });
  assert.equal(number.props.value, "");
  assert.equal(number.props.step, ".01");
  assert.equal(number.props.min, 0);
  assert.equal(number.props.type, "number");
  number.props.onChange({ target: { value: "001.20" } });
  assert.deepEqual(changes, ["001.20"]);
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
  assert.match(html, /aria-checked="mixed"/);
  assert.match(html, /全选/);
  const ref = { current: { indeterminate: false } };
  let apply;
  const mock = load({ useRef: () => ref, useLayoutEffect: fn => { apply = fn; } });
  mock.Checkbox({ label: "全选", indeterminate: true });
  apply();
  assert.equal(ref.current.indeterminate, true);
  mock.Checkbox({ label: "全选", indeterminate: false });
  apply();
  assert.equal(ref.current.indeterminate, false);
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
  assert.deepEqual(imports.sort(), ["./Icon", "./motion", "./motion.css", "./styles.css", "./ui", "./uiLab.css", "react", "react-dom/client"].sort());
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
