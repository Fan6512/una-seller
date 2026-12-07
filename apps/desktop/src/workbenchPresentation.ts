import type { CBTAttributeRule } from "./collections";
// Display-only helpers; never mutate a saved draft or official attribute.
export type WorkbenchView = "split" | "list" | "editor";
type PackageFields = {weight_g:string;length_cm:string;width_cm:string;height_cm:string};
function positive(raw:string, max:number, integer=false):number|null {
  if(!(integer?/^\d+$/:/^\d+(?:\.\d+)?$/).test(raw))return null;
  const n=Number(raw);
  return Number.isFinite(n)&&n>0&&n<=max?n:null;
}
export function packagePresentation(fields:PackageFields) {
  const weight=positive(fields.weight_g,1_000_000,true);
  const length=positive(fields.length_cm,10_000),width=positive(fields.width_cm,10_000),height=positive(fields.height_cm,10_000);
  const dimensions=length!==null&&width!==null&&height!==null?[length,width,height]:null;
  const volumetric=dimensions?(dimensions.reduce((a,b)=>a*b,1)/6000).toFixed(2)+"kg":null;
  return {volumetric,summary:[weight===null?"重量—":weight+"g",dimensions?dimensions.join("×")+"cm":"尺寸—","抛重 "+(volumetric??"—")].join(" · ")};
}
// Same predicates used by the actual category and SKU renderers.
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

export const commonRuleEditable = (rule:CBTAttributeRule) =>
    rule.hierarchy !== "CHILD_DEPENDENT" && supportedTypes.has(rule.value_type ?? "") &&
    !deferredTags.some(tag => rule.tags?.[tag] &&
      !(rule.hierarchy === "CHILD_PK" && (tag === "allow_variations" || tag === "variation_attribute"))) &&
    (!enumOnly(rule) || choicesFor(rule).length > 0) &&
    (rule.value_type !== "number_unit" || unitsFor(rule).length > 0);
export function modelUsesOfficialEntry(rules:{attributes:readonly CBTAttributeRule[]}|null,hasVariants=false) {
  const rule=rules?.attributes.find(rule=>rule?.id==="MODEL");
  return !!rule&&(hasVariants&&rule.hierarchy==="CHILD_PK"?variantRuleEditable(rule):commonRuleEditable(rule));
}
export function parseWorkbenchView(value:unknown):WorkbenchView {
  return value==="list"||value==="editor"||value==="split"?value:"split";
}
export function effectiveWorkbenchView(preferred:WorkbenchView,detailAvailable:boolean):WorkbenchView {
  return detailAvailable?preferred:"list";
}

