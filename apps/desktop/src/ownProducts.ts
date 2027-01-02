import { authLifetime, getAccessToken, rejectSession } from "./auth";
import { readAPIError } from "./apiErrors";
import { apiBase, type CollectionImage, type CollectionVariant } from "./collections";
import type { ListingFields } from "./listingFields";
import { confirmLocalImage } from "./copyImageUpload";
import { validateCopyImageState, type CopyImageEdit, type CopyImageState } from "./copyImageModel";

export type OwnProductSummary = {
  product_number?:string;
  archived?:boolean;
  revision?:number;
  id: string;
  source_product_id: string | null;
  source_platform: string;
  source_site: string;
  title: string;
  price: string | null;
  currency: string | null;
  main_image_url: string | null;
  main_asset_id?:string|null;
  updated_at: string;
  created_at: string;
};
export type CollectedSourceMaterials = {
  description: string | null;
  bullet_points: string[];
  provenance: "promotion_snapshot" | "current_source";
};
export type OwnProduct = OwnProductSummary & {
  source_url: string;
  source_title: string;
  description: string;
  notes: string;
  category: string | null;
  bullet_points: string[];
  images: CollectionImage[];
  variants: CollectionVariant[];
  listing_fields: Partial<ListingFields>;
  revision: number;
  managed_copy_images?: boolean;
  collected_source_materials?: CollectedSourceMaterials;
  published_listing_source?: {
    store_id:string; store_name?:string; site_id:string; logistic_type:string; merchant_id:string; seller_id:string; listing_id:string;
    source_description?:string; source_category?:string; source_price?:string; source_currency?:string; source_stock?:number;
    source_images:string[]; synced_at:string|null; last_updated?:string; partial:boolean; missing:string[];
    official_reads?:number; enriched_at?:string|null; selected_up_only?:boolean;
  };
};
export class ProductRequestError extends Error {
  constructor(public readonly status: number, message: string, public readonly code?:string) {
    super(message);
  }
}
async function request<T>(path:string,signal:AbortSignal,method:"GET"|"POST"|"PUT"="GET",body?:unknown,readOnly=method==="GET"):Promise<T>{
  const fetchToken=async(force=false)=>{
    const token=await getAccessToken(force);
    signal.throwIfAborted();
    return fetch(apiBase+path,{
      method,signal,cache:"no-store",
      headers:{Authorization:"Bearer "+token,...(body===undefined?{}:{"Content-Type":"application/json"})},
      body:body===undefined?undefined:JSON.stringify(body),
    });
  };
  let res:Response;
  try {
    res=await fetchToken();
    if(res.status===401&&readOnly) {
      res=await fetchToken(true);
      if(res.status===401) {rejectSession();throw new Error("登录已失效，请重新登录");}
    }
    if(res.status===401&&!readOnly) {
      // A lost POST/PUT must be read back before the user retries.
      throw new ProductRequestError(401,"登录状态已刷新或写入结果未知，请重新读取后确认");
    }
  } catch (error) {
    if(error instanceof TypeError) throw new Error("无法连接 Go API，请检查网络");
    throw error;
  }
  if(res.status===202) throw new ProductRequestError(202,"服务器已接收更改，但读回未确认；请刷新列表核实");
  if(!res.ok) {
    const fallback=res.status===409?"数据已在另一窗口变化（409），请重新加载后操作"
      :res.status===404?"商品不存在或无法访问":"操作失败（HTTP "+res.status+"）";
    const details=await readAPIError(res,fallback);
    throw new ProductRequestError(res.status,details.message,details.code);
  }
  return await res.json() as T;
}
export const OWN_PRODUCT_PAGE_SIZE = 24;
export type OwnProductListFilters = {
  trash?:boolean;
  createdFrom?: string;
  createdTo?: string;
  sort?: "created_at_desc" | "created_at_asc";
};
export async function getOwnProductPage(q:string,offset:number,signal:AbortSignal,filters:OwnProductListFilters={}) {
  const query=new URLSearchParams({q:q.trim().slice(0,200),limit:String(OWN_PRODUCT_PAGE_SIZE+1),offset:String(offset),
    sort:filters.sort??"created_at_desc", include_total:"1"});
  if(filters.trash)query.set("view","trash");
  if(filters.createdFrom)query.set("created_from",filters.createdFrom);
  if(filters.createdTo)query.set("created_to",filters.createdTo);
  const data=await request<{items:OwnProductSummary[];total?:number}>("/api/v1/products?"+query,signal);
  if(filters.trash && data.items.some(x=>x.archived!==true))throw new Error("当前服务器不支持回收站，请统一升级后使用。");
  return {items:data.items.slice(0,OWN_PRODUCT_PAGE_SIZE),hasMore:data.items.length>OWN_PRODUCT_PAGE_SIZE,total:data.total};
}
export function setProductArchive(products:{id:string;expected_revision:number}[],archive:boolean,signal:AbortSignal) {
  return request<{changed:number}>("/api/v1/products/lifecycle",signal,"POST",{action:archive?"archive":"restore",products});
}
export function getOwnProduct(id:string,signal:AbortSignal) {
  return request<OwnProduct>("/api/v1/products/"+encodeURIComponent(id),signal);
}
export function updateOwnProduct(id:string,data:Pick<OwnProduct,"title"|"description"|"notes"|"revision"|"listing_fields">,signal:AbortSignal) {
  return request<{product:OwnProduct}>("/api/v1/products/"+encodeURIComponent(id),signal,"PUT",{
    title:data.title,description:data.description,notes:data.notes,
    listing_fields:data.listing_fields,expected_revision:data.revision,
  });
}
export function approveCollection(id:string,revision:number,signal:AbortSignal) {
  return request<{product:OwnProduct;result:"created"|"already_approved"}>(
    "/api/v1/collections/"+encodeURIComponent(id)+"/approve",signal,"POST",{expected_revision:revision});
}

