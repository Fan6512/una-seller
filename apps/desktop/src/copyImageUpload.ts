import type {CopyImageEdit, CopyImageState} from "./copyImageModel";

const uuid=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const maxBytes=16*1024*1024;
export type ConfirmedImage={asset_id:string;reused:boolean};
export type ImageUploadRequest=(path:string,body:BodyInit,kind:string,signal:AbortSignal)=>Promise<Response>;

export async function confirmLocalImage(path:string,file:File,signal:AbortSignal,request:ImageUploadRequest):Promise<ConfirmedImage>{
  if(file.size<1||file.size>maxBytes||!["image/jpeg","image/png"].includes(file.type))
    throw new Error("请选择 16 MiB 以内的 JPEG 或 PNG 图片");
  const digest=new Uint8Array(await crypto.subtle.digest("SHA-256",await file.arrayBuffer()));
  signal.throwIfAborted();
  const hash=Array.from(digest,b=>b.toString(16).padStart(2,"0")).join("");
  const dispatch=async(path:string,body:BodyInit,kind:string)=>{
    try{return await request(path,body,kind,signal);}
    catch{throw new Error("原图确认结果待核实，请重新选择同一文件；不会自动重传");}
  };
  const found=await dispatch(path,JSON.stringify({sha256:hash}),"application/json");
  let response=found,reused=true;
  if(found.status===404){
    const error=await found.json().catch(()=>null);
    if(error?.error!=="media asset not found")throw new Error("商品或图片权限已变化，请重新读取");
    signal.throwIfAborted();
    response=await dispatch(path+"?sha256="+hash,file,file.type);reused=false;
  }
  if(response.status!==(reused?200:201)){
    if(response.status===429)throw new Error("图片服务繁忙，请稍后重新选择文件");
    throw new Error("原图确认未完成，请重新选择同一文件核实；不会自动重传");
  }
  const result=await response.json();
  if(typeof result?.asset_id!=="string"||!uuid.test(result.asset_id))
    throw new Error("原图确认结果待核实，请重新选择同一文件");
  signal.throwIfAborted();
  return {asset_id:result.asset_id,reused};
}

// Only a result from confirmed original upload can be sent to the existing
// revision-protected image editor. The server still checks owner and asset.
export function appendConfirmedImage(state:CopyImageState,group:string,confirmed:ConfirmedImage):CopyImageEdit|null{
  if(!uuid.test(confirmed.asset_id))throw new Error("图片资产未确认");
  const slots=state.slots.filter(s=>s.variant_key===group).sort((a,b)=>a.position-b.position);
  if(slots.some(s=>s.asset_id?.toLowerCase()===confirmed.asset_id))return null;
  if(slots.length>=(group?30:60))throw new Error("图片数量达到上限");
  return {expected_revision:state.revision,action:"set_group",variant_key:group,
    slots:[...slots.map(s=>({position:s.position})),{asset_id:confirmed.asset_id}]};
}
