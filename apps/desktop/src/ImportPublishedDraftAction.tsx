import { useRef, useState } from "react";
import { authLifetime } from "./auth";
import { storeRequest, StoreRequestError } from "./stores";
import { Button } from "./ui";

type Props={store:string;site:string;logistic:string;item:string;disabled?:boolean;onOpenProduct:(id:string)=>void};
type Result={product_id:string;created:boolean};
const errors:Record<string,string>={
  product_archived:"原商品已移入回收站。请从产品库的回收站恢复，不要重新导入。",
  store_operations_paused:"店铺已停用，请启用后再导入。",
  listing_import_not_found:"未在当前授权店铺与站点找到此商品。",
  listing_import_identity:"来源商品身份无法确认，请先核实已刊登资料。",
  listing_import_unverified:"来源店铺或站点授权尚未核实。",
  listing_import_unavailable:"暂时无法确认导入结果。可按同一商品重试查找原草稿，不会重复导入。",
};
export default function ImportPublishedDraftAction({store,site,logistic,item,disabled,onOpenProduct}:Props){
  const [busy,setBusy]=useState(false);
  const active=useRef(false);
  const [result,setResult]=useState<Result|null>(null);
  const [error,setError]=useState("");
  async function submit(){
    if(active.current||disabled)return;
    active.current=true;setBusy(true);setError("");
    const lifetime=authLifetime();
    try{
      const value=await storeRequest<Result>("/api/v1/stores/"+encodeURIComponent(store)+"/published-listings/"+encodeURIComponent(item)+"/import-draft",
        "POST",AbortSignal.any([lifetime,AbortSignal.timeout(18000)]),false,JSON.stringify({site_id:site,logistic_type:logistic}),
        (code)=>errors[code]??errors.listing_import_unavailable);
      lifetime.throwIfAborted();
      if(typeof value.product_id!=="string"||!value.product_id)throw new Error("未能取得产品库草稿编号，请按原商品重新查找。");
      setResult(value);
    }catch(e){
      if(!lifetime.aborted)setError((e instanceof StoreRequestError && e.status===401) ? e.message : (e instanceof StoreRequestError && e.code && errors[e.code]) ? errors[e.code] : errors.listing_import_unavailable);
    }finally{active.current=false;setBusy(false)}
  }
  return <div>
    {result ? <><Button size="compact" disabled={disabled} onClick={()=>onOpenProduct(result.product_id)}>查看草稿</Button>
      <span role="status">{result.created?"已导入产品库":"已存在草稿，未覆盖人工修改"}</span></>
      : <Button size="compact" disabled={disabled||busy} onClick={()=>void submit()}>{busy?"读取并导入中…":"导入产品库"}</Button>}
    {error&&<p role="alert">{error}</p>}
  </div>
}
