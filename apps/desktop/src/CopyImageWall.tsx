import {useEffect,useMemo,useRef,useState} from "react";
import type {OwnProduct} from "./ownProducts";
import {getAssetSignedRead,getCopyImageState} from "./ownProducts";
import {authLifetime} from "./auth";
import type {CollectionImage} from "./collections";
import ListingGalleryWall from "./ListingGalleryWall";
import {imageGroup,imageGroupEdit,imageReasonLabel,type CopyImageState,type CopyImageEdit,type CopyImageSlot} from "./copyImageModel";

function AssetPicture({slot,label,large,epoch}:{slot:CopyImageSlot;label:string;large:boolean;epoch:number}){
  const ref=useRef<HTMLSpanElement>(null);
  const [url,setURL]=useState("");
  const [failed,setFailed]=useState(false);
  useEffect(()=>{
    setURL("");setFailed(false);
    if(slot.state!=="ready"||!slot.asset_id)return;
    const c=new AbortController();
    const lifetime=authLifetime();
    let started=false;
    let observer:IntersectionObserver|undefined;
    const load=()=>{
      if(started||c.signal.aborted)return;
      started=true;observer?.disconnect();
      void getAssetSignedRead(slot.asset_id!,AbortSignal.any([c.signal,lifetime,AbortSignal.timeout(8_000)]))
        .then(next=>{if(!c.signal.aborted&&!lifetime.aborted)setURL(next);})
        .catch(()=>{if(!c.signal.aborted&&!lifetime.aborted)setFailed(true);});
    };
    if(large||typeof IntersectionObserver==="undefined")load();
    else if(ref.current){observer=new IntersectionObserver(entries=>{if(entries.some(entry=>entry.isIntersecting))load();});observer.observe(ref.current);}
    return()=>{c.abort();observer?.disconnect();};
  },[slot.asset_id,slot.state,large,epoch]);
  if(slot.state==="ready"&&url&&!failed)return <img src={url} alt={label} draggable={false} referrerPolicy="no-referrer" onError={()=>setFailed(true)}/>;
  return <span ref={ref} className="image-fallback">{slot.state==="ready"?(failed?"预览失败":"读取图片…"):
    slot.state==="pending"?"待处理":slot.error_code==="source_missing"?"来源缺失":"下载失败"}</span>;
}