export type ProductPublicationTarget = {
  store_id: string;
  store_name: string;
  site_id: string;
  listing_type_id?: string;
  state?: "not_submitted" | "site_failed" | "submitting" | "pending_verify" | "success" | "rejected";
  platform_http_status?: number;
  platform_error_code?: string;
};
export type ProductPublicationRecord = {
  batch_id?:string; generation?:number;
  request_id:string; store_id:string; store_name:string; site_id:string; logistic_type:string;
  parent_seller_id:string; site_seller_id:string; product_revision:number; state:string; guidance:string;
  scope_current:boolean; platform_http_status?:number; platform_error_code?:string;
  verification?:string; checks?:number; pending_ups?:string[]; single_site_failure?:boolean; skip_reason?:string; submitted_at:string; completed_at?:string; site_errors?:Record<string,string>; retry_version?:number;
};
type ProductPublicationResult = {
  request_id: string;
  site_id: string;
  platform_http_status?: number;
  platform_error_code?: string;
  state: NonNullable<ProductPublicationTarget["state"]>;
  site_results?:ProductPublicationResult[];
  skip_reason?:string;
  pending: string[];
  variants: { Key: string; TitleVerified: boolean; Listing: { SKU: string; ItemID: string } }[];
};
// Only expose allowlisted provider codes, never arbitrary response text.
const publicationReasons:Record<string,string>={
    "item.price.invalid":"价格无效，请核对净收益金额和币种",
    "item.price.below_minimum":"价格低于站点最低要求，请调整净收益",
    "item.attribute.product_identifier.invalid_format":"商品条码格式错误，请核对 GTIN 位数和校验位",
    "item.attribute.product_identifier.invalid":"商品条码无效，请核对该变体的 GTIN",
    "item.attribute.product_identifier.invalid_by_domain_catalog":"条码与类目不匹配，请核对 GTIN 和商品分类",
    "item.pictures.max":"图片数量超过类目上限，请减少图片",
    "item.title.empty":"标题为空，请填写标题",
    "item.title.length.invalid":"平台拒绝标题长度，请检查类目上限及店铺标题规则",
    "item.category_id.invalid":"类目无效，请重新选择目标站点类目",
    "invalid.title.gender":"标题与性别属性不一致，请核对标题和属性",
    "item.size_chart_resolution.domain_chart_mismatch":"尺码表与商品类目不匹配，请重新选择尺码表",
    "item.size_chart_resolution.invalid_input":"尺码表参数无效，请核对尺码表和变体尺码行",
    "body.required_fields":"平台确认缺少请求必填字段","body.invalid_fields":"平台确认请求字段无效",validation_error:"商品资料校验未通过",bad_request:"平台拒绝请求参数",invalid_token:"店铺授权无效",forbidden:"平台拒绝操作权限","user.quota_exceeded":"刊登额度已用完","item.max_limit_publish":"达到平台刊登数量上限"};
