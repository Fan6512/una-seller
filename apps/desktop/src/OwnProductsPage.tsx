import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import ListingFieldsEditor from "./ListingFieldsEditor";
import { initialListingFields,listingTextCount,preferredTitle,validateListingFields,type ListingFields } from "./listingFields";
import { formatMoney } from "./collections";
import { getOwnProduct, getOwnProductPage, updateOwnProduct, OWN_PRODUCT_PAGE_SIZE, ProductRequestError, type OwnProduct, type OwnProductSummary } from "./ownProducts";
import { confirmPublication, getPublicationTargets, type ProductPublicationTarget } from "./ownProducts";
import { getSiteTitleMode, type SiteTitleMode } from "./titleModePreference";
import { formatOwnProductAddedAt, resolveOwnProductDateRange, type OwnProductDatePreset, type OwnProductSort } from "./productDateFilters";
import { emptyProductPageFallback, productSaveNeedsReadback } from "./workbenchRules";
import { useWorkbenchSplit, WorkbenchSplitter, WorkbenchViewControls } from "./workbenchSplit";
import { workbenchGridTemplateColumns } from "./workbenchSplitLayout";
import { effectiveWorkbenchView } from "./workbenchPresentation";
import { WorkbenchSaveBar, handleWorkbenchSaveKey } from "./WorkbenchSaveBar";
import type { WorkbenchLeaveRequest, WorkbenchSaveRegistration, WorkbenchSaveAction } from "./workbenchGuard";

type Editor = Pick<OwnProduct, "title" | "description" | "notes"> & { listing_fields: ListingFields };
const BLANK:Editor={title:"",description:"",notes:"",listing_fields:initialListingFields()};
const count=(value:string)=>Array.from(value).length;

// Drafts use structural sharing, so unchanged SKU rows are reference-equal.
// This avoids serializing and cloning the entire 100-SKU payload on every keypress.
function sameDraftValue(a:unknown,b:unknown):boolean {
  // Match JSON's primitive treatment (-0 equals 0; non-finite numbers serialize as null).
  if(typeof a==="number"&&!Number.isFinite(a))a=null;
  if(typeof b==="number"&&!Number.isFinite(b))b=null;
  if(a===b)return true;
  if(typeof a!=="object"||a===null||typeof b!=="object"||b===null)return false;
  if(Array.isArray(a)||Array.isArray(b)){
    if(!Array.isArray(a)||!Array.isArray(b)||a.length!==b.length)return false;
    for(let i=0;i<a.length;i++)if(!sameDraftValue(a[i]??null,b[i]??null))return false;
    return true;
  }
  const left=a as Record<string,unknown>,right=b as Record<string,unknown>;
  const leftKeys=Object.keys(left).filter(key=>left[key]!==undefined);
  const rightKeys=Object.keys(right).filter(key=>right[key]!==undefined);
  if(leftKeys.length!==rightKeys.length)return false;
  for(const key of leftKeys)
    if(!Object.prototype.hasOwnProperty.call(right,key)||!sameDraftValue(left[key],right[key]))return false;
  return true;
}

function sameListingFieldsExceptVariants(a:ListingFields,b:ListingFields):boolean {
  const left={...a},right={...b};
  delete left.variants;
  delete right.variants;
  return sameDraftValue(left,right);
}
function collectDirtyVariantIndexes(current:ListingFields["variants"],saved:ListingFields["variants"]):Set<number> {
  const rows=current??[],baseline=saved??[],changed=new Set<number>();
  for(let index=0;index<Math.max(rows.length,baseline.length);index++)
    if(!sameDraftValue(rows[index]??null,baseline[index]??null))changed.add(index);
  return changed;
}

