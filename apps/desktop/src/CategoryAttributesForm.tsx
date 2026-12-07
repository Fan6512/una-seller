import { useEffect, useState } from "react";
import { getCBTCategoryRules, type CBTCategoryRules, type CBTAttributeRule } from "./collections";
import type { CategoryAttributeValue } from "./listingFields";

const decimal = /^-?\d+(?:\.\d+)?$/u;
const supportedTypes = new Set(["string", "number", "number_unit", "list", "boolean"]);
const deferredTags = ["conditional_required", "variation_attribute", "allow_variations", "size_grid_required",
  "multivalued", "read_only", "fixed", "hidden"];

export const choicesFor = (rule: CBTAttributeRule) => Array.isArray(rule.values) ? rule.values.filter(v => v?.id != null && v.name) : [];
export const unitsFor = (rule: CBTAttributeRule) => Array.isArray(rule.allowed_units) ? rule.allowed_units.filter(u => u?.id && u.name) : [];
export const enumOnly = (rule: CBTAttributeRule) => rule.value_type === "list" || rule.value_type === "boolean";
export const requiredAttribute = (rule: CBTAttributeRule, technical?: readonly string[]) =>
  Boolean(rule.tags?.required || rule.tags?.new_required || technical?.includes(rule.id));

export const variantRuleEditable = (rule: CBTAttributeRule) =>
  !["read_only","hidden","fixed","multivalued","conditional_required","size_grid_required"].some(t=>rule.tags?.[t]) &&
  (enumOnly(rule) ? choicesFor(rule).length > 0 :
    rule.value_type === "number_unit" ? unitsFor(rule).length > 0 :
      rule.value_type === "string" || rule.value_type === "number");

function validation(rule: CBTAttributeRule, field: CategoryAttributeValue | undefined, mandatory: boolean) {
  if (!field?.value.trim()) return mandatory ? "待填写必填值" : "";
  if (Array.from(field.value).length > Math.min(rule.value_max_length || 500, 500)) return "超出官方长度上限";
  if ((enumOnly(rule) || field.value_id) && !choicesFor(rule).some(choice => String(choice.id) === field.value_id)) {
    return "请选择该类目的官方选项";
  }
  if (rule.value_type === "number" || rule.value_type === "number_unit") {
    if (!decimal.test(field.value)) return "请输入数字";
    if (rule.value_type === "number_unit" && !unitsFor(rule).some(unit => unit.id === field.unit_id)) return "请选择官方单位";
  }
  if (rule.value_type !== "number_unit" && field.unit_id) return "当前字段不接受单位";
  return "";
}