export function siteFailureReason(code:string){
  return (Object.hasOwn(publicationReasons,code)?publicationReasons[code]:"平台拒绝该变体，未提供可识别的原因")+" · "+code;
}
export function publicationRejectionReason(result: Pick<ProductPublicationResult,"state"|"platform_http_status"|"platform_error_code"> | ProductPublicationTarget, concise = false): string {
  const status=result.platform_http_status??0,code=result.platform_error_code??"";
  if(result.state==="success"||status<400||status>=500)return "";
  const labels=publicationReasons;
  if(concise)return Object.hasOwn(labels,code)?labels[code]+" · "+code:"平台拒绝请求，未返回可识别的具体原因（HTTP "+status+"）";
  return Object.prototype.hasOwnProperty.call(labels,code)?labels[code]+"（HTTP "+status+" · "+code+"）":"HTTP "+status+"（平台未提供可展示的具体原因）";
}
const publicationPath = (id: string) => "/api/v1/products/" + encodeURIComponent(id) + "/publication";
export type PictureTarget={id:string;store_id:string;store_name:string;site_id:string;pending:boolean;remaining?:number;product_revision?:number};
export function uploadPublicationPictures(id:string,revision:number,grant:string,signal:AbortSignal){
  return request<{ready:boolean;more?:boolean}>(publicationPath(id)+"/pictures",signal,"POST",{grant_id:grant,expected_revision:revision,confirm:"upload"});
}
export function getPublicationTargets(id: string, signal: AbortSignal) {
  return request<{ targets: ProductPublicationTarget[]; records?:ProductPublicationRecord[]; picture_targets?:PictureTarget[]|null;draft_issues?:string[]|null;copy_issues?:string[]|null;product_revision?:number }>(publicationPath(id), signal);
}
export type PublicationAffixes={prefix:string;suffix:string;prefix_on:boolean;suffix_on:boolean};
export type PublicationRules={
  revision:number;
  rules:Record<"title"|"en"|"pt"|"es",PublicationAffixes> & {replace:boolean;find:string;with:string;title_only:boolean};
};
export async function storePublicationRules(store:string, signal:AbortSignal, change?:PublicationRules){
  const result=await request<PublicationRules>("/api/v1/account/publication-rules?store_id="+encodeURIComponent(store),
    signal,change?"PUT":"GET",change);
  if(!Number.isSafeInteger(result?.revision)||result.revision<0||!result.rules?.title||!result.rules.en||!result.rules.es||!result.rules.pt||
      (change&&result.revision!==change.revision+1))throw new Error("无法确认店铺规则，请重新读取");
  return result;
}
type ChartValue={id?:string;name:string;struct?:{number:number;unit:string}};
type ChartAttribute={id:string;values:ChartValue[]};
export type SizeChart={id:string;names:Record<string,string>;type:string;measure_type:string;main_attribute_id:string;
  attributes:ChartAttribute[];rows:{id:string;sites?:string[];attributes:ChartAttribute[]}[]};
export type ChartCatalog={domain:string;creation_issue?:string;limit:number;created?:string;headers:ChartAttribute[];charts:SizeChart[];
  fields:{id:string;name:string;value_type:string;tags:string[];default_unit_id:string;values:ChartValue[]|null}[]};