export default function OwnProductsPage({ onDirtyChange, onRegisterSave, onRequestLeave }: {
  onDirtyChange?: (dirty:boolean)=>void; onRegisterSave: WorkbenchSaveRegistration; onRequestLeave: WorkbenchLeaveRequest;
}) {
  const [query,setQuery]=useState("");
  const [queryDraft,setQueryDraft]=useState("");
  const [composing,setComposing]=useState(false);
  const [datePreset,setDatePreset]=useState<OwnProductDatePreset>("all");
  const [customFrom,setCustomFrom]=useState("");
  const [customTo,setCustomTo]=useState("");
  const [sortOrder,setSortOrder]=useState<OwnProductSort>("created_at_desc");
  const [offset,setOffset]=useState(0);
  const [reload,setReload]=useState(0);
  const [items,setItems]=useState<OwnProductSummary[]>([]);
  const [hasMore,setHasMore]=useState(false);
  const [loading,setLoading]=useState(true);
  const [listError,setListError]=useState("");
  const [selected,setSelected]=useState<string|null>(null);
  const [product,setProduct]=useState<OwnProduct|null>(null);
  const [detailError,setDetailError]=useState("");
  const [detailLoading,setDetailLoading]=useState(false);
  const [fields,setFields]=useState<Editor>(BLANK);
  const [dirty,setDirtyState]=useState(false);
  const fieldsRef=useRef<Editor>(BLANK);
  const dirtyRef=useRef(false);
  const dirtyVariantIndexesRef=useRef<Set<number>>(new Set());
  const [saving,setSaving]=useState(false);
  const [status,setStatus]=useState("");
  const [unknown,setUnknown]=useState(false);
  const workspaceRef=useRef<HTMLDivElement>(null);
  const saveAction=useRef<WorkbenchSaveAction>(async()=>false);
  const savedListingFields=useRef<ListingFields|null>(null);
  const split=useWorkbenchSplit("una-seller:workbench-split:products");
  const dateRange=resolveOwnProductDateRange(datePreset,customFrom,customTo);
  const invalidCustomRange=datePreset==="custom"&&!!customFrom&&!!customTo&&customFrom>customTo;
  const setDirty=useCallback((next:boolean)=>{
    if(dirtyRef.current===next)return;
    dirtyRef.current=next;setDirtyState(next);
  },[]);
  const isDraftDirty=useCallback((next:Editor)=>Boolean(product)&&(next.title!==product.title||next.description!==product.description||next.notes!==product.notes||
    !savedListingFields.current||!sameDraftValue(next.listing_fields,savedListingFields.current)),[product]);
  const isDraftDirtyWithoutVariants=useCallback((next:Editor)=>{
    const saved=savedListingFields.current;
    if(!product)return false;
    if(!saved)return true;
    return next.title!==product.title||next.description!==product.description||next.notes!==product.notes||
      !sameListingFieldsExceptVariants(next.listing_fields,saved);
  },[product]);
  const refreshDirtyVariantIndexes=useCallback((next:Editor)=>{
    const saved=savedListingFields.current;
    dirtyVariantIndexesRef.current=saved
      ?collectDirtyVariantIndexes(next.listing_fields.variants,saved.variants)
      :new Set<number>();
  },[]);
  const isDraftDirtyForVariant=useCallback((next:Editor,index:number)=>{
    if(!product)return false;
    const saved=savedListingFields.current;
    if(!saved)return true;
    const rows=next.listing_fields.variants??[];
    const baseline=saved.variants??[];
    if(rows.length!==baseline.length||index<0||index>=rows.length||index>=baseline.length)
      refreshDirtyVariantIndexes(next);
    else if(sameDraftValue(rows[index]??null,baseline[index]??null))
      dirtyVariantIndexesRef.current.delete(index);
    else dirtyVariantIndexesRef.current.add(index);
    return isDraftDirtyWithoutVariants(next)||dirtyVariantIndexesRef.current.size>0;
  },[product,isDraftDirtyWithoutVariants,refreshDirtyVariantIndexes]);
  const isDraftDirtyIncremental=useCallback((next:Editor)=>
    isDraftDirtyWithoutVariants(next)||dirtyVariantIndexesRef.current.size>0,
    [isDraftDirtyWithoutVariants]);
  const updateDraftFields=useCallback((update:(current:Editor)=>Editor)=>{
    const next=update(fieldsRef.current);
    fieldsRef.current=next;
    setFields(next);
    setDirty(isDraftDirtyIncremental(next));
  },[isDraftDirtyIncremental,setDirty]);
  useLayoutEffect(()=>onDirtyChange?.(dirty),[dirty,onDirtyChange]);
  useLayoutEffect(()=>()=>onDirtyChange?.(false),[onDirtyChange]);
  useEffect(()=>{
    if(composing||dirty)return;
    const normalized=queryDraft.trim();
    if(normalized===query)return;
    const timer=window.setTimeout(()=>{
       setQuery(normalized);
      setOffset(0);
    },280);
    return ()=>window.clearTimeout(timer);
  },[queryDraft,composing,query,dirty]);
  useEffect(()=>{
    if(invalidCustomRange){
      setLoading(false);setListError("结束日期不能早于开始日期");setItems([]);setHasMore(false);setSelected(null);
      return;
    }
    const c=new AbortController();
    setLoading(true);
    setListError("");
    void getOwnProductPage(query,offset,c.signal,{
      createdFrom:dateRange.createdFrom,createdTo:dateRange.createdTo,sort:sortOrder,
    }).then(page=>{
      if(c.signal.aborted)return;
      const previous=emptyProductPageFallback(offset,page.items.length,OWN_PRODUCT_PAGE_SIZE);
      if(previous!==null){setOffset(previous);return;}
      setItems(page.items);setHasMore(page.hasMore);
      setSelected(prev=>page.items.some(p=>p.id===prev)?prev:null);
    }).catch(e=>{if(!c.signal.aborted){setListError(e instanceof Error?e.message:"产品箱读取失败");setItems([]);setSelected(null);}})
      .finally(()=>{if(!c.signal.aborted)setLoading(false);});
    return ()=>c.abort();
  },[query,offset,reload,dateRange.createdFrom,dateRange.createdTo,sortOrder,invalidCustomRange]);

  useEffect(()=>{
    if(!selected){savedListingFields.current=null;dirtyVariantIndexesRef.current.clear();setProduct(null);fieldsRef.current=BLANK;setFields(BLANK);setDirty(false);setDetailError("");return;}
    const c=new AbortController();setDetailLoading(true);setDetailError("");setStatus("");setUnknown(false);
    void getOwnProduct(selected,c.signal).then(p=>{
      if(c.signal.aborted)return;
      const listingFields=initialListingFields(p.listing_fields,p,p.title);
      savedListingFields.current=listingFields;dirtyVariantIndexesRef.current.clear();
      const nextFields={title:p.title,description:p.description,notes:p.notes,listing_fields:listingFields};
      fieldsRef.current=nextFields;setFields(nextFields);setProduct(p);setDirty(false);
    }).catch(e=>{if(!c.signal.aborted){setDetailError(e instanceof Error?e.message:"详情读取失败");setProduct(null);}})
      .finally(()=>{if(!c.signal.aborted)setDetailLoading(false);});
    return ()=>c.abort();
  },[selected,reload]);

  const changeSelection=(id:string)=>{
    if(id===selected){split.revealDetail();return;}
    onRequestLeave(()=>{setSelected(id);split.revealDetail();},dirty);
  };
  const refresh=()=>{
    onRequestLeave(()=>setReload(n=>n+1),dirty);
  };
  const save=async():Promise<boolean>=>{
    const current=fieldsRef.current;
    const currentDirty=isDraftDirty(current);
    if(!product||saving||unknown||!currentDirty){if(!currentDirty)setDirty(false);return false;}
    const currentValidation=count(current.description)>20000?"历史描述超过 20000 字符，请先在下方处理历史数据":
      count(current.notes)>5000?"整理备注不能超过 5000 字符":
      listingTextCount(current.title)>500?"商品标题不能超过 500 字符":
      validateListingFields(current.listing_fields,product.listing_fields.titles);
    if(currentValidation||!current.title.trim()){
      setFields(current);setStatus("");setDirty(true);return false;
    }
    setFields(current);
    setSaving(true);setStatus("");
    try {
      const {product:next}=await updateOwnProduct(product.id,{...current,revision:product.revision},new AbortController().signal);
      const listingFields=initialListingFields(next.listing_fields,next,next.title);
      savedListingFields.current=listingFields;dirtyVariantIndexesRef.current.clear();
      const nextFields={title:next.title,description:next.description,notes:next.notes,listing_fields:listingFields};
      fieldsRef.current=nextFields;setFields(nextFields);setProduct(next);setDirty(false);
      // Product-library order is based on immutable created_at; editing must not move a card.
      setItems(old=>old.map(x=>x.id===next.id?{...x,title:next.title,updated_at:next.updated_at,
        main_image_url:next.listing_fields.images!==undefined
          ?next.listing_fields.images[0]?.url??null
          :next.images[0]?.url??null}:x));
      setStatus("已保存到产品箱，重启后可恢复");
      return true;
    } catch(e) {
      const message=e instanceof Error?e.message:"保存失败";
      setStatus(message);
      // A timeout or 202 may have committed. Do not replay stale revision.
      const code=e instanceof ProductRequestError?e.status:undefined;
      if(productSaveNeedsReadback(code))setUnknown(true);
      return false;
    } finally {setSaving(false);}
  };
  saveAction.current=save;
  useEffect(()=>{
    const invokeSave=()=>saveAction.current();
    onRegisterSave(invokeSave);
    return ()=>onRegisterSave(null);
  },[onRegisterSave]);
  const legacyDescriptionOversize = count(fields.description) > 20000;
  const validation = legacyDescriptionOversize ? "历史描述超过 20000 字符，请先在下方处理历史数据"
    : count(fields.notes) > 5000 ? "整理备注不能超过 5000 字符"
    : listingTextCount(fields.title) > 500 ? "商品标题不能超过 500 字符"
    : validateListingFields(fields.listing_fields, product?.listing_fields.titles);
  const handleListingFieldsChange=useCallback((listing_fields:ListingFields,meta?:{deferParentRender?:boolean;variantIndex?:number})=>{
    const next={...fieldsRef.current,title:preferredTitle(listing_fields.titles),listing_fields};
    fieldsRef.current=next;
    const nextDirty=meta?.variantIndex!==undefined
      ?isDraftDirtyForVariant(next,meta.variantIndex)
      :(refreshDirtyVariantIndexes(next),isDraftDirty(next));
    if(meta?.deferParentRender){
      setDirty(nextDirty);
      return;
    }
    setFields(next);
    setDirty(nextDirty);
  },[isDraftDirty,setDirty,isDraftDirtyForVariant,refreshDirtyVariantIndexes]);
  const aiProduct=useMemo(()=>product?{own_product_id:product.id,expected_revision:product.revision}:undefined,[product]);
  return <>
    <WorkbenchViewControls view={split.view} onChange={split.setView} detailAvailable={selected!==null&&!listError} />
    <div ref={workspaceRef} className="workspace" data-workbench-view={effectiveWorkbenchView(split.view,selected!==null&&!listError)}
    style={{gridTemplateColumns:workbenchGridTemplateColumns(split.ratio,275,300),columnGap:0,rowGap:0}}>
    <section className="list-pane" aria-label="产品箱商品卡片">
      <div className="list-toolbar">
        <label className="search-box">
          <input type="search" placeholder={dirty?"请先保存商品再搜索":"搜索产品箱"} value={queryDraft} maxLength={200} readOnly={dirty}
            onChange={e=>setQueryDraft(e.target.value)}
            onCompositionStart={()=>setComposing(true)}
            onCompositionEnd={e=>{setComposing(false);setQueryDraft(e.currentTarget.value);}}
            aria-label="搜索产品箱" />
        </label>
        <div className="product-list-filters">
          <label>加入产品库时间
            <select value={datePreset} disabled={dirty} onChange={e=>{setDatePreset(e.target.value as OwnProductDatePreset);setOffset(0);}}>
              <option value="all">全部时间</option>
              <option value="today">今天</option>
              <option value="7d">近7天</option>
              <option value="30d">近30天</option>
              <option value="custom">自定义日期</option>
            </select>
          </label>
          <label>排序
            <select value={sortOrder} disabled={dirty} onChange={e=>{setSortOrder(e.target.value as OwnProductSort);setOffset(0);}}>
              <option value="created_at_desc">最新加入</option>
              <option value="created_at_asc">最早加入</option>
            </select>
          </label>
          {datePreset==="custom"&&<div className="product-date-range">
            <label>开始日期<input type="date" value={customFrom} disabled={dirty} onChange={e=>{setCustomFrom(e.target.value);setOffset(0);}}/></label>
            <label>结束日期<input type="date" value={customTo} disabled={dirty} onChange={e=>{setCustomTo(e.target.value);setOffset(0);}}/></label>
          </div>}
        </div>
        <div className="list-meta"><span>{loading?"读取中…":listError?"读取失败":"已整理产品"}</span><span>{items.length} 件（当前页）</span></div>
      </div>
      {listError?<p role="alert" className="workspace-feedback">{listError} <button type="button" onClick={refresh}>重试</button></p>
        :loading&&!items.length?<div className="loading-state">正在加载产品箱…</div>
        :!items.length?<div className="empty-state"><h2>产品箱暂无商品</h2><p>在采集箱勾选整理好的商品，点击“通过并移入产品箱”。</p></div>
        :<div className="product-card-grid">
          {items.map(item=><article key={item.id} className={"product-card-tile "+(item.id===selected?"selected":"")}>
            <button type="button" onClick={()=>changeSelection(item.id)} aria-label={"打开产品箱商品 "+item.title}>
              {item.main_image_url?<img src={item.main_image_url} alt={item.title} loading="lazy" referrerPolicy="no-referrer" />
                :<span className="image-fallback">暂无图片</span>}
              <strong title={item.title}>{item.title}</strong>
              <small>来源参考价：{formatMoney(item.price,item.currency)}</small>
              <small className="product-added-date">加入：{formatOwnProductAddedAt(item.created_at)} 北京时间</small>
            </button>
          </article>)}
        </div>}
      {(items.length>0||offset>0)&&<div className="list-footer"><span>第 {Math.floor(offset/OWN_PRODUCT_PAGE_SIZE)+1} 页</span>
        <div className="page-actions"><button disabled={loading||offset===0||dirty} onClick={()=>setOffset(Math.max(0,offset-OWN_PRODUCT_PAGE_SIZE))}>上一页</button>
          <button disabled={loading||!hasMore||dirty} onClick={()=>setOffset(offset+OWN_PRODUCT_PAGE_SIZE)}>下一页</button></div></div>}
    </section>
    <WorkbenchSplitter containerRef={workspaceRef} ratio={split.ratio} onRatioChange={split.update} onCommit={split.commit} />
    <section className="detail-pane" aria-label="产品箱编辑详情">
      {detailError?<p className="workspace-feedback" role="alert">{detailError}<button onClick={refresh}>重新加载</button></p>
        :detailLoading?<div className="loading-state">正在加载详情…</div>
        :!product?<div className="empty-state">选择商品查看与编辑</div>
        :<div className="product-detail own-product-editor">
          <div className="detail-toolbar"><span className="detail-eyebrow">产品箱 · 独立商品草稿</span>
            <button className="refresh-button" type="button" onClick={refresh}>重新加载</button></div>
          <div className="own-product-preview">
            {fields.listing_fields.images?.[0]?.url
              ?<img src={fields.listing_fields.images[0].url} alt={fields.title} referrerPolicy="no-referrer" />
              :<span>暂无图片</span>}
            <div><strong>{product.source_title}</strong><small>来源：{product.source_platform} · {product.source_site}</small>
              <small>来源参考价：{formatMoney(product.price,product.currency)}</small>
              <a href={product.source_url} target="_blank" rel="noopener noreferrer">查看原商品</a></div>
          </div>
          <div className="working-draft" onKeyDown={event=>handleWorkbenchSaveKey(event,()=>void save(),!dirty||saving||unknown)}>
            <ListingFieldsEditor key={product.id} value={fields.listing_fields} disabled={saving||unknown}
              aiProduct={aiProduct} aiSaved={product.listing_fields} onChange={handleListingFieldsChange}/>
            {legacyDescriptionOversize&&<details className="listing-fields-note">
               <summary>历史描述过长 · 查看及处理（非刊登描述）</summary>
               <textarea readOnly rows={4} value={fields.description} aria-label="超长历史描述，只读"/>
               <p>请先复制需要保留的历史文本。清空仅修改本地工作稿，保存后才写入；正常历史描述不会显示或被删除。</p>
               <button type="button" disabled={saving||unknown} onClick={()=>{
                 if(window.confirm("确认清空超长历史描述？正式多语言商品描述不受影响。"))updateDraftFields(v=>({...v,description:""}));
               }}>清空超长历史描述</button>
             </details>}
             <label>内部整理备注<textarea rows={4} value={fields.notes} onChange={e=>updateDraftFields(v=>({...v,notes:e.target.value}))} disabled={saving||unknown}/><small>{count(fields.notes)} / 5000</small></label>
            {validation && <p className="working-draft-error" role="alert">{validation}</p>}
            {status&&<p role="status" className="workspace-feedback">{status}</p>}
            {unknown&&<p role="alert">保存结果未知，请使用“重新加载”核实，勿重复提交。</p>}
            <WorkbenchSaveBar status={unknown?"保存状态待核实":dirty?"有未保存修改":"已保存"}
              label="保存产品" saving={saving} disabled={!dirty||unknown} onSave={()=>void save()}/>
          </div>
          <ProductPublication key={product.id+":"+product.revision} product={product} disabled={dirty||saving||unknown} />
          <p className="listing-fields-note">来源图片、原价格及原始规格始终保留在源快照中；上方编辑区修改的是你自己的产品数据。</p>
        </div>}
    </section>
  </div></>;
}

