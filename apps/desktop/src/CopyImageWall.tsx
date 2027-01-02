import { useConfirmation } from "./uiInteractions";
import {useEffect,useMemo,useRef,useState,useSyncExternalStore} from "react";
import type {OwnProduct} from "./ownProducts";
import {discardAssetThumbnail,getAssetSignedRead,getAssetThumbnail,getCopyImageState,getMediaUsage,localThumbnailUsage,subscribeThumbnailUsage,uploadCopyImage} from "./ownProducts";
import {Button} from "./ui";
import {appendConfirmedImage} from "./copyImageUpload";
import {authLifetime} from "./auth";
import type {CollectionImage} from "./collections";
import ListingGalleryWall from "./ListingGalleryWall";
import {imageGroup,imageGroupEdit,imageReasonLabel,uniqueImagePositions,type CopyImageState,type CopyImageEdit,type CopyImageSlot} from "./copyImageModel";

function formatSize(bytes:number){
  if(bytes<1024)return bytes+" B";
  const index=Math.min(3,Math.floor(Math.log(bytes)/Math.log(1024)));
  return (bytes/1024**index).toFixed(1)+" "+["B","KiB","MiB","GiB"][index];
}

function MediaUsagePanel({revision}:{revision:number}){
  const [refresh,setRefresh]=useState(0);
  const [usage,setUsage]=useState<Awaited<ReturnType<typeof getMediaUsage>>>();
  const [error,setError]=useState(false);
  useEffect(()=>{
    const controller=new AbortController(),life=authLifetime();
    setUsage(undefined);setError(false);
    void getMediaUsage(AbortSignal.any([controller.signal,life,AbortSignal.timeout(8_000)]))
      .then(next=>{if(!controller.signal.aborted&&!life.aborted)setUsage(next);})
      .catch(()=>{if(!controller.signal.aborted&&!life.aborted)setError(true);});
    return ()=>controller.abort();
  },[revision,refresh]);
  const local=useSyncExternalStore(subscribeThumbnailUsage,localThumbnailUsage);
  return <div className="listing-gallery-toolbar">
    <span role="status">{usage
      ? "当前账号 · 原图 "+usage.assets+" 张（"+formatSize(usage.bytes)+"） · 已引用 "+usage.referenced_assets+" 张（"+formatSize(usage.referenced_bytes)+"） · 共 "+usage.refs+" 处引用"
      : error?"图片用量暂时无法读取":"正在读取图片用量…"}</span>
    <span>本次登录 · 本机收到的缩略图 {formatSize(local.bytes)} · 缓存命中 {local.hits} 次（按图片大小统计，不含原图和传输开销，不代表云端账单）</span>
    <Button variant="secondary" size="compact" disabled={!usage&&!error} onClick={()=>setRefresh(n=>n+1)}>刷新用量</Button>
  </div>;
}

export function AssetPicture({slot,label,size}:{slot:Pick<CopyImageSlot,'asset_id'|'state'>&Partial<Pick<CopyImageSlot,'error_code'>>;label:string;size:200|600|"original"}){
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
      const loadURL=size==="original"
        ?getAssetSignedRead(slot.asset_id!,AbortSignal.any([c.signal,lifetime,AbortSignal.timeout(8_000)]))
        :getAssetThumbnail(slot.asset_id!,size,c.signal);
      void loadURL
        .then(next=>{if(!c.signal.aborted&&!lifetime.aborted)setURL(next);})
        .catch(()=>{if(!c.signal.aborted&&!lifetime.aborted)setFailed(true);});
    };
    if(size!==200||typeof IntersectionObserver==="undefined")load();
    else if(ref.current){observer=new IntersectionObserver(entries=>{if(entries.some(entry=>entry.isIntersecting))load();});observer.observe(ref.current);}
    return()=>{c.abort();observer?.disconnect();};
  },[slot.asset_id,slot.state,size]);
  if(slot.state==="ready"&&url&&!failed)return <img src={url} alt={label} draggable={false} referrerPolicy="no-referrer" onError={()=>{
    if(size!=="original"&&slot.asset_id)discardAssetThumbnail(slot.asset_id,size,url);
    setFailed(true);
  }}/>;
  return <span ref={ref} className="image-fallback">{slot.state==="ready"?(failed?"预览失败":"读取图片…"):
    slot.state==="pending"?"待处理":slot.error_code==="source_missing"?"来源缺失":"下载失败"}</span>;
}