export type ChartDraft={name:string;main:string;measure:string;rows:Record<string,string|string[]>[]};
export type ChartSelection={id:string;rows:Record<string,string>};
export function productCharts(id:string,signal:AbortSignal,input:{
  store_id:string;sites:string[];expected_revision:number;brand_override?:string;create?:ChartDraft;
}){
  return request<ChartCatalog>("/api/v1/products/"+encodeURIComponent(id)+"/size-charts",signal,"POST",input,!input.create);
}

export function retryPublicationSite(record:ProductPublicationRecord & {product_id:string}, signal:AbortSignal) {
  return request<ProductPublicationResult>(publicationPath(record.product_id),signal,"POST",{
    store_id:record.store_id, site_id:record.site_id, retry_request_id:record.request_id, retry_version:record.retry_version??0,
  });
}
export function confirmPublication(id: string, target: Pick<ProductPublicationTarget,"store_id"|"site_id">, signal: AbortSignal,
  confirmation?: { allow_partial?:boolean; site_ids?:string[]; chart?:ChartSelection; rules_revision:number; stock_override?:number; brand_override?:string; expected_revision: number; title_mode: import("./titleModePreference").SiteTitleMode }) {
  return request<ProductPublicationResult>(publicationPath(id), signal, "POST", {
    store_id: target.store_id, site_id: target.site_id, ...(confirmation ?? { verify: true }),
  });
}

const copyImagePath=(id:string)=>"/api/v1/products/"+encodeURIComponent(id)+"/copy-images";
export async function getCopyImageState(id:string,signal:AbortSignal):Promise<CopyImageState>{
  return validateCopyImageState(await request<unknown>(copyImagePath(id),signal));
}
export async function editCopyImages(id:string,edit:CopyImageEdit,signal:AbortSignal):Promise<CopyImageState>{
  return validateCopyImageState(await request<unknown>(copyImagePath(id),signal,"PUT",edit));
}
export async function uploadCopyImage(id:string,file:File,signal:AbortSignal){
  return confirmLocalImage(copyImagePath(id)+"/upload",file,signal,async(path,body,kind,signal)=>{
    const token=await getAccessToken();
    signal.throwIfAborted();
    return fetch(apiBase+path,{method:"POST",signal,cache:"no-store",
      headers:{Authorization:"Bearer "+token,"Content-Type":kind},body});
  });
}
export async function importCollectedImages(id:string,revision:number,manual:boolean,signal:AbortSignal):Promise<CopyImageState>{
  return validateCopyImageState(await request<unknown>("/api/v1/products/"+encodeURIComponent(id)+"/images/import",signal,"POST",{expected_revision:revision,confirm:true,manual}));
}

type MediaUsage={assets:number;bytes:number;refs:number;referenced_assets:number;referenced_bytes:number};
export async function getMediaUsage(signal:AbortSignal){
  const result=await request<MediaUsage>("/api/v1/products/media-assets/usage",signal);
  if(![result.assets,result.bytes,result.refs,result.referenced_assets,result.referenced_bytes].every(n=>Number.isSafeInteger(n)&&n>=0)
    ||result.referenced_assets>result.assets||result.referenced_bytes>result.bytes||result.refs<result.referenced_assets)
    throw new Error("图片用量无法核实");
  return result;
}