function ProductPublication({product,disabled}: {product:OwnProduct;disabled:boolean}) {
  const [open,setOpen]=useState(false);
  const [targets,setTargets]=useState<ProductPublicationTarget[]>([]);
  const [selection,setSelection]=useState("");
  const [mode,setMode]=useState<SiteTitleMode>(getSiteTitleMode);
  const [loading,setLoading]=useState(false);
  const [busy,setBusy]=useState(false);
  const [message,setMessage]=useState("");
  const [refresh,setRefresh]=useState(0);
  const [result,setResult]=useState<Awaited<ReturnType<typeof confirmPublication>>|null>(null);
  const [uncertain,setUncertain]=useState(false);
  const key=(target: ProductPublicationTarget)=>target.store_id+":"+target.site_id;
  const target=targets.find(t=>key(t)===selection);
  useEffect(()=>{
    if(!open)return;
    const controller=new AbortController();
    setLoading(true);
    void getPublicationTargets(product.id,controller.signal).then(({targets:next})=>{
      if(controller.signal.aborted)return;
      setTargets(next);
      setSelection(current=>next.some(t=>key(t)===current)?current:next[0]?key(next[0]):"");
    }).catch(e=>{
      if(!controller.signal.aborted)setMessage(e instanceof Error?e.message:"读取刊登目标失败");
    }).finally(()=>{if(!controller.signal.aborted)setLoading(false);});
    return ()=>controller.abort();
  },[product.id,open,refresh]);
  const regional=target?.site_id==="MLB"?"pt":"es";
  const fields=product.listing_fields;
  const title=fields.titles?.[regional];
  const regionalDescription=fields.descriptions?.[regional];
  const submit=async()=>{
    if(!target||busy||loading||(!target.state&&(disabled||uncertain)))return;
    if(!target.state&&!window.confirm("确认刊登已保存的产品到 "+target.store_name+" · "+target.site_id+" / Remote？"))return;
    setBusy(true);setMessage("");setResult(null);
    try{
      const next=await confirmPublication(product.id,target,new AbortController().signal,target.state?undefined:{
        expected_revision:product.revision,title_mode:mode,
      });
      setResult(next);
      setUncertain(false);
      setTargets(old=>old.map(t=>key(t)===key(target)?{...t,state:next.state}:t));
    }catch(e){
      if(!target.state&&(!(e instanceof ProductRequestError)||e.status>=500||e.status===409||e.status===401)){
        setUncertain(true);
        setRefresh(n=>n+1);
      }
      setMessage(e instanceof Error?e.message:"刊登结果待核实");
    }finally{setBusy(false);}
  };
  if(!open)return <button type="button" disabled={disabled} onClick={()=>{setMode(getSiteTitleMode());setOpen(true);}}>准备刊登</button>;
  return <div className="working-draft">
    <label>刊登目标
      <select value={selection} disabled={busy||loading} onChange={e=>{setSelection(e.target.value);setResult(null);setMessage("");}}>
        {!targets.length&&<option value="">{loading?"读取中…":"暂无获批目标"}</option>}
        {targets.map(t=><option key={key(t)} value={key(t)}>{t.store_name} · {t.site_id} / Remote {t.listing_type_id??""}</option>)}
      </select>
    </label>
    {target&&!target.state&&<>
      <label>标题策略
        <select value={mode} disabled={busy} onChange={e=>setMode(e.target.value as SiteTitleMode)}>
          <option value="platform_auto">平台自动生成站点标题</option>
          <option value="localized">使用已保存的站点标题</option>
        </select>
      </label>
      <p>英文 Family 名 · {fields.titles?.en||"待填写"}</p>
      {mode==="localized"&&<p>站点标题 · {title||"待填写"}。{regionalDescription?.trim()?"使用已保存的站点描述。":"沿用英文描述。"}</p>}
    </>}
    {target?.state&&<p role="status">{target.state==="success"?"官方商品身份已确认":target.state==="submitting"?"正在提交":"刊登结果待核实"}</p>}
    {result&&<ul>{result.variants.map(v=><li key={v.Key}>{v.Listing.SKU} · {v.Listing.ItemID}{!v.TitleVerified&&" · 站点标题待核实"}</li>)}
      {result.pending.length>0&&<li>{result.pending.length} 个规格待核实</li>}</ul>}
    {message&&<p role="alert">{message}</p>}
    {uncertain&&<p>创建结果待核实，请刷新目标并读取已有尝试。</p>}
    <div className="own-editor-actions">
      <button type="button" disabled={busy||loading} onClick={()=>{setMessage("");setRefresh(n=>n+1);}}>刷新目标</button>
      {target&&<button type="button" className="primary-button"
        disabled={busy||loading||(!target.state&&(disabled||uncertain||(mode==="localized"&&!title?.trim())))}
        onClick={()=>void submit()}>{busy?"处理中…":target.state?"读取官方结果":"确认刊登"}</button>}
    </div>
  </div>;
}