export default function CopyImageWall({product,active,disabled,busy,onEdit}:{
  product:OwnProduct;active:boolean;disabled:boolean;busy:boolean;onEdit:(edit:CopyImageEdit)=>Promise<CopyImageState>;
}){
  const [state,setState]=useState<CopyImageState|null>(null);
  const [error,setError]=useState("");
  const [group,setGroup]=useState("");
  const [asset,setAsset]=useState("");
  const [epoch,setEpoch]=useState(0);
  const [loading,setLoading]=useState(false);
  const groups=product.listing_fields.variants??[];
  const groupKey=groups.some(v=>v.variant_id===group)?group:"";
  const current=state?.revision===product.revision?state:null;
  const pending=current?.slots.some(s=>s.state==="pending")??false;
  useEffect(()=>{
    if(!active||busy)return;
    const controller=new AbortController();
    const lifetime=authLifetime();
    let timer:ReturnType<typeof setTimeout>|undefined;
    let first=true;
    const load=async()=>{
      if(first)setLoading(true);
      try{
        const next=await getCopyImageState(product.id,AbortSignal.any([controller.signal,lifetime,AbortSignal.timeout(8_000)]));
        if(controller.signal.aborted||lifetime.aborted)return;
        setState(old=>JSON.stringify(old)===JSON.stringify(next)?old:next);
        setError(next.revision===product.revision?"":"商品版本已变化，请重新加载商品");
        if(next.revision===product.revision&&next.slots.some(s=>s.state==="pending"))
          timer=setTimeout(load,5000);
      }catch{
        if(!controller.signal.aborted&&!lifetime.aborted){
          setState(null);setError("无法读取当前图片状态，请重试");
        }
      }finally{first=false;if(!controller.signal.aborted&&!lifetime.aborted)setLoading(false);}
    };
    void load();
    return()=>{controller.abort();if(timer!==undefined)clearTimeout(timer);};
  },[active,busy,product.id,product.revision,epoch]);
  const slots=useMemo(()=>current?imageGroup(current,groupKey):[],[current,groupKey]);
  // Only shape/length is used by the shared wall in managed mode; no URL enters a product field.
  const placeholders=useMemo<CollectionImage[]>(()=>slots.map((_,i)=>({url:"",type:i===0?"main":"additional"})),[slots]);
  const assets=useMemo(()=>Array.from(new Set(current?.slots.flatMap(s=>s.state==="ready"&&s.asset_id?[s.asset_id]:[])??[])),[current]);
  const blocked=disabled||loading||!current;
  const alive=useRef(true);
  useEffect(()=>{alive.current=true;return()=>{alive.current=false;};},[]);
  async function edit(input:CopyImageEdit){
    if(blocked)return;
    setError("");
    try{const next=await onEdit(input);if(alive.current)setState(next);}
    catch{if(alive.current)setError("图片操作未确认，请重新加载商品后继续");}
  }
  function setGroupPositions(positions:number[]){
    if(!current||blocked)return;
    void edit(imageGroupEdit(current,groupKey,positions.map(position=>({position}))));
  }
  if(!active)return null;
  return <>
    <div className="listing-gallery-toolbar">
      <label>图片组 <select value={groupKey} onChange={e=>{setGroup(e.target.value);setAsset("");}} disabled={busy}>
        <option value="">商品图片</option>
        {groups.filter(v=>!!v.variant_id).map((v,i)=><option key={v.variant_id} value={v.variant_id}>{v.seller_sku||"SKU "+(i+1)}</option>)}
      </select></label>
      <button type="button" disabled={busy||loading} onClick={()=>setEpoch(n=>n+1)}>刷新图片</button>
    </div>
    {error&&<p role="alert">{error}</p>}
    {loading&&!current&&<p role="status">读取图片槽位…</p>}
    {current&&<>
      <ListingGalleryWall key={groupKey} images={placeholders} onChange={()=>{}} active={active} disabled={blocked}
        managed={{
          keys:slots.map(s=>String(s.position)),
          renderPicture:(index,label,large)=>slots[index]?<AssetPicture key={slots[index].asset_id??slots[index].position} slot={slots[index]} label={label} large={large} epoch={epoch}/>:null,
          onReorder:(from,to)=>{const order=slots.map(s=>s.position);const [chosen]=order.splice(from,1);if(chosen===undefined)return;order.splice(to,0,chosen);setGroupPositions(order);},
          onRemove:index=>setGroupPositions(slots.filter((_,i)=>i!==index).map(s=>s.position)),
          renderActions:index=>slots[index]?.can_retry&&<button type="button" disabled={blocked}
            onClick={()=>void edit({expected_revision:current.revision,action:"retry",variant_key:groupKey,position:slots[index].position})}>重试此图</button>,
        }}
        extraAction={assets.length>0&&<><select aria-label="选择已有图片资产" value={asset} onChange={e=>setAsset(e.target.value)} disabled={blocked}>
          <option value="">选择已有图片</option>
          {assets.map((id,i)=><option key={id} value={id}>已就绪图片 {i+1}</option>)}
        </select><button type="button" disabled={blocked||!assets.includes(asset)||slots.length>=(groupKey?30:60)}
          onClick={()=>{if(!current||!assets.includes(asset))return;void edit(imageGroupEdit(current,groupKey,[...slots.map(s=>({position:s.position})),{asset_id:asset}]));}}>添加已有图片</button></>}
      />
      {dirtyHint(disabled,busy)}
      {pending&&<p role="status">图片正在后台处理</p>}
      <p role="status">{current.local_ready?"本地资料已就绪":"本地资料待补全"}{current.publication_blocked?" · 官方刊登仍受保护":""}</p>
      {!current.local_ready&&current.reasons.length>0&&<p>{current.reasons.map(imageReasonLabel).join(" · ")}</p>}
    </>}
  </>;
}
function dirtyHint(disabled:boolean,busy:boolean){return disabled&&!busy?<p className="listing-fields-note">请先保存或重新加载商品资料，再编辑图片。</p>:null;}
