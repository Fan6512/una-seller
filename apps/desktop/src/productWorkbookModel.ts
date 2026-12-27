import type { OwnProduct } from "./ownProducts";
import type { ListingVariant } from "./listingFields";
import { isMoney, isPlainListingText, listingTextCount } from "./listingFields";

export const limits = { products: 24, sku: 100, rows: 800, file: 3 << 20, part: 4 << 20, expanded: 8 << 20, changes: 1000 };
export type Mode = "products" | "sku";
export type Sheet = { name: string; rows: string[][] };
export type Change = { product: string; variant: string; field: string; before: string; after: string };
type Field = { name: string; kind: "text"|"short"|"desc"|"weight"|"cm"|"money"|"quantity"|"label"|"sku"|"spec"; attr?:string; read: (p:OwnProduct, v?:ListingVariant)=>string };
const common: Field[] = [
  {name:"产品编号",kind:"label",read:p=>((p as OwnProduct & {product_number?:string}).product_number ?? "")},
  {name:"商品名称（参考）",kind:"label",read:p=>p.title},
];
const productFields: Field[] = [...common,
  ...(["en","es","pt"] as const).map(lang=>({name:"标题 "+lang,kind:lang==="en"?"text" as const:"short" as const,read:(p:OwnProduct)=>p.listing_fields.titles?.[lang]??""})),
  ...(["en","es","pt"] as const).map(lang=>({name:"描述 "+lang,kind:"desc" as const,read:(p:OwnProduct)=>p.listing_fields.descriptions?.[lang]??""})),
  ...(["weight_g","length_cm","width_cm","height_cm"] as const).map((k,i)=>({name:["重量(g)","长(cm)","宽(cm)","高(cm)"][i],kind:i===0?"weight" as const:"cm" as const,read:(p:OwnProduct)=>p.listing_fields[k]??""})),
];
const skuFields: Field[] = [...common,
  {name:"规格（参考）",kind:"label",read:(_,v)=>Object.entries(v!.attributes??{}).map(([k,x])=>k+": "+x).join(" / ")},
  {name:"卖家 SKU",kind:"sku",read:(_,v)=>v!.seller_sku??""},
  {name:"售价",kind:"money",read:(_,v)=>v!.price??""},
  {name:"币种（参考）",kind:"label",read:(_,v)=>v!.currency??""},
  {name:"采购成本(CNY)",kind:"money",read:(_,v)=>v!.purchase_cost_cny??""},
  {name:"库存",kind:"quantity",read:(_,v)=>v!.available_quantity==null?"":String(v!.available_quantity)},
];
const identity=["UNA 工作簿 v1 · 账号标记","产品 UUID","SKU ID","草稿版本"];
export const hiddenColumns=identity.length;
const uuid=/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;
const variantId=/^[0-9a-f]{32}$/;
const invalid=(message:string):never=>{throw Error(message);};
export async function ownerMarker(owner:string) {
  if (!uuid.test(owner)) invalid("当前账号身份未确认。");
  return Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256",new TextEncoder().encode("una-product-workbook-v1:"+owner))),x=>x.toString(16).padStart(2,"0")).join("");
}
function specs(products:readonly OwnProduct[]):Field[] {
  const names=new Set<string>();
  for(const p of products)for(const v of p.listing_fields.variants??[])for(const k of Object.keys(v.attributes??{})){
    if(!k.trim()||Array.from(k).length>80||/[\p{Cc}\p{Surrogate}]/u.test(k))invalid("SKU 规格名无效。");
    names.add(k);if(names.size>12)invalid("选中商品的规格项超过 12 种，请按商品类别分批导出。");
  }
  return [...names].sort().map(attr=>({name:"规格："+attr,attr,kind:"spec",read:(_,v)=>v&&Object.hasOwn(v.attributes,attr)?v.attributes[attr]:""}));
}
const fieldsFor=(name:string,extra:Field[])=>name==="商品"?productFields:[...skuFields,...extra];
export function makeSheets(scope:string, products:readonly OwnProduct[], mode:Mode):Sheet[] {
  if (!/^[a-f0-9]{64}$/.test(scope)||!products.length||products.length>limits.products) invalid("请选择 1–24 件当前账号的商品。");
  const ids=new Set<string>(),extra=specs(products);
  const sheets=(mode==="sku"?["SKU"]:["商品","SKU"]).map(name=>({name,rows:[[...identity,...fieldsFor(name,extra).map(f=>f.name)]]}));
  let chars=0;
  for(const p of products){
    if(!uuid.test(p.id)||ids.has(p.id)||!Number.isSafeInteger(p.revision)||p.revision<1)invalid("商品身份或版本不完整，请刷新产品箱。");
    ids.add(p.id);
    if((p as OwnProduct & {archived?:boolean}).archived)invalid("选定商品已归档，请重新选择。");
    const variants=p.listing_fields.variants;
    if(!variants&&p.variants.length) invalid("含尚未保存稳定标识的旧 SKU，请先在产品箱核实并保存。");
    if((variants?.length??0)>limits.sku)invalid("单个商品超过 100 个 SKU。");
    const skuIds=new Set<string>();
    for(const v of variants??[]){
      if(!variantId.test(v.variant_id??"")||skuIds.has(v.variant_id!))invalid("SKU 无稳定编号或编号重复，请先在产品箱核实。");
      skuIds.add(v.variant_id!);
    }
    for(const s of sheets)for(const v of s.name==="商品"?[undefined]:(variants??[])){
      const row=[scope,p.id,v?.variant_id??"",String(p.revision),...fieldsFor(s.name,extra).map(f=>f.read(p,v))];
      for(const x of row){
        if(typeof x!=="string"||x.length>32767||/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\uFFFE\uFFFF\p{Surrogate}]/u.test(x))invalid("商品包含工作簿不支持的文本。");
        chars+=x.length;
      }
      if(chars>1_000_000 || s.rows.length>limits.rows)invalid("选定内容太大，请分批导出。");
      s.rows.push(row);
    }
  }
  if(mode==="sku"&&sheets[0].rows.length===1)invalid("选定商品没有可导出的 SKU。");
  return sheets;
}
function valid(kind:Field["kind"],value:string){
  if(kind==="money")return isMoney(value);
  if(kind==="quantity")return /^(0|[1-9]\d{0,9})$/.test(value)&&Number(value)<=2147483647;
  if(kind==="weight")return /^\d{1,7}$/.test(value)&&BigInt(value)>0n&&BigInt(value)<=1000000n;
  if(kind==="cm"){
    if(!/^\d{1,5}(?:\.\d{1,16})?$/.test(value))return false;
    const [integer,fraction=""]=value.split(".");
    return /[1-9]/.test(value)&&(BigInt(integer)<10000n||(BigInt(integer)===10000n&&!/[1-9]/.test(fraction)));
  }
  return listingTextCount(value)<=(kind==="desc"?20000:kind==="short"?60:kind==="sku"?120:kind==="spec"?200:500)
    &&(kind!=="desc"||isPlainListingText(value));
}
// The supplied baseline must be re-read from the existing owner-scoped product endpoint,
// for the user's selected IDs only. No workbook-provided ID is ever used to dispatch a read.
export function compareSheets(scope:string,products:readonly OwnProduct[],incoming:Sheet[]):Change[] {
  const names=incoming.map(s=>s.name).sort().join("|");
  if(names!=="SKU"&&names!==["SKU","商品"].sort().join("|"))invalid("不是支持的产品库工作簿。");
  const current=makeSheets(scope,products,names==="SKU"?"sku":"products");
  const out:Change[]=[],extra=specs(products);
  const byId=new Map(products.map(p=>[p.id,p]));
  const updated=new Map<string,Map<string,Record<string,string>>>();
  let rows=0;
  for(const sheet of incoming){
    const [header,...baseline]=current.find(s=>s.name===sheet.name)!.rows;
    const cols=sheet.rows[0]??[],all=fieldsFor(sheet.name,extra);
    const fixed=hiddenColumns+(sheet.name==="SKU"?skuFields:productFields).length;
    if(cols.length<fixed||cols.length>header.length||new Set(cols).size!==cols.length||
      cols.some((v,i)=>i<fixed?v!==header[i]:!header.slice(fixed).includes(v)))invalid("表头或工作簿版本不匹配。");
    const known=new Map(baseline.map(r=>[r[1]+":"+r[2],r]));
    const seen=new Set<string>();
    for(const [i,row] of sheet.rows.slice(1).entries()){
      if(!row.length)continue; // an empty spreadsheet row is not a deletion
      const label=sheet.name+" 第 "+(i+2)+" 行：";
      if(row.length>cols.length||++rows>limits.rows+limits.products)invalid(label+"行或列超过限制。");
      const [owner,pid,vid,revision]=row,key=pid+":"+(vid??"");
      if(owner!==scope)invalid(label+"账号不匹配。");
      if(seen.has(key))invalid(label+"重复的商品或 SKU 编号。");
      seen.add(key);
      const actual=known.get(key);
      if(!actual)throw Error(label+"商品或 SKU 不在当前选定范围。");
      if(revision!==actual[3])invalid(label+"商品版本已变化，请重新导出。");
      for(let j=hiddenColumns;j<cols.length;j++){
        const canonical=header.indexOf(cols[j]),f=all[canonical-hiddenColumns],before=actual[canonical],v=row[j]??"";
        if(v===before||!v.trim())continue;
        if(f.kind==="label")invalid(label+f.name+" 为只读参考列。");
        if(!valid(f.kind,v))invalid(label+f.name+" 格式或范围不正确。");
        if(f.name==="售价"&&!actual[header.indexOf("币种（参考）")])invalid(label+"缺少已经核实的售价币种。");
        if(f.attr){
          const variant=byId.get(pid)?.listing_fields.variants?.find(x=>x.variant_id===vid);
          if(!variant||!Object.hasOwn(variant.attributes,f.attr))throw Error(label+"不能新增当前 SKU 不存在的规格。");
          const productChanges=updated.get(pid)??new Map<string,Record<string,string>>();
          const attrs=productChanges.get(vid)??{...variant.attributes};
          attrs[f.attr]=v;productChanges.set(vid,attrs);updated.set(pid,productChanges);
        }
        if(out.length>=limits.changes)invalid("差异超过 1000 项，请分批比较。");
        out.push({product:pid,variant:vid??"",field:f.name,before,after:v});
      }
    }
  }
  for(const [pid,edits] of updated){
    const combos=new Map<string,boolean>();
    for(const v of byId.get(pid)!.listing_fields.variants??[]){
      const changed=edits.has(v.variant_id!),attrs=edits.get(v.variant_id!)??v.attributes;
      const key=JSON.stringify(Object.keys(attrs).sort().map(k=>[k,attrs[k].trim().normalize("NFC")]));
      if(combos.has(key)&&(changed||combos.get(key)))invalid("规格修改后与同商品的另一个 SKU 重复。");
      combos.set(key,changed);
    }
  }
  if(!rows)invalid("没有可核对的商品或 SKU 行。");
  return out;
}
