import { isMoney } from "./listingFields.ts";
// Pure view-model helpers. No change to the saved listing_fields JSON contract.
type GalleryImage = { url: string; type: "main" | "additional" };

function withFirstAsMain(images: GalleryImage[]): GalleryImage[] {
  return images.map((image, index) => ({
    ...image, type: (index === 0 ? "main" : "additional") as "main" | "additional",
  }));
}

export function moveGalleryImage(images: GalleryImage[], from: number, to: number): GalleryImage[] {
  if (!Number.isInteger(from) || !Number.isInteger(to) || from < 0 || to < 0 || from >= images.length || to >= images.length || from === to) return images;
  const next = images.slice();
  const [chosen] = next.splice(from, 1);
  next.splice(to, 0, chosen);
  return withFirstAsMain(next);
}

// Only exact URL duplicates, ignoring surrounding whitespace. Different color
// photos and different URLs are intentionally never treated as duplicates.
export function removeDuplicateGalleryLinks(images: GalleryImage[]): GalleryImage[] {
  const seen = new Set<string>();
  return withFirstAsMain(images.filter(image => {
    const key = image.url.trim();
    if (!key) return true;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  }));
}

export function toggleVariantImage(urls: string[], url: string, checked: boolean): string[] {
  if (checked) return urls.includes(url) ? urls : [...urls, url];
  return urls.filter(item => item !== url);
}

export function renameVariantAttribute(
  attributes: Record<string, string>, oldKey: string, newKey: string,
): Record<string, string> {
  // A duplicate destination must not silently replace a different attribute.
  if (newKey !== oldKey && Object.prototype.hasOwnProperty.call(attributes, newKey)) return attributes;
  return Object.fromEntries(Object.entries(attributes).map(([key, value]) =>
    key === oldKey ? [newKey, value] : [key, value]));
}

export function planSecondaryImageReuse(source: readonly string[], target: readonly string[]): { urls: string[]; error?: string; changed: boolean } {
  const valid = (url: string | undefined) => Boolean(url && /^https:\/\/[^\s]+$/i.test(url) && url.length <= 2000);
  const unchanged = (error: string) => ({ urls: [...target], error, changed: false });
  if (!valid(target[0])) return unchanged("目标变体尚未设置有效主图");
  if (!valid(source[0]) || source.length < 2 || source.slice(1).some(url => !valid(url))) return unchanged("来源变体没有有效副图");
  const seen = new Set([target[0], source[0]]);
  const urls = [target[0]];
  for (const url of source.slice(1)) {
    if (seen.has(url)) continue;
    seen.add(url);
    urls.push(url);
  }
  if (urls.length === 1) return unchanged("没有可复用的不同副图");
  if (urls.length > 30) return unchanged("超过变体 30 张图片上限");
  return { urls, changed: urls.length !== target.length || urls.some((url, i) => url !== target[i]) };
}

// Draft-only gallery mutations. Do not touch SKU URLs or source snapshots.
export function removeGalleryImage(images:GalleryImage[],index:number):GalleryImage[] {
  return Number.isInteger(index)&&index>=0&&index<images.length?withFirstAsMain(images.filter((_,i)=>i!==index)):images;
}
export function galleryLinkError(images:GalleryImage[],raw:string,index:number|null):string {
  const url=raw.trim();
  if(!/^https:\/\/[^\s]+$/i.test(url)||url.length>2000)return "请输入有效 HTTPS 图片链接";
  try {
    const parsed=new URL(url);
    if(parsed.protocol!=="https:"||!parsed.hostname||parsed.username||parsed.password)return "请输入有效 HTTPS 图片链接";
  }catch{return "请输入有效 HTTPS 图片链接";}
  if(index===null&&images.length>=60)return "图片不能超过 60 张";
  if(index!==null&&(!Number.isInteger(index)||index<0||index>=images.length))return "图片已变化，请重新选择";
  if(images.some((image,i)=>i!==index&&image.url.trim()===url))return "该图片链接已存在";
  return "";
}
export function applyGalleryLink(images:GalleryImage[],raw:string,index:number|null):GalleryImage[] {
  if(galleryLinkError(images,raw,index))return images;
  const url=raw.trim();
  if(index===null)return withFirstAsMain([...images,{url,type:"additional"}]);
  if(images[index].url===url)return images;
  return withFirstAsMain(images.map((image,i)=>i===index?{...image,url}:image));
}

/** URL plus occurrence preserves identity through reorder without colliding
 * with legacy duplicate/empty links. No stored ID or schema change. */
