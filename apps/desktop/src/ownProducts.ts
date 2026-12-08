import { getAccessToken, rejectSession } from "./auth";
import { readAPIError } from "./apiErrors";
import { apiBase, type CollectionImage, type CollectionVariant } from "./collections";
import type { ListingFields } from "./listingFields";
import { validateCopyImageState, type CopyImageEdit, type CopyImageState } from "./copyImageModel";

export type OwnProductSummary = {
  id: string;
  source_product_id: string | null;
  source_platform: string;
  source_site: string;
  title: string;
  price: string | null;
  currency: string | null;
  main_image_url: string | null;
  updated_at: string;
  created_at: string;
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
};
export class ProductRequestError extends Error {
  constructor(public readonly status: number, message: string) {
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
    throw new ProductRequestError(res.status,details.message);
  }
  return await res.json() as T;
}
export const OWN_PRODUCT_PAGE_SIZE = 24;
export type OwnProductListFilters = {
  createdFrom?: string;
  createdTo?: string;
  sort?: "created_at_desc" | "created_at_asc";
};
export async function getOwnProductPage(q:string,offset:number,signal:AbortSignal,filters:OwnProductListFilters={}) {
  const query=new URLSearchParams({q:q.trim().slice(0,200),limit:String(OWN_PRODUCT_PAGE_SIZE+1),offset:String(offset),
    sort:filters.sort??"created_at_desc"});
  if(filters.createdFrom)query.set("created_from",filters.createdFrom);
  if(filters.createdTo)query.set("created_to",filters.createdTo);
  const data=await request<{items:OwnProductSummary[]}>("/api/v1/products?"+query,signal);
  return {items:data.items.slice(0,OWN_PRODUCT_PAGE_SIZE),hasMore:data.items.length>OWN_PRODUCT_PAGE_SIZE};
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
  state?: "submitting" | "pending_verify" | "success";
};
type ProductPublicationResult = {
  request_id: string;
  state: NonNullable<ProductPublicationTarget["state"]>;
  pending: string[];
  variants: { Key: string; TitleVerified: boolean; Listing: { SKU: string; ItemID: string } }[];
};
const publicationPath = (id: string) => "/api/v1/products/" + encodeURIComponent(id) + "/publication";
export function getPublicationTargets(id: string, signal: AbortSignal) {
  return request<{ targets: ProductPublicationTarget[] }>(publicationPath(id), signal);
}
export function confirmPublication(id: string, target: ProductPublicationTarget, signal: AbortSignal,
  confirmation?: { expected_revision: number; title_mode: import("./titleModePreference").SiteTitleMode }) {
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
export async function getAssetSignedRead(assetId:string,signal:AbortSignal){
  const result=await request<{url:string;expires_in_seconds:number}>("/api/v1/products/media-assets/"+encodeURIComponent(assetId)+"/signed-read",signal,"POST",undefined,true);
  const url=new URL(result.url);
  if(url.protocol!=="https:"||url.username||url.password||!Number.isFinite(result.expires_in_seconds)||result.expires_in_seconds<=0)
    throw new Error("图片预览地址无法核实");
  return result.url;
}
