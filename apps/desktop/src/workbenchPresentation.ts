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
export function modelUsesOfficialEntry(rules:{attributes:readonly {id:string}[];technical_requirements?:readonly string[]}|null) {
  return !!rules&&(rules.attributes.some(rule=>rule?.id==="MODEL")||rules.technical_requirements?.includes("MODEL")===true);
}