// Only immutable, owner-authorized derivatives live here. Signed originals and public URL caches stay separate.
type ThumbJob={value:Promise<string>;subscribers:number;controller:AbortController};
function newThumbScope(lifetime:AbortSignal){
  const scope={lifetime,cache:new Map<string,string>(),jobs:new Map<string,ThumbJob>(),memory:0,bytes:0,hits:0,
    lanes:[Promise.resolve(),Promise.resolve(),Promise.resolve()],next:0};
  lifetime.addEventListener("abort",()=>{
    scope.cache.clear();scope.jobs.clear();scope.memory=scope.bytes=scope.hits=0;
    if(thumbScope===scope){thumbScope=undefined;publishThumbnailUsage();}
  },{once:true});
  return scope;
}
let thumbScope:ReturnType<typeof newThumbScope>|undefined;
const usageListeners=new Set<()=>void>();
let thumbnailUsage={bytes:0,hits:0};
export function localThumbnailUsage(){return thumbnailUsage;}
export function subscribeThumbnailUsage(listener:()=>void){
  usageListeners.add(listener);
  return ()=>{usageListeners.delete(listener);};
}
function publishThumbnailUsage(){
  thumbnailUsage={bytes:thumbScope?.bytes??0,hits:thumbScope?.hits??0};
  for(const listener of usageListeners)listener();
}
export function discardAssetThumbnail(id:string,size:200|600,url:string){
  const key=size+"/"+id;
  if(thumbScope?.cache.get(key)===url){
    thumbScope.memory-=url.length*2;thumbScope.cache.delete(key);
  }
}
export async function getAssetThumbnail(id:string,size:200|600,signal:AbortSignal){
  const life=authLifetime();
  life.throwIfAborted();signal.throwIfAborted();
  if(thumbScope?.lifetime!==life)thumbScope=newThumbScope(life);
  const scope=thumbScope;
  const key=size+"/"+id;
  const cached=scope.cache.get(key);
  if(cached){
    scope.cache.delete(key);scope.cache.set(key,cached);scope.hits++;publishThumbnailUsage();
    return cached;
  }
  let job=scope.jobs.get(key);
  if(!job){
    if(scope.jobs.size>=96)throw new Error("图片队列已满");
    const controller=new AbortController();
    const lane=scope.next++%scope.lanes.length;
    const value=scope.lanes[lane].then(async()=>{
      const combined=AbortSignal.any([life,controller.signal,AbortSignal.timeout(8_000)]);
      combined.throwIfAborted();
      const result=await request<{data_url:string}>("/api/v1/products/media-assets/"+encodeURIComponent(id)+"/thumbnail?size="+size,combined,"POST",undefined,true);
      combined.throwIfAborted();
      const url=result.data_url;
      if(typeof url!=="string"||url.length>3*1024*1024||!/^data:image\/(?:png|jpeg);base64,[A-Za-z0-9+/]+={0,2}$/.test(url))
        throw new Error("缩略图响应无法核实");
      const payload=url.slice(url.indexOf(",")+1);
      scope.bytes+=atob(payload).length;publishThumbnailUsage();
      scope.cache.set(key,url);scope.memory+=url.length*2;
      while(scope.cache.size>128||scope.memory>16*1024*1024){
        const [first,data]=scope.cache.entries().next().value!;
        scope.cache.delete(first);scope.memory-=data.length*2;
      }
      return url;
    }).finally(()=>{if(scope.jobs.get(key)?.value===value)scope.jobs.delete(key);});
    scope.lanes[lane]=value.then(()=>{},()=>{});
    job={value,controller,subscribers:0};
    scope.jobs.set(key,job);
  }
  const shared=job;
  shared.subscribers++;
  const release=()=>{
    if(--shared.subscribers===0&&scope.jobs.get(key)===shared){
      scope.jobs.delete(key);shared.controller.abort();
    }
  };
  signal.addEventListener("abort",release,{once:true});
  try{
    const result=await shared.value;
    signal.throwIfAborted();life.throwIfAborted();
    return result;
  }finally{
    signal.removeEventListener("abort",release);
    if(!signal.aborted)release();
  }
}

export async function getAssetSignedRead(assetId:string,signal:AbortSignal){
  const result=await request<{url:string;expires_in_seconds:number}>("/api/v1/products/media-assets/"+encodeURIComponent(assetId)+"/signed-read",signal,"POST",undefined,true);
  const url=new URL(result.url);
  if(url.protocol!=="https:"||url.username||url.password||!Number.isFinite(result.expires_in_seconds)||result.expires_in_seconds<=0)
    throw new Error("图片预览地址无法核实");
  return result.url;
}