export function galleryTileKeys(images:readonly GalleryImage[]):string[] {
  const counts=new Map<string,number>();
  return images.map(({url})=>{
    const n=counts.get(url)??0;counts.set(url,n+1);
    return JSON.stringify([url,n]);
  });
}
export function galleryEdgeSpeed(y:number,top:number,bottom:number):number {
  if(![y,top,bottom].every(Number.isFinite)||bottom<=top||y<top||y>bottom)return 0;
  const edge=Math.min(48,(bottom-top)/2);
  const t=y<top+edge?-(top+edge-y)/edge:y>bottom-edge?(y-bottom+edge)/edge:0;
  return t*720; // CSS pixels/second; time-based, not refresh-rate based
}

/** Batch changes are pure draft edits. Only a net override switches pricing to manual. Preserve row identity and images. */
export type VariantBatchKind = "sku" | "stock" | "cost" | "net";
export type VariantSkuMode = "prefix" | "suffix" | "sequence";
export function planVariantBatch<T extends {seller_sku:string;available_quantity?:number|null;purchase_cost_cny?:string;target_net_proceeds_usd?:string;pricing?:{mode:string}}>(
  rows:readonly T[], targets:readonly number[], kind:VariantBatchKind, raw:string, mode:VariantSkuMode="prefix"
):{error:string;changes:{index:number;before:string;after:string}[];next:T[]} {
  const fail=(error:string)=>({error,changes:[],next:rows.slice()});
  if(!targets.length)return fail("请选择需要修改的 SKU");
  const indices=[...new Set(targets)].sort((a,b)=>a-b);
  if(indices.some(i=>!Number.isInteger(i)||i<0||i>=rows.length))return fail("SKU 列表已变化，请重新选择");
  if((kind==="cost"||kind==="net")&&(!raw||!isMoney(raw)))return fail("请输入非负金额，最多四位小数");
  if(kind==="stock"&&(!/^\d+$/.test(raw)||!Number.isSafeInteger(Number(raw))||Number(raw)>2147483647))return fail("库存请输入非负整数");
  if(kind==="sku"&&(!raw.trim()||/[\u0000-\u001f\u007f]/u.test(raw)))return fail("请输入有效的编码内容");
  const next=rows.slice(),changes:{index:number;before:string;after:string}[]=[];
  for(const [position,index] of indices.entries()){
    const row=rows[index];
    if(kind==="cost"||kind==="net"){
      const cost=kind==="cost", old=cost?row.purchase_cost_cny:row.target_net_proceeds_usd;
      if(old!==raw||(!cost&&row.pricing?.mode!=="manual")){
        next[index]=cost?{...row,purchase_cost_cny:raw}:{...row,target_net_proceeds_usd:raw,pricing:{mode:"manual"}};
        changes.push({index,before:old||(cost?"继承商品成本":"自动"),after:raw+(cost?"":"（手动）")});
      }
    }else if(kind==="stock"){
      const n=Number(raw);
      if(row.available_quantity!==n){next[index]={...row,available_quantity:n};changes.push({index,before:String(row.available_quantity??"未填写"),after:String(n)});}
    }else{
      const old=row.seller_sku??"";
      if(mode!=="sequence"&&!old.trim())return fail("空编码请使用顺序生成或单独填写");
      const sku=mode==="prefix"?raw+old:mode==="suffix"?old+raw:raw+String(position+1);
      if(!sku.trim()||Array.from(sku).length>120)return fail("SKU 编码最多 120 字符");
      if(sku!==old){next[index]={...row,seller_sku:sku};changes.push({index,before:old||"未填写",after:sku});}
    }
  }
  if(kind==="sku"&&changes.length){
    const changedIndices=new Set(changes.map(change=>change.index));
    const unchangedSkus=new Set<string>();
    for(let i=0;i<next.length;i++){
      if(changedIndices.has(i))continue;
      const sku=next[i].seller_sku.trim();
      if(sku)unchangedSkus.add(sku);
    }
    const generatedSkus=mode==="sequence"?null:new Set<string>();
    for(const change of changes){
      const sku=change.after.trim();
      if(unchangedSkus.has(sku))return fail("生成的 SKU 编码重复，请调整后重试");
      if(generatedSkus){
        if(generatedSkus.has(sku))return fail("生成的 SKU 编码重复，请调整后重试");
        generatedSkus.add(sku);
      }
    }
  }
  return {error:"",changes,next};
}