export default function CopyImageWall({product,active,disabled,busy,onEdit}:{
  product:OwnProduct;active:boolean;disabled:boolean;busy:boolean;onEdit:(edit:CopyImageEdit)=>Promise<CopyImageState>;
}){
  const ask = useConfirmation();
  const [state,setState]=useState<CopyImageState|null>(null);
  const [error,setError]=useState("");
  const [actionError,setActionError]=useState("");
  const [group,setGroup]=useState("");
  const [asset,setAsset]=useState("");
  const [epoch,setEpoch]=useState(0);
  const [showUsage,setShowUsage]=useState(false);
  const [loading,setLoading]=useState(false);
  const [uploading,setUploading]=useState(false);
  const [uploadStatus,setUploadStatus]=useState("");
  const [editorOpen,setEditorOpen]=useState(false);
  const uploadRequest=useRef<AbortController|null>(null);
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
  const assets=useMemo(()=>{
    const found=new Map<string,CopyImageSlot>();
    const occupied=new Set(slots.flatMap(s=>s.asset_id?[s.asset_id.toLowerCase()]:[]));
    for(const slot of current?.slots??[])if(slot.state==="ready"&&slot.asset_id&&
      !occupied.has(slot.asset_id.toLowerCase())&&!found.has(slot.asset_id))found.set(slot.asset_id,slot);
    return found;
  },[current,slots]);
  const uniquePositions=uniqueImagePositions(slots);
  const chosenAsset=assets.get(asset);
  const assetLabel=(slot:CopyImageSlot)=>{
    const index=groups.findIndex(v=>v.variant_id===slot.variant_key);
    return (slot.variant_key?(groups[index]?.seller_sku||"SKU "+(index+1)):"商品图")+" · 第 "+(slot.position+1)+" 张";
  };
  const reviewItems=Array.isArray(current?.source_review)?current.source_review:[];
  const blocked=disabled||busy||loading||uploading||!current;
  const latest=useRef({active,disabled,busy,loading,product,groupKey,current,onEdit});
  latest.current={active,disabled,busy,loading,product,groupKey,current,onEdit};
  useEffect(()=>{if(!active)setUploadStatus("");return()=>{uploadRequest.current?.abort();};},[product.id,active]);
  async function addLocalFile(file:File):Promise<boolean>{
    const start=latest.current;
    if(!alive.current||!start.active||start.disabled||start.busy||start.loading||!current||!start.current||
      start.product.id!==product.id||start.current.revision!==current.revision||start.groupKey!==groupKey||
      imageGroup(start.current,groupKey).length>=(groupKey?30:60)||uploadRequest.current)return false;
    const revision=current.revision,targetGroup=groupKey,id=product.id;
    const controller=new AbortController(),lifetime=authLifetime();
    const signal=AbortSignal.any([controller.signal,lifetime,AbortSignal.timeout(90_000)]);
    uploadRequest.current=controller;setUploading(true);setUploadStatus("正在核实或上传原图…");setActionError("");
    try{
      const confirmed=await uploadCopyImage(id,file,signal);
      signal.throwIfAborted();
      const now=latest.current;
      if(!now.active||now.disabled||now.busy||now.loading||now.product.id!==id||now.product.revision!==revision||
        now.groupKey!==targetGroup||now.current?.revision!==revision)
        throw new Error("原图已确认，但商品或图片组已变化；请重新选择同一文件后保存");
      const edit=appendConfirmedImage(now.current,targetGroup,confirmed);
      if(!edit){setUploadStatus("该图片已在当前图片组中");return true;}
      setUploadStatus(confirmed.reused?"已复用原图，正在保存图片引用…":"原图已确认，正在保存图片引用…");
      const next=await now.onEdit(edit);
      if(!alive.current||signal.aborted)return false;
      setState(next);setUploadStatus("图片已保存到商品，重新打开后可读取");
      return true;
    }catch(e){
      if(alive.current&&!controller.signal.aborted&&!lifetime.aborted){
        setUploadStatus("");
        setActionError(e instanceof Error?e.message:"图片未确认保存，请重新读取商品。");
      }
      return false;
    }finally{
      if(uploadRequest.current===controller){uploadRequest.current=null;if(alive.current)setUploading(false);}
    }
  }
  const alive=useRef(true);
  useEffect(()=>{alive.current=true;return()=>{alive.current=false;};},[]);
  async function edit(input:CopyImageEdit){
    if(blocked)return;
    setActionError("");
    try{const next=await onEdit(input);if(alive.current)setState(next);}
    catch(e){if(alive.current)setActionError(e instanceof Error?e.message:"图片操作失败，请重新读取");}
  }
  function saveGroup(choices:Parameters<typeof imageGroupEdit>[2]){
    if(!current||blocked)return;
    try{void edit(imageGroupEdit(current,groupKey,choices));}
    catch(e){setActionError(e instanceof Error?e.message:"图片组无法核实");}
  }
  function setGroupPositions(positions:number[]){
    saveGroup(positions.map(position=>({position})));
  }
  useEffect(()=>{if(!active)setEditorOpen(false);},[active]);
  if(!active)return null;
  return <>
    <div className="listing-gallery-toolbar">
      <label>图片组 <select value={groupKey} onChange={e=>{setGroup(e.target.value);setAsset("");setActionError("");}} disabled={busy||uploading}>
        <option value="">商品图片</option>
        {groups.filter(v=>!!v.variant_id).map((v,i)=><option key={v.variant_id} value={v.variant_id}>{v.seller_sku||"SKU "+(i+1)}</option>)}
      </select></label>
      <button type="button" disabled={busy||loading||uploading} onClick={()=>{setActionError("");setEpoch(n=>n+1);}}>刷新图片</button>
      {current&&<label>添加本地图片 <input type="file" accept="image/jpeg,image/png" disabled={blocked||slots.length>=(groupKey?30:60)}
        onChange={e=>{const file=e.currentTarget.files?.[0];e.currentTarget.value="";if(file)void addLocalFile(file);}}/></label>}
      <Button variant="secondary" size="compact" aria-expanded={showUsage} onClick={()=>setShowUsage(show=>!show)}>图片用量</Button>
    </div>
    {showUsage&&<MediaUsagePanel revision={product.revision}/>}
    {uploading&&<p role="status">未保存的本地图片在退出后需重新选择；请等待图片引用保存完成。</p>}
    {uploadStatus&&<p role="status">{uploadStatus}</p>}
    {error&&<p role="alert">{error}</p>}
    {actionError&&<p role="alert">{actionError}</p>}
    {loading&&!current&&<p role="status">读取图片槽位…</p>}
    {(current||editorOpen)&&<ListingGalleryWall scope={JSON.stringify([groupKey,product.revision])} onEditorOpenChange={setEditorOpen} images={placeholders}
        onApply={blocked||slots.length>=(groupKey?30:60)?undefined:async file=>{
          const target=groupKey?(groups.find(v=>v.variant_id===groupKey)?.seller_sku||"所选 SKU"):"商品图片";
          if(!await ask("上传 PNG 副本并追加到「"+target+"」？原图会保留。","添加到商品"))return false;
          return addLocalFile(file);
        }} onChange={()=>{}} active={active} disabled={blocked}
        managed={{
          keys:slots.map(s=>String(s.position)),
          renderPicture:(index,label,size)=>slots[index]?<AssetPicture key={epoch+":"+(slots[index].asset_id??slots[index].position)} slot={slots[index]} label={label} size={size}/>:null,
          onReorder:(from,to)=>{const order=slots.map(s=>s.position);const [chosen]=order.splice(from,1);if(chosen===undefined)return;order.splice(to,0,chosen);setGroupPositions(order);},
          onRemove:index=>setGroupPositions(slots.filter((_,i)=>i!==index).map(s=>s.position)),
          renderActions:index=><>
            {slots[index]?.can_retry&&<button type="button" disabled={blocked}
              onClick={()=>{if(current)void edit({expected_revision:current.revision,action:"retry",variant_key:groupKey,position:slots[index].position});}}>重试此图</button>}
            {chosenAsset&&slots[index]?.asset_id!==asset&&<button type="button" disabled={blocked}
              aria-label={"替换第 "+(index+1)+" 张图片"} onClick={async ()=>{
                if(!await ask("确认使用所选资产替换此图？原资产不会删除。", "替换图片"))return;
                saveGroup(slots.map((s,i)=>i===index?{asset_id:asset}:{position:s.position}));
              }}>替换此图</button>}
          </>,
        }}
        extraAction={<>{uniquePositions.length<slots.length&&<button type="button" disabled={blocked}
          onClick={async ()=>{if(await ask("保留每组首次出现的图片，移除重复位置？原资产不会删除。", "清理重复图片"))setGroupPositions(uniquePositions);}}>清理重复图片（{slots.length-uniquePositions.length}）</button>}{assets.size>0&&<><select aria-label="选择已有图片资产" value={chosenAsset?asset:""} onChange={e=>setAsset(e.target.value)} disabled={blocked}>
          <option value="">选择已有图片</option>
          {Array.from(assets).map(([id,slot])=><option key={id} value={id}>{assetLabel(slot)}</option>)}
        </select><button type="button" disabled={blocked||!chosenAsset||slots.length>=(groupKey?30:60)}
          onClick={()=>{if(!current||!chosenAsset)return;saveGroup([...slots.map(s=>({position:s.position})),{asset_id:asset}]);}}>添加已有图片</button></>}</>}
        extraPanel={chosenAsset&&<div className="listing-gallery-toolbar"><div className="listing-gallery-thumb" style={{width:64}}>
          <AssetPicture key={epoch+":"+asset} slot={chosenAsset} label="所选图片资产" size={200}/>
        </div><span>{assetLabel(chosenAsset)}</span></div>}
      />}
      {current&&<>
      {dirtyHint(disabled,busy)}
      {pending&&<p role="status">图片正在后台处理</p>}
      <p role="status">{current.local_ready?"本地资料已就绪":"本地资料待补全"}{current.local_ready&&current.publication_blocked!==false?" · 请按目标店铺和站点核对图片刊登资格":""}</p>
      {!current.local_ready&&current.reasons.length>0&&<p>{current.reasons.map(imageReasonLabel).join(" · ")}</p>}
      {!current.review_confirmed&&reviewItems.length>0&&<details className="listing-fields-note"><summary>查看来源资料核实项</summary>
        <ul>{reviewItems.map((item,index)=><li key={index}>{JSON.stringify(item)}</li>)}</ul>
        <button type="button" disabled={blocked} onClick={async ()=>{
          if(await ask("确认已核实上述来源资料？此操作不会解除必填字段、图片或官方刊登限制。", "核实资料"))
            void edit({expected_revision:current.revision,action:"confirm_review",variant_key:""});
        }}>确认已核实</button></details>}
    </>}
  </>;
}
function dirtyHint(disabled:boolean,busy:boolean){return disabled&&!busy?<p className="listing-fields-note">请先保存或重新加载商品资料，再编辑图片。</p>:null;}