export default function CategoryAttributesForm({ category, values, onChange, disabled, onRules, hasVariants = false, managedAttributeIDs = [], packageSummary }: {
  category: string;
  values: CategoryAttributeValue[];
  onChange: (values: CategoryAttributeValue[]) => void;
  disabled: boolean;
  onRules?: (rules: CBTCategoryRules | null) => void;
  hasVariants?: boolean;
  managedAttributeIDs?: readonly string[];
  packageSummary?: string;
}) {
  const [result, setResult] = useState<CBTCategoryRules | null>(null);
  const [requestError, setRequestError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const validCategory = /^CBT[0-9]{1,15}$/.test(category);
  useEffect(() => {
    setResult(null);
    setRequestError("");
    if (!validCategory) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]);
    const timer = window.setTimeout(() => {
      void getCBTCategoryRules(category, signal).then(data => {
        if (!controller.signal.aborted) {
          if (data.category_id !== category || !Array.isArray(data.attributes)) throw new Error("官方规则和当前类目不一致");
          setResult(data);
        }
      }).catch((error: unknown) => {
        if (!controller.signal.aborted) setRequestError(error instanceof Error ? error.message : "当前无法读取 CBT 属性");
      });
    }, 250);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [category, validCategory, attempt]);

  const current = result?.category_id === category ? result : null;
  useEffect(() => { onRules?.(current); }, [current, onRules]);
  const translations = current?.translations_zh ?? {};
  const display = (name: string) => Object.hasOwn(translations, name) ? translations[name] + " · " + name : name;
  const categories = current?.path?.map(node => node.name) ?? [];
  const rules = (current?.attributes ?? []).filter(rule => rule && /^[A-Z][A-Z0-9_]{0,79}$/.test(rule.id));
  const managed = new Set(managedAttributeIDs);
  const commonRules = rules.filter(rule => !hasVariants || rule.hierarchy !== "CHILD_PK");
  const editable = commonRules.filter(rule => !managed.has(rule.id) && rule.hierarchy !== "CHILD_DEPENDENT" && supportedTypes.has(rule.value_type ?? "") &&
    !deferredTags.some(tag => rule.tags?.[tag] &&
      !(rule.hierarchy === "CHILD_PK" && (tag === "allow_variations" || tag === "variation_attribute"))) &&
    (!enumOnly(rule) || choicesFor(rule).length > 0) &&
    (rule.value_type !== "number_unit" || unitsFor(rule).length > 0));
  const newestFirst = values.slice().reverse();
  const active = new Map(values.filter(value => value.category_id === category)
    .map(value => [value.id, value]));
  const retained = current ? values.filter(value => (value.value || value.unit_id) && !managed.has(value.id) &&
    (value.category_id !== category || !editable.some(rule => rule.id === value.id))) : values.filter(value => !managed.has(value.id));
  const managedRules = rules.filter(rule => managed.has(rule.id));
  const managedRuleSupported = (rule: CBTAttributeRule) => {
    if (["CHILD_PK", "CHILD_DEPENDENT"].includes(rule.hierarchy ?? "") ||
      ["read_only", "fixed", "multivalued", "conditional_required", "size_grid_required"]
        .some(tag => rule.tags?.[tag])) return false;
    if (rule.value_type === "number") return true;
    if (rule.value_type !== "number_unit") return false;
    const rawUnits = Array.isArray(rule.allowed_units) ? rule.allowed_units : [];
    const unitIDs = rawUnits.length
      ? rawUnits.map(unit => String(unit?.id ?? "").toLowerCase())
      : [String(rule.default_unit ?? "").toLowerCase()];
    const metricUnits = rule.id === "PACKAGE_WEIGHT" ? new Set(["g", "kg"]) : new Set(["cm", "mm", "m"]);
    return unitIDs.some(unit => metricUnits.has(unit));
  };
  const managedUnsupported = managedRules.filter(rule => !managedRuleSupported(rule));
  const covered = new Set([...editable.map(rule => rule.id),
    ...managedRules.filter(managedRuleSupported).map(rule => rule.id),
    ...(hasVariants ? rules.filter(rule => rule.hierarchy === "CHILD_PK" && variantRuleEditable(rule)).map(rule => rule.id) : [])]);
  const deferredRequired = [...new Set([...(current?.technical_requirements ?? []),
    ...rules.filter(rule => requiredAttribute(rule)).map(rule => rule.id)])].filter(id => !covered.has(id));
  const platformManaged = (rule?: CBTAttributeRule) => Boolean(rule &&
    (rule.hierarchy === "CHILD_DEPENDENT" || rule.tags?.read_only || rule.tags?.fixed || rule.tags?.hidden));
  const special = current && (!current.technical_specs_verified || current.special_requirements ||
    deferredRequired.length > 0 || managedUnsupported.length > 0 ||
    commonRules.some(rule => !covered.has(rule.id) && !platformManaged(rule)));
  const recordKey = (value: CategoryAttributeValue) => value.category_id + ":" + value.id;

  function setField(id: string, value: string, valueID?: string, unitID?: string) {
    onChange([...values.filter(field => field.category_id !== category || field.id !== id),
      { category_id: category, id, value, value_id: valueID, unit_id: unitID }]);
  }

  return <fieldset>
    <legend>CBT 官方属性</legend>
    {packageSummary&&<div className="listing-package-summary" aria-label="包装属性只读映射">{packageSummary}</div>}
    {!validCategory && <p className="listing-fields-note">选择 CBT 类目后加载对应属性。</p>}
    {validCategory && !current && !requestError && <p role="status">正在读取类目规则…</p>}
    {requestError && <>
      <p className="listing-validation" role="alert">{requestError}。仍可保存工作稿。</p>
      <button type="button" disabled={disabled} onClick={() => setAttempt(n => n + 1)}>重新读取类目规则</button>
    </>}
    {current && <>
      {categories.length > 0 && <>
        {current.path_zh?.length === categories.length &&
          <p className="listing-fields-note">{current.path_zh.join(" / ")}</p>}
        <p className="listing-fields-note">{categories.join(" / ")}</p>
      </>}
      {special && <p className="listing-validation" role="status">该分类存在特殊官方要求，需要在刊登前进一步校验。
        {!current.technical_specs_verified && " 补充技术规范尚未核实。"}</p>}
      {managedUnsupported.length > 0 && <p className="listing-validation" role="status">
        当前类目的包装属性不能由统一包装字段安全映射：{managedUnsupported.map(rule => display(rule.name || rule.id)).join("、")}。
        官方层级、数值类型或限制不兼容；刊登前需要核实，系统不会伪造映射。
      </p>}
      {deferredRequired.length > 0 && <p className="listing-validation">必填项，刊登前核实：{deferredRequired.map(id => {
        const names = current.technical_requirement_names;
        const rule = rules.find(r => r.id === id);
        const name = names && Object.hasOwn(names, id) ? names[id] : rule?.name || id;
        return display(name) + (platformManaged(rule) ? "（平台依赖／只读，需核实平台填充）" : "（暂无可编辑控件，需人工核实）");
      }).join("、")}。可保存工作稿，刊登前核实。</p>}
      {rules.length === 0 && <p className="listing-fields-note">官方未返回可用属性。仍需在刊登前校验。</p>}
      {([["必填属性",editable.filter(rule=>requiredAttribute(rule,current.technical_requirements))],
        ["推荐属性",editable.filter(rule=>!requiredAttribute(rule,current.technical_requirements)&&rule.tags?.recommended===true)],
        ["其他属性",editable.filter(rule=>!requiredAttribute(rule,current.technical_requirements)&&rule.tags?.recommended!==true)]] as const).map(([heading,group])=>group.length>0&&
        <details key={category+":"+heading} className="listing-attribute-group" open={heading==="必填属性"||heading==="推荐属性"}>
          <summary>{heading}（{group.length}）</summary><div className="listing-field-grid">
        {group.map(rule => {
          const field = active.get(rule.id);
          const label = display(rule.name || rule.id);
          const mandatory = requiredAttribute(rule, current.technical_requirements);
          const choices = choicesFor(rule);
          const hasChoices = enumOnly(rule) || ((rule.value_type === "string" || rule.value_type === "number") && choices.length > 0);
          const issue = validation(rule, field, mandatory);
          const prior = !field?.value.trim() && !field?.unit_id
            ? newestFirst.find(value => value.category_id !== category && value.id === rule.id && value.value.trim())
            : undefined;
          const priorIssue = prior && validation(rule, prior, mandatory);
          const priorOption = prior?.value_id && choicesFor(rule).find(choice => String(choice.id) === prior.value_id);
          return <div key={rule.id}>
            <label>{label}{mandatory && " · 必填"}{rule.hierarchy === "PARENT_PK" && " · 家族共用"}
              {!enumOnly(rule) && <input disabled={disabled} value={field?.value ?? ""}
                inputMode={rule.value_type === "string" ? "text" : "decimal"}
                aria-required={mandatory} aria-invalid={Boolean(issue)}
                maxLength={Math.min(rule.value_max_length || 500, 500)}
                onChange={event => setField(rule.id, event.target.value, undefined,
                  rule.value_type === "number_unit" ? field?.unit_id : undefined)} />}
              {hasChoices && <select aria-label={enumOnly(rule) ? undefined : label + " 官方选项"}
                disabled={disabled} value={field?.value_id ?? ""}
                aria-required={mandatory} aria-invalid={Boolean(issue)}
                onChange={event => {
                  const id = event.target.value;
                  const choice = choices.find(candidate => String(candidate.id) === id);
                  setField(rule.id, choice?.name ?? "", choice ? id : undefined);
                }}>
                <option value="">请选择</option>
                {field?.value_id && !choices.some(choice => String(choice.id) === field.value_id) &&
                  <option value={field.value_id} disabled>{field.value}（已保存，待核实）</option>}
                {choices.map(choice => <option key={String(choice.id)} value={String(choice.id)}>{display(choice.name)}</option>)}
              </select>}
            </label>
            {rule.value_type === "number_unit" && <label>{label} 单位
              <select disabled={disabled} value={field?.unit_id ?? ""}
                onChange={event => setField(rule.id, field?.value ?? "", undefined, event.target.value || undefined)}>
                <option value="">请选择单位</option>
                {field?.unit_id && !unitsFor(rule).some(unit => unit.id === field.unit_id) &&
                  <option value={field.unit_id} disabled>{field.unit_id}（已保存，待核实）</option>}
                {unitsFor(rule).map(unit => <option key={unit.id} value={unit.id}>{unit.name}</option>)}
              </select>
            </label>}
            {issue && <small className="listing-validation">{issue} · 可保存工作稿</small>}
            {prior && <div>
              <small>历史参考（{prior.category_id}）：{prior.value}{prior.unit_id ? " " + prior.unit_id : ""}</small>
              {priorIssue
                ? <small className="listing-validation"> · 待核实：{priorIssue}</small>
                : <button type="button" disabled={disabled}
                    onClick={() => setField(rule.id, priorOption ? priorOption.name : prior.value, prior.value_id, prior.unit_id)}>
                    沿用此值
                  </button>}
            </div>}
          </div>;
        })}
      </div></details>)}
    </>}
    {retained.length > 0 && <details>
      <summary>{current ? "当前未采用的已填属性" : "已保存属性"}（{retained.length}）</summary>
      <ul>{retained.map(value => <li key={recordKey(value)}>
        {value.category_id} · {value.id} · {value.value}{value.unit_id ? " " + value.unit_id : ""}
        {" "}<button type="button" disabled={disabled}
          onClick={() => onChange(values.filter(field => recordKey(field) !== recordKey(value)))}>移除</button>
      </li>)}</ul>
    </details>}
  </fieldset>;
}