export function publicationHistory(query:string,state:string,offset:number,signal:AbortSignal) {
  const params = new URLSearchParams({q:query,state,offset:String(offset)});
  return request<{records:(ProductPublicationRecord & {product_id:string;product_title:string;product_number?:string;main_image_url?:string})[];more:boolean}>(
    "/api/v1/products/publication-records?"+params,signal);
}

export type PublicationJob={
  batch_id:string; product_id:string; store_id:string; requested_site_ids?:string[]; title:string; store_name:string; site_id:string;
  state:string; reason:string; generation:number; revision:number; retry:number|null; created_at:string; done:boolean;
};
const batchPath="/api/v1/products/publication-batches";
export function publicationJobs(offset:number,signal:AbortSignal){
  return request<{jobs:PublicationJob[]}>(batchPath+"?offset="+offset,signal);
}
export type PublicationBatchReceipt={batch_id:string;status:"registered"|"sealed"|"not_registered";jobs:PublicationJob[];store_id?:string;admitted_product_ids:string[]};
const batchUUID=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export function validPublicationBatchReceipt(receipt:PublicationBatchReceipt,id:string):boolean {
  if(!receipt||!batchUUID.test(id)||receipt.batch_id!==id||!["registered","sealed","not_registered"].includes(receipt.status)||!Array.isArray(receipt.jobs)||
     !Array.isArray(receipt.admitted_product_ids)||new Set(receipt.admitted_product_ids).size!==receipt.admitted_product_ids.length||
     receipt.admitted_product_ids.some(p=>typeof p!=="string"||!p))return false;
  if(receipt.status!=="registered")return receipt.jobs.length===0&&receipt.admitted_product_ids.length===0;
  if(typeof receipt.store_id!=="string"||!receipt.store_id||!receipt.jobs.length||!receipt.admitted_product_ids.length||
    receipt.jobs.some(j=>!j||j.batch_id!==id||j.store_id!==receipt.store_id||!receipt.admitted_product_ids.includes(j.product_id)||typeof j.site_id!=="string"||!j.site_id))return false;
  return receipt.admitted_product_ids.every(p=>{
    const rows=receipt.jobs.filter(j=>j.product_id===p);
    const actual=new Set(rows.map(j=>j.site_id));
    if(!rows.length||actual.size!==rows.length)return false;
    // Each projected row repeats the original persisted set, so a response
    // missing any admitted site, or disagreeing about the set, is not proof.
    return rows.every(j=>Array.isArray(j.requested_site_ids)&&j.requested_site_ids.length===actual.size&&
      new Set(j.requested_site_ids).size===actual.size&&j.requested_site_ids.every(site=>actual.has(site)));
  });
}
export async function publicationBatchReceipt(id:string,signal:AbortSignal,seal=false){
  if(!batchUUID.test(id))throw Error("原批次号无法核实");
  id=id.toLowerCase();
  const receipt=await request<PublicationBatchReceipt>(batchPath+"/receipt?batch_id="+encodeURIComponent(id),signal,seal?"POST":"GET",seal?{}:undefined);
  if(!validPublicationBatchReceipt(receipt,id))throw Error("原批次响应或登记范围无法核实");
  return receipt;
}
export async function queuePublication(input:{batch_id:string;settings?:object;items?:object[];retry?:object[]},signal:AbortSignal){
  const result=await request<{batch_id:string;all_skipped?:boolean;all_busy?:boolean;busy?:number}>(batchPath,signal,"POST",input);
  if(result.batch_id!==input.batch_id||
    (result.all_skipped!==undefined&&typeof result.all_skipped!=="boolean")||
    (result.all_busy!==undefined&&typeof result.all_busy!=="boolean")||
    (result.busy!==undefined&&(!Number.isSafeInteger(result.busy)||result.busy<0))||
    (result.all_busy&&(!result.busy||result.all_skipped)))throw Error("请核实刊登批次");
  return result;
}
