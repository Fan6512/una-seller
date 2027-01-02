import { useConfirmation } from "./uiInteractions";
import { ProductPagination, lastProductPageOffset, validProductTotal } from "./ProductPagination";
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { createProductDraftStore } from "./productDraftStore";
import SizeCharts,{type ChartState} from "./SizeCharts";
import CopyImageWall from "./CopyImageWall";
import {AssetPicture} from "./CopyImageWall";
import { ProductImage } from "./ProductImage";
import { Dialog, SegmentedControl } from "./uiInteractions";
import { Button, Checkbox } from "./ui";
import { useStoreSitePreferences } from "./StoreSitePreferences";
import { isStoreSiteVisible } from "./storeSiteVisibility";
import SourceProductLink from "./SourceProductMaterials";
import { marketplaceSiteLabel, siteName } from "./marketplaceLabels";
import { PublicationOwner,publicationReceipts } from "./publicationReceipts";
import { sendApprovedPictureSteps } from "./approvedPictureSteps";
import { authLifetime } from "./auth";
import { editCopyImages, importCollectedImages } from "./ownProducts";
import {imageReasonLabel, type CopyImageEdit, type CopyImageState } from "./copyImageModel";
import type { CopyTaskStore } from "./copyTaskStore";
import ListingFieldsEditor from "./ListingFieldsEditor";
import { initialListingFields,isPlainListingText,listingTextCount,validateDraftListingFields,type ListingFields } from "./listingFields";
import { formatMoney } from "./collections";
import { publicationBatchReceipt, validPublicationBatchReceipt, type PublicationBatchReceipt, queuePublication, setProductArchive, getOwnProduct, getOwnProductPage, updateOwnProduct, OWN_PRODUCT_PAGE_SIZE, ProductRequestError, type OwnProduct, type OwnProductSummary } from "./ownProducts";
import { storePublicationRules,type PublicationRules,confirmPublication, getPublicationTargets, uploadPublicationPictures, type PictureTarget, publicationRejectionReason, type ProductPublicationTarget, type ProductPublicationRecord } from "./ownProducts";
import { publicationTargetKey, publicationRecordLabel } from "./publicationRecords";
import { getTitlePreferenceSnapshot,reloadTitlePreference,useTitlePreference,type SiteTitleMode } from "./titleModePreference";
import { formatOwnProductAddedAt, resolveOwnProductDateRange, type OwnProductDatePreset, type OwnProductSort } from "./productDateFilters";
import { emptyProductPageFallback, saveFailureMessage, saveNeedsReadback, WORKBENCH_SAVE_TIMEOUT_MS } from "./workbenchRules";
import { useWorkbenchSplit, WorkbenchSplitter, WorkbenchViewControls } from "./workbenchSplit";
import { workbenchGridTemplateColumns } from "./workbenchSplitLayout";
import { effectiveWorkbenchView } from "./workbenchPresentation";
import { WorkbenchSaveBar, handleWorkbenchSaveKey } from "./WorkbenchSaveBar";
import { handleProductShortcut, readProductShortcuts } from "./productEditorShortcuts";
import type { WorkbenchLeaveRequest, WorkbenchSaveRegistration, WorkbenchSaveAction } from "./workbenchGuard";

type Editor = Pick<OwnProduct, "title" | "description" | "notes"> & { listing_fields: ListingFields };
const BLANK:Editor={title:"",description:"",notes:"",listing_fields:initialListingFields()};
const count=(value:string)=>Array.from(value).length;

export default function OwnProductsPage({ recovery, onViewRecords, onDirtyChange, onRegisterSave, onRequestLeave, initialSelectedId, onInitialSelectionHandled, copyTaskStore }: {
  recovery?: { record:ProductPublicationRecord; retry?:(revision:number)=>void; busy:boolean; lock:(busy:boolean)=>void };
  onViewRecords?: () => void;
  onDirtyChange?: (dirty:boolean)=>void; onRegisterSave: WorkbenchSaveRegistration; onRequestLeave: WorkbenchLeaveRequest;
  initialSelectedId?: string | null; onInitialSelectionHandled?: () => void; copyTaskStore?:CopyTaskStore;
}) {
  const ask = useConfirmation();
  const [query,setQuery]=useState("");
  const shortcutOwner=useContext(PublicationOwner);
  const productShortcuts=useMemo(()=>readProductShortcuts(shortcutOwner),[shortcutOwner]);
  const heldShortcuts=useRef(new Set<string>());
  const [queryDraft,setQueryDraft]=useState("");
  const [composing,setComposing]=useState(false);
  const [datePreset,setDatePreset]=useState<OwnProductDatePreset>("all");
  const [customFrom,setCustomFrom]=useState("");
  const [customTo,setCustomTo]=useState("");
  const [sortOrder,setSortOrder]=useState<OwnProductSort>("created_at_desc");
  const [trash,setTrash]=useState(false);
  const [queue,setQueue] = useState<QueueItem[]>([]);
  const [checked,setChecked]=useState<string[]>([]);
  const [archiveBusy,setArchiveBusy]=useState(false);
  const [archiveNeedsReadback,setArchiveNeedsReadback]=useState(false);
  const [publicationBusy,setPublicationBusy]=useState(false);
  const publicationInFlight=useRef(false);
  const isArchiving=useRef(false);
  const [archiveMessage,setArchiveMessage]=useState("");
  const [offset,setOffset]=useState(0);
  const [reload,setReload]=useState(0);
  const [items,setItems]=useState<OwnProductSummary[]>([]);
  const [hasMore,setHasMore]=useState(false);
  const [total,setTotal]=useState<number|null>(null);
  const [loading,setLoading]=useState(true);
  const [listError,setListError]=useState("");
  const [selected,setSelected]=useState<string|null>(null);
  const pendingInitialSelection=useRef<string|null>(initialSelectedId??null);
  const [product,setProduct]=useState<OwnProduct|null>(null);
  const [sourceLanguage,setSourceLanguage]=useState<""|"en"|"es"|"pt">("");
  useEffect(()=>setSourceLanguage(""),[product?.id]);
  const [detailError,setDetailError]=useState("");
  const [detailLoading,setDetailLoading]=useState(false);
  const [store]=useState(()=>createProductDraftStore(BLANK));
  const fields=useSyncExternalStore(store.subscribeBase,store.getBaseSnapshot);
  const dirty=useSyncExternalStore(store.subscribeDirty,store.getDirty);
  const saveInFlight=useRef(false);
  const [saving,setSaving]=useState(false);
  const [imageBusy,setImageBusy]=useState(false);
  const mutation=useRef(false);
  const selectedRef=useRef<string|null>(null);
  useLayoutEffect(()=>{selectedRef.current=selected;return()=>{selectedRef.current=null;};},[selected]);
  const [status,setStatus]=useState("");
  const [unknown,setUnknown]=useState(false);
  const workspaceRef=useRef<HTMLDivElement>(null);
  const saveAction=useRef<WorkbenchSaveAction>(async()=>false);
  const split=useWorkbenchSplit("una-seller:workbench-split:products");
  useEffect(()=>{
    if(!initialSelectedId||isArchiving.current||publicationInFlight.current||store.getDirty())return;
    setQuery("");setQueryDraft("");setDatePreset("all");setCustomFrom("");setCustomTo("");
    pendingInitialSelection.current=initialSelectedId;
    setSortOrder("created_at_desc");setOffset(0);setSelected(initialSelectedId);
    if(!recovery)split.revealDetail();
    onInitialSelectionHandled?.();
  },[initialSelectedId,archiveBusy,publicationBusy,dirty]);
  const dateRange=resolveOwnProductDateRange(datePreset,customFrom,customTo);
  const invalidCustomRange=datePreset==="custom"&&!!customFrom&&!!customTo&&customFrom>customTo;
  useLayoutEffect(()=>onDirtyChange?.(dirty),[dirty,onDirtyChange]);
  useLayoutEffect(()=>()=>onDirtyChange?.(false),[onDirtyChange]);
  useEffect(()=>{
    if(composing||dirty||imageBusy||saving||archiveBusy||archiveNeedsReadback||publicationBusy)return;
    const normalized=queryDraft.trim();
    if(normalized===query)return;
    const timer=window.setTimeout(()=>{
       if(mutation.current||publicationInFlight.current||store.getDirty())return;
       pendingInitialSelection.current=null;
       setQuery(normalized);
      setOffset(0);
    },280);
    return ()=>window.clearTimeout(timer);
  },[queryDraft,composing,query,dirty,imageBusy,saving,archiveBusy,archiveNeedsReadback,publicationBusy]);
  useEffect(()=>{
    if(recovery)return;
    if(invalidCustomRange){
      setLoading(false);setListError("结束日期不能早于开始日期");setItems([]);setHasMore(false);setSelected(null);
      return;
    }
    const c=new AbortController();
    setLoading(true);setChecked([]);
    setTotal(null);
    setListError("");
    void getOwnProductPage(query,offset,c.signal,{
      trash,createdFrom:dateRange.createdFrom,createdTo:dateRange.createdTo,sort:sortOrder,
    }).then(page=>{
      if(c.signal.aborted)return;
      const count=validProductTotal(page.total);
      const previous=emptyProductPageFallback(offset,page.items.length,OWN_PRODUCT_PAGE_SIZE);
      if(previous!==null){setOffset(count===null?previous:lastProductPageOffset(count,OWN_PRODUCT_PAGE_SIZE));return;}
      setItems(page.items);setHasMore(page.hasMore);setTotal(count);setArchiveNeedsReadback(false);
      const requested=pendingInitialSelection.current;
      pendingInitialSelection.current=null;
      if(requested)setSelected(requested);
      else setSelected(prev=>page.items.some(p=>p.id===prev)?prev:null);
    }).catch(e=>{if(!c.signal.aborted){setListError(e instanceof Error?e.message:"产品箱读取失败");setItems([]);
      const requested=pendingInitialSelection.current;pendingInitialSelection.current=null;
      setSelected(prev=>prev===requested?prev:null);}})
      .finally(()=>{if(!c.signal.aborted)setLoading(false);});
    return ()=>c.abort();
  },[trash,query,offset,reload,dateRange.createdFrom,dateRange.createdTo,sortOrder,invalidCustomRange]);

  useEffect(()=>{
    if(!selected){setProduct(null);store.reset(BLANK);setDetailError("");setDetailLoading(false);return;}
    const c=new AbortController();setDetailLoading(true);setDetailError("");setStatus("");setUnknown(false);
    void getOwnProduct(selected,c.signal).then(p=>{
      if(c.signal.aborted)return;
      setProduct(p);if(p.archived){store.reset(BLANK);return;}
      store.reset({title:p.title,description:p.description,notes:p.notes,
        listing_fields:initialListingFields(p.listing_fields,p,p.title)});
    }).catch(e=>{if(!c.signal.aborted){setDetailError(e instanceof Error?e.message:"详情读取失败");setProduct(null);}})
      .finally(()=>{if(!c.signal.aborted)setDetailLoading(false);});
    return ()=>c.abort();
  },[selected,reload,store]);

  const changeSelection=(id:string)=>{
    if(mutation.current||publicationInFlight.current)return;
    if(id===selected){split.revealDetail();return;}
    onRequestLeave(()=>{if(mutation.current||publicationInFlight.current)return false;pendingInitialSelection.current=null;setSelected(id);split.revealDetail();},dirty);
  };
  const refresh=()=>{
    if(mutation.current||publicationInFlight.current)return;
    onRequestLeave(()=>{if(mutation.current||publicationInFlight.current)return false;setReload(n=>n+1);},dirty);
  };
  const moveProducts=async(rows:{id:string;revision?:number}[],archive:boolean)=>{
    if(!rows.length||rows.some(r=>!r.revision)||store.getDirty()||saving||imageBusy||mutation.current||publicationInFlight.current||
      loading||detailLoading||unknown||archiveNeedsReadback)return;
    if(!await ask(archive?"将选中的 "+rows.length+" 件商品移入回收站？不会下架商品或删除刊登记录。":"恢复选中的 "+rows.length+" 件商品？编号和编辑内容保持不变。", archive ? "移入回收站" : "恢复商品", archive))return;
    const lifetime=authLifetime();
    mutation.current=true;isArchiving.current=true;setArchiveBusy(true);setArchiveMessage("");
    try{
      const result=await setProductArchive(rows.map(r=>({id:r.id,expected_revision:r.revision!})),archive,AbortSignal.any([lifetime,AbortSignal.timeout(WORKBENCH_SAVE_TIMEOUT_MS)]));
      if(lifetime.aborted)return;
      // Some editor tools can finish an asynchronous callback. Never replace
      // a newly dirty session even after a successful lifecycle response.
      if(store.getDirty()){
        setArchiveNeedsReadback(true);setArchiveMessage("回收站操作已完成，但仍有本地未保存修改。请保留修改并重新加载核实。");return;
      }
      setArchiveMessage((archive?"已移入回收站：":"已恢复：")+result.changed+" 件");
      setChecked([]);if(rows.some(row=>row.id===selectedRef.current))setSelected(null);
      setReload(n=>n+1);
    }catch(e){if(!lifetime.aborted){
      setArchiveNeedsReadback(true);
      setArchiveMessage((e instanceof Error?e.message:"结果未确认")+"；请重新加载核实，不要重复操作。");
    }}
    finally{mutation.current=false;isArchiving.current=false;if(!lifetime.aborted)setArchiveBusy(false);}
  };
  const save=async():Promise<boolean>=>{
    const current=store.getSnapshot();
    if(!product||mutation.current||publicationInFlight.current||archiveNeedsReadback||saveInFlight.current||saving||unknown||!store.getDirty())return false;
    const currentValidation=count(current.description)>20000?"历史描述超过 20000 字符，请先在下方处理历史数据":
      count(current.notes)>5000?"整理备注不能超过 5000 字符":
      listingTextCount(current.title)>500?"商品标题不能超过 500 字符":
      validateDraftListingFields(current.listing_fields,product.listing_fields.titles);
    if(currentValidation)return false;
    mutation.current=true;saveInFlight.current=true;setSaving(true);setStatus("");
    try {
      const {product:next}=await updateOwnProduct(product.id,{...current,revision:product.revision},AbortSignal.any([authLifetime(),AbortSignal.timeout(WORKBENCH_SAVE_TIMEOUT_MS)]));
      setProduct(next);store.reset({title:next.title,description:next.description,notes:next.notes,
        listing_fields:initialListingFields(next.listing_fields,next,next.title)});
      // Product-library order is based on immutable created_at; editing must not move a card.
      setItems(old=>old.map(x=>x.id===next.id?{...x,revision:next.revision,title:next.title,updated_at:next.updated_at,
        main_asset_id:next.main_asset_id,main_image_url:next.managed_copy_images?null:next.listing_fields.images!==undefined
          ?next.listing_fields.images[0]?.url??null
          :next.images[0]?.url??null}:x));
      setStatus("已保存到产品箱，重启后可恢复");
      return true;
    } catch(e) {
      const message=saveFailureMessage(e)??(e instanceof Error?e.message:"保存失败");
      setStatus(message);
      // A timeout or 202 may have committed. Do not replay stale revision.
      const code=e instanceof ProductRequestError?e.status:undefined;
      if(saveNeedsReadback(code))setUnknown(true);
      return false;
    } finally {mutation.current=false;saveInFlight.current=false;setSaving(false);}
  };
  const changeImages=async(edit:CopyImageEdit|{action:"import";manual:boolean;expected_revision:number}):Promise<CopyImageState>=>{
    if(!product||product.archived||(edit.action==="import"?(!product.source_product_id||product.managed_copy_images):!product.managed_copy_images)||selectedRef.current!==product.id||mutation.current||publicationInFlight.current||archiveNeedsReadback||saving||unknown||store.getDirty()||
      edit.expected_revision!==product.revision)throw new Error("请先保存或重新读取商品资料");
    const id=product.id,lifetime=authLifetime();
    mutation.current=true;setImageBusy(true);setStatus("");
    let writeAccepted=false;
    try{
      const result=edit.action==="import"
        ?await importCollectedImages(id,edit.expected_revision,edit.manual,AbortSignal.any([lifetime,AbortSignal.timeout(125_000)]))
        :await editCopyImages(id,edit,AbortSignal.any([lifetime,AbortSignal.timeout(12_000)]));
      writeAccepted=true;
      const expected=edit.expected_revision+(edit.action==="confirm_review"?0:1);
      if(result.revision!==expected)throw new Error("图片编辑返回版本待核实");
      const next=await getOwnProduct(id,AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));
      if(next.id!==id||!next.managed_copy_images||next.revision!==result.revision)
        throw new Error("图片编辑后的商品版本待核实");
      if(selectedRef.current!==id||lifetime.aborted)throw new Error("当前商品已变化，请重新读取");
      store.reset({title:next.title,description:next.description,notes:next.notes,
        listing_fields:initialListingFields(next.listing_fields,next,next.title)});
      setProduct(next);
      setItems(old=>old.map(item=>item.id===id?{...item,revision:next.revision,updated_at:next.updated_at,
        main_asset_id:next.main_asset_id,main_image_url:null}:item));
      return result;
    }catch(e){
      const rejected=!writeAccepted&&e instanceof ProductRequestError&&e.status>=400&&e.status<500&&e.status!==401&&e.status!==408;
      const message=rejected?e.message+(e.status===409?"；请重新加载商品后继续。":""):"图片编辑结果待核实，请重新加载商品后继续。";
      if(selectedRef.current===id&&!lifetime.aborted){if(!rejected)setUnknown(true);setStatus(message);}
      throw new Error(message,{cause:e});
    }finally{
      if(!lifetime.aborted)for(const entry of copyTaskStore?.getEntries()??[])
        if(entry.product_id===id&&entry.task_id)copyTaskStore?.markStale(entry.task_id);
      mutation.current=false;setImageBusy(false);
    }
  };
  saveAction.current=save;
  useEffect(()=>{
    const invokeSave=()=>saveAction.current();
    onRegisterSave(invokeSave);
    return ()=>onRegisterSave(null);
  },[onRegisterSave]);
  const listingValidation=useSyncExternalStore(store.subscribe,()=>validateDraftListingFields(store.getSnapshot().listing_fields,product?.listing_fields.titles));
  const legacyDescriptionOversize = count(fields.description) > 20000;
  const validation = legacyDescriptionOversize ? "历史描述超过 20000 字符，请先在下方处理历史数据"
    : count(fields.notes) > 5000 ? "整理备注不能超过 5000 字符"
    : listingTextCount(fields.title) > 500 ? "商品标题不能超过 500 字符"
    : listingValidation;
  const aiProduct=useMemo(()=>product?{own_product_id:product.id,expected_revision:product.revision}:undefined,[product]);
  const valid = !validation;
  const lifecycleLocked=archiveBusy||publicationBusy;
  const recoveryLock=recovery?.lock;
  useLayoutEffect(()=>recoveryLock?.(saving||imageBusy),[recoveryLock,saving,imageBusy]);
  const importImages=async(manual:boolean)=>{
    if(!product||!await ask(manual
      ?"切换后将从空图片墙开始，需手动上传主图和 SKU 图片。原采集图片保留，不能自动切回。"
      :"将已保存的商品图和 SKU 配图原图存入私有图库，切换后使用图库图片刊登。原采集图片保留，不能自动切回。",
      manual?"手动建立图片墙":"导入采集原图"))return;
    try{
      await changeImages({action:"import",manual,expected_revision:product.revision});
    }catch(error){
      if(selectedRef.current===product.id)setStatus(error instanceof Error?error.message:"请重新读取商品图片");
    }
  };
  const editorLocked=recovery?.busy||saving||unknown||imageBusy||lifecycleLocked||archiveNeedsReadback;
  const listLocked=dirty||imageBusy||saving||lifecycleLocked;
  const mayMove=!(listLocked||archiveNeedsReadback||unknown||loading||detailLoading);
  const publicationMutation=(start:boolean)=>{
    if(start&&(mutation.current||publicationInFlight.current||archiveNeedsReadback))return false;
    publicationInFlight.current=start;setPublicationBusy(start);return true;
  };
  const listAction=()=>!mutation.current&&!publicationInFlight.current;
  if(queue.length>0) return <PublicationQueue items={queue} onMutation={publicationMutation}
      close={submitted=>{setQueue([]);if(submitted) refresh();}}
      viewRecords={()=>{setQueue([]);onViewRecords?.();}}
      edit={id=>{setQueue([]);changeSelection(id);setReload(n=>n+1);}}/>;
  return <>
    {!recovery&&<WorkbenchViewControls view={split.view} onChange={v=>{if(listAction())split.setView(v);}} detailAvailable={selected!==null&&!listError} />}
    <div ref={workspaceRef} className={recovery?"history-editor":"workspace"} data-workbench-view={effectiveWorkbenchView(split.view,selected!==null&&!listError)}
    style={{gridTemplateColumns:workbenchGridTemplateColumns(split.ratio,275,300),columnGap:0,rowGap:0}}>
    {!recovery&&<><section className="list-pane" aria-label="产品箱商品卡片">
      <div className="list-toolbar">
        <label className="search-box">
          <input type="search" placeholder={dirty?"请先保存商品再搜索":"搜索标题、产品编号或 UUID"} value={queryDraft} maxLength={200} readOnly={listLocked}
            onChange={e=>{if(listAction())setQueryDraft(e.target.value);}}
            onCompositionStart={()=>{if(listAction())setComposing(true);}}
            onCompositionEnd={e=>{setComposing(false);if(listAction())setQueryDraft(e.currentTarget.value);}}
            aria-label="搜索产品箱" />
        </label>
        <div className="product-list-filters">
          <label>查看<select value={trash?"trash":"active"} disabled={listLocked} onChange={e=>{if(!listAction())return;pendingInitialSelection.current=null;setTrash(e.target.value==="trash");setOffset(0);setSelected(null);setChecked([]);setArchiveMessage("");}}><option value="active">产品库</option><option value="trash">回收站</option></select></label>
          <label>加入产品库时间
            <select value={datePreset} disabled={listLocked} onChange={e=>{if(!listAction())return;pendingInitialSelection.current=null;setDatePreset(e.target.value as OwnProductDatePreset);setOffset(0);}}>
              <option value="all">全部时间</option>
              <option value="today">今天</option>
              <option value="7d">近7天</option>
              <option value="30d">近30天</option>
              <option value="custom">自定义日期</option>
            </select>
          </label>
          <label>排序
            <select value={sortOrder} disabled={listLocked} onChange={e=>{if(!listAction())return;pendingInitialSelection.current=null;setSortOrder(e.target.value as OwnProductSort);setOffset(0);}}>
              <option value="created_at_desc">最新加入</option>
              <option value="created_at_asc">最早加入</option>
            </select>
          </label>
          {datePreset==="custom"&&<div className="product-date-range">
            <label>开始日期<input type="date" value={customFrom} disabled={listLocked} onChange={e=>{if(!listAction())return;pendingInitialSelection.current=null;setCustomFrom(e.target.value);setOffset(0);}}/></label>
            <label>结束日期<input type="date" value={customTo} disabled={listLocked} onChange={e=>{if(!listAction())return;pendingInitialSelection.current=null;setCustomTo(e.target.value);setOffset(0);}}/></label>
          </div>}
        </div>
        {checked.length>0 && <div className="up-actions">
        {!trash && <Button size="compact" disabled={!mayMove} onClick={()=>{
          if(!listAction()||store.getDirty())return;
          setQueue(items.filter(x=>checked.includes(x.id)&&!x.archived).map(({id,title,product_number,revision})=>({id,title,product_number,revision})));
        }}>上传（{checked.length}）</Button>}
        <Button size="compact" variant="secondary" disabled={!mayMove} onClick={()=>void moveProducts(items.filter(x=>checked.includes(x.id)),!trash)}>{trash?"恢复":"移入回收站"}（{checked.length}）</Button>
        </div>}
        {archiveBusy&&<p role="status">正在处理回收站操作，请稍候。</p>}
        {archiveMessage&&<p role="status">{archiveMessage}</p>}
        {archiveNeedsReadback&&<button type="button" disabled={lifecycleLocked} onClick={refresh}>重新加载核实回收站</button>}
        {items.length>0&&!listError&&<div className="list-meta"><span>{loading?"读取中…":trash?"回收站":"已整理产品"}</span><span>{items.length} 件（当前页）</span></div>}
      </div>
      {listError?<p role="alert" className="workspace-feedback">{listError} <button type="button" disabled={lifecycleLocked} onClick={refresh}>重试</button></p>
        :loading&&!items.length?<div className="loading-state" role="status">正在加载{trash?"回收站":"产品箱"}…</div>
        :!items.length?<div className="empty-state"><h2>{trash?"回收站暂无商品":"产品箱暂无商品"}</h2>{!trash&&<p>在采集箱勾选整理好的商品，点击“通过并移入产品箱”。</p>}</div>
        :<div className="product-card-grid">
          {items.map(item=><article key={item.id} className={"product-card-tile "+(item.id===selected?"selected":"")}>
            {item.revision!==undefined&&<label><input aria-label={"选择 "+item.title} type="checkbox" checked={checked.includes(item.id)} disabled={!mayMove} onChange={e=>{if(!listAction())return;setChecked(old=>e.target.checked?[...old,item.id]:old.filter(x=>x!==item.id));}}/>选择</label>}
            <button type="button" disabled={lifecycleLocked} onClick={()=>changeSelection(item.id)} aria-label={"打开产品箱商品 "+item.title}>
              {item.main_asset_id?<AssetPicture key={item.main_asset_id} slot={{state:"ready",asset_id:item.main_asset_id}} label={item.title} size={200}/>:<ProductImage src={item.main_image_url} alt={item.title} placeholder={<span className="image-fallback">暂无图片</span>} />}
              <strong title={item.title}>{item.title}</strong>{item.product_number&&<small>产品编号 {item.product_number}</small>}
              <small>来源参考价：{formatMoney(item.price,item.currency)}</small>
              <small className="product-added-date">加入：{formatOwnProductAddedAt(item.created_at)} 北京时间</small>
            </button>
          </article>)}
        </div>}
      {(items.length>0||offset>0||hasMore||(total!==null&&total>0))&&<ProductPagination offset={offset} pageSize={OWN_PRODUCT_PAGE_SIZE} total={listError?null:total}
        hasMore={hasMore} disabled={loading||listLocked} onChange={value=>{if(!listAction())return;pendingInitialSelection.current=null;setOffset(value);}}/>}
    </section>
    <WorkbenchSplitter containerRef={workspaceRef} ratio={split.ratio} onRatioChange={split.update} onCommit={split.commit} /></>}
    <section className="detail-pane" aria-label="产品箱编辑详情">
      {detailError?<p className="workspace-feedback" role="alert">{detailError}<button disabled={lifecycleLocked} onClick={refresh}>重新加载</button></p>
        :detailLoading?<div className="loading-state">正在加载详情…</div>
        :!product?<div className="empty-state">选择商品查看与编辑</div>
        :product.archived?<div className="empty-state"><h2>此商品已移入回收站</h2><p>{product.title} · 产品编号 {product.product_number}</p><button disabled={!mayMove} onClick={()=>void moveProducts([product],false)}>恢复原商品</button></div>
        :<div className="product-detail own-product-editor"
          onKeyDown={event=>handleProductShortcut(event,productShortcuts,Boolean(editorLocked)||authLifetime().aborted,heldShortcuts.current)}
          onKeyUp={event=>heldShortcuts.current.delete(event.key)}
          onBlur={event=>{if(!(event.relatedTarget instanceof Node)||!event.currentTarget.contains(event.relatedTarget))heldShortcuts.current.clear();}}>
          <div className="detail-toolbar"><span className="detail-eyebrow">产品箱 · 独立商品草稿 {product.product_number&&" · "+product.product_number}</span>
            {product.product_number&&<button type="button" disabled={lifecycleLocked} onClick={()=>{if(!listAction())return;void (navigator.clipboard?.writeText(product.product_number!)??Promise.reject()).then(()=>setArchiveMessage("已复制产品编号"),()=>setArchiveMessage("请手动复制产品编号："+product.product_number));}}>复制编号</button>}
            {!recovery&&product.product_number&&<button type="button" disabled={!mayMove} onClick={()=>void moveProducts([product],true)}>移入回收站</button>}
            <button className="refresh-button" type="button" disabled={lifecycleLocked} onClick={refresh}>重新加载</button></div>
          <div className="own-product-preview">
            {product.main_asset_id?<AssetPicture key={product.main_asset_id} slot={{state:"ready",asset_id:product.main_asset_id}} label={fields.title} size={600}/>:product.managed_copy_images?<span>暂无图片</span>:<ProductImage src={fields.listing_fields.images?.[0]?.url} alt={fields.title} eager retryable onRetry={refresh} placeholder={<span>暂无图片</span>} />}
            <div>{!product.source_product_id&&product.collected_source_materials?.provenance!=="promotion_snapshot"&&<strong>{product.source_title}</strong>}<small><SourceProductLink url={product.source_url} label={siteName(product.source_platform, product.source_site)}/></small>
              {(product.source_product_id||product.collected_source_materials?.provenance==="promotion_snapshot")&&product.category&&<small>采集来源类目：{product.category}（非目标刊登类目）</small>}
              <small>来源参考价：{formatMoney(product.published_listing_source?.source_price??product.price,product.published_listing_source?.source_currency??product.currency)}</small>
              {product.published_listing_source&&<details><summary>已刊登来源与待完善资料</summary>
                <small>刊登 {product.published_listing_source.listing_id} · {product.published_listing_source.site_id} · {product.published_listing_source.logistic_type}</small>
                <small>店铺 {product.published_listing_source.store_name||product.published_listing_source.store_id} · 卖家 {product.published_listing_source.seller_id}</small>
                <small>同步时间：{product.published_listing_source.synced_at??"未记录"} · {product.published_listing_source.partial?"部分或历史快照":"同步快照"}</small>
                {product.published_listing_source.enriched_at&&<small>已按选定商品补读：{product.published_listing_source.enriched_at}（{product.published_listing_source.official_reads??0} 次）</small>}
                {product.published_listing_source.selected_up_only&&<small>仅导入选定 UP 规格，不代表整 Family 完整资料。</small>}
                <small>来源类目：{product.published_listing_source.source_category??"未获取"} · 来源库存：{product.published_listing_source.source_stock??"未获取"}（均非目标刊登资料）</small>
                <small>待核实：{product.published_listing_source.missing.map(code=>({
                   title:"标题",title_language:"标题语言",description:"描述",description_language:"描述语言",
                   category:"CBT 类目",attributes:"属性",pictures:"来源图片",independent_images:"独立刊登图片",variants:"规格",package:"包装尺寸或重量",price:"来源价格或货币",variant_pictures:"部分规格图片",source_read_limited:"官方补读有缺项"
                 } as Record<string,string>)[code]??code).join("、")||"无快照缺项"}。缺失资料可先保存，刊登时校验。</small>
                <small>来源图片：{product.published_listing_source.source_images.length} 张（已进入普通草稿图片墙，可编辑；目标店铺图片审批请在准备刊登中核对）</small>
                <small>原始描述：{product.published_listing_source.source_description||"未获取"}</small>
                <label>原文使用语言<select aria-label="来源原文语言" value={sourceLanguage}
                   onChange={e=>{if(listAction()&&!archiveNeedsReadback)setSourceLanguage(e.target.value as typeof sourceLanguage);}} disabled={editorLocked}>
                    <option value="">请选择实际语言</option><option value="en">英文</option><option value="es">西语</option><option value="pt">葡语</option>
                  </select></label>
                <button type="button" disabled={!sourceLanguage||!product.source_title||editorLocked||!!(sourceLanguage&&fields.listing_fields.titles[sourceLanguage])}
                   onClick={()=>{if(!listAction()||archiveNeedsReadback)return;const lang=sourceLanguage;if(lang)store.updateBase(v=>({...v,listing_fields:{...v.listing_fields,titles:{...v.listing_fields.titles,[lang]:product.source_title}}}));}}>采用原始标题</button>
                <button type="button" disabled={!sourceLanguage||!product.published_listing_source.source_description||editorLocked||!!(sourceLanguage&&fields.listing_fields.descriptions?.[sourceLanguage])}
                   onClick={()=>{if(!listAction()||archiveNeedsReadback)return;const lang=sourceLanguage;const value=product.published_listing_source?.source_description;if(lang&&value)store.updateBase(v=>({...v,listing_fields:{...v.listing_fields,descriptions:{en:"",es:"",pt:"",...v.listing_fields.descriptions,[lang]:value}}}));}}>采用原始描述</button>
              </details>}</div>
          </div>
          <div className="working-draft" inert={lifecycleLocked} onKeyDown={event=>handleWorkbenchSaveKey(event,()=>void save(),!dirty||!valid||editorLocked)}>
            {product.collected_source_materials?.provenance==="promotion_snapshot" &&
              ((product.collected_source_materials.description &&
                (listingTextCount(product.collected_source_materials.description)>20000||!isPlainListingText(product.collected_source_materials.description))&&
                !Object.values(product.listing_fields.descriptions??{}).some(text=>text.trim())) ||
              ((product.collected_source_materials.bullet_points.length>20||
                product.collected_source_materials.bullet_points.some(point=>listingTextCount(point)>500||!isPlainListingText(point)))&&
                !product.listing_fields.bullet_points?.length))&&<p className="listing-fields-note" role="status">部分来源文案超出编辑规范，原文已保留，未自动填入。请通过来源链接核对后整理。</p>}
            <ListingFieldsEditor key={product.id} store={store} disabled={editorLocked}
              aiProduct={aiProduct} aiSaved={product.listing_fields} productBox productShortcuts={productShortcuts}
              imageSetup={product.source_product_id&&!product.managed_copy_images&&!product.archived&&<div className="listing-fields-note">
              <button type="button" disabled={dirty||editorLocked} onClick={()=>void importImages(false)}>导入采集原图</button>
              <button type="button" disabled={dirty||editorLocked} onClick={()=>void importImages(true)}>手动建立图片墙</button>
              <span role="status">{imageBusy?"正在建立图片墙…":dirty?"请先保存商品资料":"图片链接不可用时，可手动上传原图。"}</span>
            </div>}
              renderManagedImages={product.managed_copy_images?active=><CopyImageWall key={product.id} product={product} active={active}
                disabled={dirty||editorLocked} busy={imageBusy} onEdit={changeImages}/>:undefined}/>
            {legacyDescriptionOversize&&<details className="listing-fields-note">
               <summary>历史描述过长 · 查看及处理（非刊登描述）</summary>
               <textarea readOnly rows={4} value={fields.description} aria-label="超长历史描述，只读"/>
               <p>请先复制需要保留的历史文本。清空仅修改本地工作稿，保存后才写入；正常历史描述不会显示或被删除。</p>
               <button type="button" disabled={editorLocked} onClick={async ()=>{
                 if(listAction()&&!archiveNeedsReadback&&await ask("确认清空超长历史描述？正式多语言商品描述不受影响。", "清空历史描述", true))store.updateBase(v=>({...v,description:""}));
               }}>清空超长历史描述</button>
             </details>}
             <label>内部整理备注<textarea rows={4} value={fields.notes} onChange={e=>{if(listAction()&&!archiveNeedsReadback)store.updateBase(v=>({...v,notes:e.target.value}));}} disabled={editorLocked}/><small>{count(fields.notes)} / 5000</small></label>
            {validation && <p className="working-draft-error" role="alert">{validation}</p>}
            {status&&<p role="status" className="workspace-feedback">{status}</p>}
            {unknown&&<p role="alert">保存结果未知，请使用“重新加载”核实，勿重复提交。</p>}
            <WorkbenchSaveBar status={unknown?"保存状态待核实":dirty?"有未保存修改":"已保存"}
              label="保存产品" shortcut={productShortcuts.save} saving={saving} disabled={!dirty||!valid||editorLocked} onSave={()=>void save()}/>
          </div>
          {recovery?<div className="detail-toolbar">
            <span>产品库版本 {product.revision} · 保存修改不会自动更新已成功站点</span>
            {recovery.retry&&<Button disabled={dirty||editorLocked||
              (recovery.record.state==="confirmed_not_created"&&product.revision<=recovery.record.product_revision)}
              onClick={()=>recovery.retry?.(product.revision)}>重新刊登至 {recovery.record.site_id}</Button>}
          </div>:
            <ProductPublication key={product.id+":"+product.revision} product={product} disabled={dirty||editorLocked} suspended={archiveBusy||archiveNeedsReadback} onMutation={publicationMutation} />}
          <p className="listing-fields-note">来源图片、原价格及原始规格始终保留在源快照中；上方编辑区修改的是你自己的产品数据。</p>
        </div>}
    </section>
  </div></>;
}

type RoundOverrides={stockOn:boolean;stock:string;brandOn:boolean;brand:string;warranty:""|"none"|"seller"|"factory";warrantyDays:string};
const initialOverrides:RoundOverrides={stockOn:false,stock:"",brandOn:false,brand:"",warranty:"",warrantyDays:""};
type RuleDraft={data:PublicationRules;dirty:boolean};
function usePublicationOptions(){
  const [charts,setCharts]=useState<Record<string,ChartState>>({});
  const {accountEpoch}=useTitlePreference();
  const [round,setRound]=useState({accountEpoch,values:initialOverrides});
  const overrides=round.accountEpoch===accountEpoch?round.values:initialOverrides;
  const setOverrides=(values:RoundOverrides)=>setRound({accountEpoch,values});
  const [drafts,setDrafts]=useState<Record<string,RuleDraft>>({});
  return {overrides,setOverrides,drafts,setDrafts,charts,setCharts};
}

function PublicationOptions({draft,update,save,reload,locked,error,options}:{
  draft?:RuleDraft;update:(data:PublicationRules)=>void;save:()=>void;reload:()=>void;
  locked:boolean;error:string;options:ReturnType<typeof usePublicationOptions>;
}){
  const {overrides:o,setOverrides}=options;
  const rules=draft?.data.rules;
  const change=(patch:Partial<PublicationRules["rules"]>)=>{
    if(draft)update({...draft.data,rules:{...draft.data.rules,...patch}});
  };
  const [language,setLanguage]=useState<"en"|"pt"|"es">("en");
  const affixes=(key:"title"|typeof language)=>{
    if(!rules)return null;
    const a=rules[key];
    return <div className="up-rule-pair">{(["prefix","suffix"] as const).map(side=>{
      const flag=side==="prefix"?"prefix_on":"suffix_on";
      const label=(key==="title"?"标题":"描述")+(side==="prefix"?"前缀":"后缀");
      const props={"aria-label":label,value:a[side],disabled:locked||!a[flag],
        onChange:(e:React.ChangeEvent<HTMLInputElement|HTMLTextAreaElement>)=>change({[key]:{...a,[side]:e.target.value}})};
      return <div key={side}>
        <Checkbox label={label} checked={a[flag]} disabled={locked} onChange={e=>change({[key]:{...a,[flag]:e.target.checked}})}/>
        {key==="title"?<input {...props} maxLength={60}/>:<textarea {...props} rows={2} maxLength={1000}/>}
      </div>;
    })}</div>;
  };
  return <div className="up-rules">
    <strong>本轮刊登 · 切店保留</strong>
    <div className="up-rule-pair">
      <div><Checkbox label="强制替换库存" disabled={locked} checked={o.stockOn} onChange={e=>setOverrides({...o,stockOn:e.target.checked})}/>
        <input aria-label="每个变体库存" inputMode="numeric" placeholder="每个变体的库存" disabled={locked||!o.stockOn} value={o.stock} onChange={e=>setOverrides({...o,stock:e.target.value})}/></div>
      <div><Checkbox label="强制替换品牌" disabled={locked} checked={o.brandOn} onChange={e=>setOverrides({...o,brandOn:e.target.checked})}/>
        <input aria-label="替换品牌" maxLength={255} placeholder="商品真实品牌" disabled={locked||!o.brandOn} value={o.brand} onChange={e=>setOverrides({...o,brand:e.target.value})}/></div>
    </div>
    <div className="up-rule-pair">
      <label>保修类型
        <select value={o.warranty} disabled={locked} onChange={e=>setOverrides({...o,warranty:e.target.value as RoundOverrides["warranty"],warrantyDays:(e.target.value==="seller"||e.target.value==="factory")?o.warrantyDays:""})}>
          <option value="">由平台决定</option>
          <option value="none">无保修</option>
          <option value="seller">卖家保修</option>
          <option value="factory">厂家保修</option>
        </select>
      </label>
      {(o.warranty==="seller"||o.warranty==="factory")&&<label>保修天数
        <input inputMode="numeric" disabled={locked} value={o.warrantyDays} onChange={e=>setOverrides({...o,warrantyDays:e.target.value})}/>
      </label>}
    </div>
    <p>保修类型和期限用于新建商品。追加站点时请选择「由平台决定」。</p>
    <strong>店铺文案规则</strong>
    {rules&&<>
      {affixes("title")}
      <p>标题用于整个家族，请勿加入颜色、尺码等变体差异或无意义字符。</p>
      <div className="up-actions">
        <Checkbox label="替换指定词语" disabled={locked} checked={rules.replace} onChange={e=>change({replace:e.target.checked})}/>
        <Checkbox label="只替换标题" disabled={locked||!rules.replace} checked={rules.title_only} onChange={e=>change({title_only:e.target.checked})}/>
      </div>
      <div className="up-rule-pair">
        <input aria-label="原词" placeholder="原词，区分大小写" disabled={locked||!rules.replace} maxLength={60} value={rules.find} onChange={e=>change({find:e.target.value})}/>
        <input aria-label="替换为" placeholder="替换为，留空则删除" disabled={locked||!rules.replace} maxLength={60} value={rules.with} onChange={e=>change({with:e.target.value})}/>
      </div>
      <SegmentedControl label="描述语言" value={language} items={[{id:"en",label:"英语"},{id:"es",label:"西班牙语"},{id:"pt",label:"葡萄牙语"}]}
        onChange={next=>{if(next==="en"||next==="es"||next==="pt")setLanguage(next);}}/>
      {affixes(language)}
      <p>先替换原文，再添加前后缀。仅处理实际提交的语言，不修改产品库。</p>
      <Button variant="secondary" disabled={locked||!draft?.dirty} onClick={save}>保存店铺规则</Button>
      {draft?.dirty&&<span role="status"> 未保存，保存后可刊登</span>}
    </>}
    {!draft&&!error&&<p role="status">正在读取店铺规则…</p>}
    {error&&<p role="alert">{error}</p>}
    {(draft||error)&&<Button variant="ghost" disabled={locked} onClick={reload}>{draft?.dirty?"放弃修改并重新读取":"重新读取规则"}</Button>}
  </div>;
}

export function publicationCopyPreview(fields:OwnProduct["listing_fields"],r:PublicationRules["rules"]|undefined,mode:SiteTitleMode|null,chartSites:string[]) {
  const preview=(text:string|undefined,key:"title"|"en"|"es"|"pt")=>{
    if(!text?.trim()||!r)return text??"";
    let base=r.replace&&r.find&&(key==="title"||!r.title_only)?text.split(r.find).join(r.with):text;
    if(!base.trim())return "";
    const a=r[key],sep=key==="title"?" ":"\n";
    if(a.prefix_on)base=a.prefix.trim()+sep+base.trim();
    if(a.suffix_on)base=base.trim()+sep+a.suffix.trim();
    return base;
  };
  const languages=new Set<"en"|"es"|"pt">(["en"]);
  if(mode==="localized")for(const id of chartSites)languages.add(id==="MLB"?"pt":"es");
  return [...languages].map(lang=>{
    const title=preview(fields.titles?.[lang],"title"),description=preview(fields.descriptions?.[lang],lang);
    return {lang,title,description,titleCount:Array.from(title).length,descriptionCount:Array.from(description).length};
  });
}

export function canReleasePublicationReceipt(result:PublicationBatchReceipt,id:string,store:string,product:string,sites:string[],revision:number):boolean {
  if(!validPublicationBatchReceipt(result,id))return false;
  if(result.status==="sealed")return result.jobs.length===0;
  if(result.status!=="registered"||result.store_id!==store||!sites.length||new Set(sites).size!==sites.length)return false;
  const exact=result.jobs.filter(j=>j.product_id===product);
  if(!result.admitted_product_ids.includes(product))return !exact.length&&result.admitted_product_ids.length>0;
  if(!exact.length||exact.some(j=>j.store_id!==store||j.batch_id!==id||!sites.includes(j.site_id))||
      new Set(exact.map(j=>j.site_id)).size!==exact.length)return false;
  // The endpoint covers all actual persisted targets. Requested targets omitted
  // during atomic admission are not extrapolated from a paginated list.
  // retry=-1 means the server currently permits a *new explicit approval*,
  // not a replay of this UUID or permission inferred from the client.
  return exact.every(j=>j.done===true&&j.revision===revision&&(j.state==="success"||
    ((j.state==="not_submitted"||j.state==="confirmed_not_created")&&j.retry===-1)));
}

function publicationReceiptFailureMessage(error:unknown):string {
  if(error instanceof ProductRequestError) {
    if(error.code==="PUBLICATION_RECEIPT_ACCESS_UNAVAILABLE")return "服务当前无法安全核实原批次，请联系管理员检查服务配置；不会重复提交。";
    if(error.code==="PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE")return "服务版本或数据库结构未就绪，请联系管理员核对统一升级；不会重复提交。";
  }
  return "未能核实原批次，请查看刊登记录；不会重复提交。";
}

export function ProductPublication({product,disabled,suspended=false,onMutation,retry,complete,scope}: {scope?:UploadScope;retry?:ProductPublicationRecord;complete?:(message:string|Record<string,string>)=>void;product:OwnProduct;disabled:boolean;suspended?:boolean;onMutation?:(start:boolean)=>boolean}) {
  const ask = useConfirmation();
  const [open,setOpen]=useState(Boolean(complete));
  const [pictures,setPictures]=useState<PictureTarget[]>([]);
  const [issues,setIssues]=useState<string[]>([]);
  const [pictureMessage,setPictureMessage]=useState("");
  const [targets,setTargets]=useState<ProductPublicationTarget[]>([]);
  const [records,setRecords]=useState<ProductPublicationRecord[]>([]);
  const [selection,setSelection]=useState("");
  const preference=useTitlePreference();
  const [manualMode,setManualMode]=useState<{accountEpoch:number;mode:SiteTitleMode}|null>(null);
  // An explicit per-publication override is not a cloud setting. It survives
  // a readback for this account but never crosses an account replacement.
  const selectedMode=manualMode?.accountEpoch===preference.accountEpoch?manualMode.mode:null;
  const mode=selectedMode??(preference.phase==="ready"?preference.mode:null);
  const [loading,setLoading]=useState(false);
  const [busy,setBusy]=useState(false);
  const [removedSites,setRemovedSites]=useState<string[]>([]);
  const [loadMessage,setLoadMessage]=useState("");
  const [messages,setMessages]=useState<Record<string,string>>({});
  const [refresh,setRefresh]=useState(0);
  const [results,setResults]=useState<Record<string,Awaited<ReturnType<typeof confirmPublication>>|null>>({});
  const receipts=publicationReceipts(useContext(PublicationOwner),authLifetime());
  const [staleRevision,setStaleRevision]=useState(false);
  const key=(target: ProductPublicationTarget)=>publicationTargetKey(target.store_id,target.site_id);
  const visibility=useStoreSitePreferences();
  const batch=scope?.batch;
  const visible=visibility.ready && !visibility.loadError
    ? (batch?.targets??targets).filter(t=>isStoreSiteVisible(visibility.hidden,t.store_id,t.site_id)) : [];
  const stores=new Map(visible.map(t=>[t.store_id,t.store_name]));
  const destination=scope?.destination;
  const sites=visible.filter(t=>t.store_id===destination?.store);
  const target=destination
    ? sites.find(t=>!(batch&&scope?.outcome) && !staleRevision && destination.sites.every(id=>sites.some(s=>s.site_id===id)) && t.site_id===destination.sites[0])
    : visible.find(t=>key(t)===selection);
  const localOptions=usePublicationOptions();
  const options=scope?.options??localOptions;
  const {drafts,setDrafts,overrides}=options;
  const store=destination?(stores.has(destination.store)?destination.store:""):(!target?.state&&target?.store_id)||"";
  const rulesKey=JSON.stringify([preference.accountEpoch,store]);
  const draft=drafts[rulesKey];
  const [ruleError,setRuleError]=useState({key:"",message:""});
  const [reloadRules,setReloadRules]=useState(0);
  const ruleMessage=ruleError.key===rulesKey?ruleError.message:"";
  const ruleFailure=(err:unknown)=>setRuleError({key:rulesKey,message:err instanceof Error?err.message:"无法确认店铺规则"});
  useEffect(()=>{
    if(!store||draft)return;
    const controller=new AbortController();
    const life=authLifetime();
    setRuleError({key:rulesKey,message:""});
    void storePublicationRules(store,AbortSignal.any([life,controller.signal,AbortSignal.timeout(15000)])).then(data=>{
      if(!life.aborted&&!controller.signal.aborted)setDrafts(old=>({...old,[rulesKey]:{data,dirty:false}}));
    }).catch(err=>{if(!life.aborted&&!controller.signal.aborted)ruleFailure(err);});
    return ()=>controller.abort();
  },[rulesKey,reloadRules,!!draft]);
  const saveRules=async()=>{
    if(!draft?.dirty||busy||suspended||onMutation&&!onMutation(true))return;
    setBusy(true);
    try{
      const data=await storePublicationRules(store,AbortSignal.any([authLifetime(),AbortSignal.timeout(15000)]),draft.data);
      setDrafts(old=>({...old,[rulesKey]:{data,dirty:false}}));
      setRuleError({key:rulesKey,message:""});
    }catch(err){ruleFailure(err);}
    finally{setBusy(false);onMutation?.(false);}
  };
  const overrideError=overrides.stockOn&&(!/^\d+$/.test(overrides.stock)||Number(overrides.stock)>2147483647)
    ?"请填写 0 至 2147483647 的整数库存":overrides.brandOn&&!overrides.brand.trim()?"请填写真实品牌":
    (overrides.warranty==="seller"||overrides.warranty==="factory")&&
    (!/^\d+$/.test(overrides.warrantyDays)||Number(overrides.warrantyDays)<1||Number(overrides.warrantyDays)>36500)
    ?"保修期限须为 1 至 36500 天的整数":"";
  const brand=overrides.brandOn?overrides.brand.trim():undefined;
  const chartKey=JSON.stringify([rulesKey,product.id,product.revision,brand]);
  const chartState=options.charts[chartKey]??{};
  const chartSites=destination?.sites??(target?[target.site_id]:[]);
  const chart=chartState.selection;
  const table=chartState.catalog?.charts.find(c=>c.id===chart?.id);
  const variants=product.listing_fields.variants;
  const invalidChart=chart&&(variants?.length?variants.map(v=>v.variant_id):["single"]).some(key=>
    !key||!table?.rows?.some(r=>r.id===chart.rows[key]&&(!r.sites?.length||chartSites.every(s=>r.sites?.includes(s)))));
  const fields=product.listing_fields;
  const copy=publicationCopyPreview(fields,draft?.data.rules,mode,chartSites);
  const tooLong=copy.some(c=>c.titleCount>60||c.descriptionCount>20000);
  const queueKey=(id:string)=>JSON.stringify([id,destination?.store||target?.store_id||""]);
  const pendingStores=receipts.pendingStores(product.id);
  const chosenStore=destination?.store||target?.store_id||"";
  // The batch may have removed every currently approved target (e.g. all
  // successful). Keep recovery reachable even when the target select is empty.
  const [recoveryStore,setRecoveryStore]=useState("");
  const recoverStore=chosenStore|| (pendingStores.includes(recoveryStore)?recoveryStore:pendingStores[0])||"";
  const receiptKey=JSON.stringify([product.id,recoverStore]);
  const receipt=receipts.get(receiptKey);
  const [allowSeal,setAllowSeal]=useState("");
  const rulesBlocked=(!batch&&(!!invalidChart||!!chartState.draft||tooLong))||!draft||draft.dirty||!!ruleMessage||!!overrideError||(batch?batch.items.every(i=>!!receipts.get(queueKey(i.id))):!!receipt);
  const targetKey=target?key(target):"";
  const result=results[targetKey]??null;
  const message=messages[targetKey]||loadMessage;
  const queueStatus=scope?.outcome||(!batch||batch.items.every(i=>!!receipts.get(queueKey(i.id)))?receipt?.message:"");
  const siblingReserved=Boolean(target&&!target.state&&targets.some(t=>t.store_id===target.store_id&&t.site_id!==target.site_id&&t.state&&t.state!=="rejected"&&t.state!=="success"));
  useEffect(()=>{
    if(!open||batch)return;
    const controller=new AbortController();
    setLoading(true);
    setPictures([]);setIssues([]);
    void getPublicationTargets(product.id,controller.signal).then(({targets:next,records:history,picture_targets,draft_issues,copy_issues,product_revision})=>{
      if(controller.signal.aborted)return;
      if(product_revision!=null&&product_revision!==product.revision){
        setStaleRevision(true);setTargets([]);setSelection("");setLoadMessage("商品版本已变化，请重新加载商品再准备刊登。");return;
      }
      setIssues([...(draft_issues??[]),...(copy_issues??[]).map(imageReasonLabel)]);
      if(complete){
        if(retry){
          const latest=history?.find(r=>r.store_id===retry.store_id && r.site_id===retry.site_id && r.logistic_type==="remote");
          if(!latest || latest.request_id!==retry.request_id || latest.state!=="confirmed_not_created" ||
            !latest.scope_current || latest.parent_seller_id!==retry.parent_seller_id || latest.site_seller_id!==retry.site_seller_id){
            setTargets([]);setSelection("");setLoadMessage("原记录或店铺映射已变化，请重新查看刊登记录。");return;
          }
        }
        next=next.filter(t=>{
          if(t.state==="success"&&next.some(other=>other.store_id===t.store_id&&!other.state))return false;
          if(t.state)return !retry&&t.state!=="rejected";
          if(retry&&(t.store_id!==retry.store_id||t.site_id!==retry.site_id))return false;
          return !next.some(other=>other.store_id===t.store_id&&other.state&&other.state!=="rejected"&&other.state!=="success");
        });
      }
      const grants=(picture_targets??[]).filter(g=>!retry||(g.store_id===retry.store_id&&g.site_id===retry.site_id));
      setPictures(grants);
      if(!next.length&&!grants.length)setLoadMessage(current=>current||(product.managed_copy_images
          ?"暂无获批目标。请在图片页检查原图和规格图并完成来源复核，再核对当前版本的目标店铺图片审批。"
          :"暂无获批目标。请核对店铺权限及当前版本的图片审批，来源图片链接不能直接用于刊登。"));
      setTargets(next);
      setRecords(history??[]);
      // Historical records never unlock a locally uncertain request.
      setSelection(current=>next.some(t=>key(t)===current)?current:next[0]&&(!complete||retry)?key(next[0]):"");
    }).catch(e=>{
      if(!controller.signal.aborted){setTargets([]);setSelection("");setLoadMessage(e instanceof Error?e.message:"读取刊登目标失败");}
    }).finally(()=>{if(!controller.signal.aborted)setLoading(false);});
    return ()=>controller.abort();
  },[product.id,product.managed_copy_images,open,refresh]);
  const uploadScope=useRef<AbortController|null>(null);
  const pictureStop=useRef<AbortController|null>(null);
  const [uploadingPictures,setUploadingPictures]=useState(false);
  const [stoppingPictures,setStoppingPictures]=useState(false);
  useLayoutEffect(()=>{
    const ctl=new AbortController(); uploadScope.current=ctl;
    return ()=>ctl.abort();
  },[product.id,product.revision,open,suspended]);
  const upload=async(g:PictureTarget)=>{
    const page=uploadScope.current?.signal;
    if(!page||page.aborted||suspended||g.pending||pictureStop.current)return;
    const life=authLifetime();
    if(!await ask("将当前版本的已审批图片上传到 "+g.store_name+" · "+marketplaceSiteLabel(g.site_id)+"？上传后仍需单独确认刊登。","上传商品图片")||life.aborted||page.aborted||pictureStop.current)return;
    if(onMutation&&!onMutation(true))return;
    const stop=new AbortController();pictureStop.current=stop;
    setUploadingPictures(true);setStoppingPictures(false);
    setBusy(true);setPictureMessage("");setLoadMessage("");
    try{
      const requestScope=AbortSignal.any([life,page]);
      const sequenceScope=AbortSignal.any([requestScope,stop.signal]);
      // A manual stop only fences the next POST. The current request keeps its
      // own lifetime and deadline so its confirmed receipt can still arrive.
      const ready=await sendApprovedPictureSteps(g.remaining,sequenceScope,
        ()=>uploadPublicationPictures(product.id,product.revision,g.id,AbortSignal.any([requestScope,AbortSignal.timeout(55000)])),
        count=>setPictureMessage("已确认 "+count+" 张，正在继续。"));
      if(!sequenceScope.aborted)setPictureMessage(ready?"图片已就绪，请选择刊登目标。":"图片状态待核实，请刷新。");
    }catch(e){
      if(!life.aborted&&!page.aborted){
        setPictureMessage(stop.signal.aborted?"后续上传已停止；本次结果以回读为准。请重新确认剩余图片后再继续。"
          :e instanceof Error?e.message:"上传结果待核实，请刷新。");
      }
    }finally{
      if(!life.aborted&&!page.aborted){
        // Never unlock a stopped/unknown grant against an earlier GET response.
        setPictures([]);
        if(batch)batch.refresh();else {setLoading(true);setRefresh(n=>n+1);}
      }
      pictureStop.current=null;setUploadingPictures(false);setStoppingPictures(false);
      setBusy(false);onMutation?.(false);
    }
  };
  const submit=async()=>{
    if(suspended||!target||target.state==="rejected"||busy||loading||(!target.state&&(disabled||siblingReserved||staleRevision||!mode||rulesBlocked)))return;
    const life=authLifetime();
    const livePreference=getTitlePreferenceSnapshot();
    if(livePreference.accountEpoch!==preference.accountEpoch)return;
    if(!target.state&&!selectedMode&&(livePreference.phase!=="ready"||livePreference.mode!==mode))return;
    const createInput=target.state||!mode?undefined:{expected_revision:product.revision,title_mode:mode,rules_revision:draft.data.revision,
      stock_override:overrides.stockOn?Number(overrides.stock):undefined,
      brand_override:brand,
      warranty:overrides.warranty?{type:overrides.warranty,days:overrides.warranty==="none"?undefined:Number(overrides.warrantyDays)}:undefined};
    if(!scope&&!target.state&&!await ask("确认将“"+product.title+"”刊登到 "+target.store_name+" · "+marketplaceSiteLabel(target.site_id)+" / 自发货？", "刊登商品"))return;
    if(onMutation&&!onMutation(true))return;
    const selectedKey=key(target);
    setBusy(true);setLoadMessage("");
    setMessages(old=>({...old,[selectedKey]:""}));
    setResults(old=>({...old,[selectedKey]:null}));
    try{
      if(createInput){
        const batch_id=crypto.randomUUID();
        const planned=batch?batch.items.map(row=>{
          const size=options.charts[JSON.stringify([rulesKey,row.id,row.revision,brand])];
          return {product_id:row.id,expected_revision:row.revision,chart:size?.selection,draft:!!size?.draft};
        }):[{product_id:product.id,expected_revision:product.revision,chart,draft:!!chartState.draft}];
        if(planned.some(item=>item.draft&&!receipts.get(queueKey(item.product_id)))){
          setMessages(old=>({...old,[selectedKey]:"请完成或取消未保存的尺码表后再提交。"}));
          return;
        }
        let keys:string[];
        try{keys=await receipts.reserve(planned.map(row=>queueKey(row.product_id)),batch_id,chartSites);}
        catch(e){setLoadMessage("本次没有提交："+(e instanceof Error?e.message:"无法安全保存本机批次标记"));return;}
        if(life.aborted){
          for(const k of keys)receipts.drop(k,batch_id); // No POST has been started.
          return;
        }
        const items=planned.filter(row=>keys.includes(queueKey(row.product_id)));
        if(!items.length){setLoadMessage("已有原批次待核实，本次未新建任务。");return;}
        const settings={...createInput,expected_revision:undefined,store_id:target.store_id,site_ids:chartSites};
        const report=(message:string,track=true)=>{
          for(const k of keys){
            receipts.note(k,{id:batch_id,sites:[...chartSites],message});
          }
          if(batch)batch.report(message,planned.filter(r=>!keys.includes(queueKey(r.product_id))).map(r=>r.product_id));
          else if(complete&&track)complete(message);
          else{
            setRefresh(n=>n+1);
            setMessages(old=>({...old,[selectedKey]:message+"。请在刊登记录中查看。"}));
          }
        };
        try{
          const result=await queuePublication({batch_id,items,settings},AbortSignal.any([life,AbortSignal.timeout(15000)]));
          if(result.all_busy)report("已有商品正在刊登或待核实，本次未新建任务，请核实原批次",false);
          else report(result.all_skipped?"全部目标已刊登成功，已跳过；请核实原批次":"已提交后台 · "+batch_id.slice(0,8)+(result.busy?"，已跳过 "+result.busy+" 件正在刊登或待处理的商品，请查看原刊登记录":""));
        }catch(e){
          // HTTP status alone never proves a durable no-send receipt.
          const detail=e instanceof ProductRequestError?e.message.replace("missing required attribute ","缺少必填属性 "):"原请求未确认";
          report(detail+" · 批次 "+batch_id+" 待核实，请勿重发",false);
        }
        return;
      }
      const next=await confirmPublication(product.id,target,AbortSignal.any([authLifetime(),AbortSignal.timeout(65000)]));
      if(next.site_id!==target.site_id)throw new Error("刊登回执站点不匹配");
      if(next.state==="rejected")setStaleRevision(true);
      if(next.state==="not_submitted"||complete){
        const detail=next.state==="success"?"刊登成功":next.state==="not_submitted"?"刊登失败 · "+next.skip_reason:
          next.state==="site_failed"?"站点失败，请查看刊登记录":next.state==="rejected"?"未创建，需修正后再申请":
          next.state==="submitting"?"正在提交":"结果待核实，请勿重发";
        setMessages(old=>({...old,[selectedKey]:marketplaceSiteLabel(target.site_id)+" · "+detail}));
      }
      if(next.state==="not_submitted")return;
      setTargets(old=>old.map(t=>key(t)===selectedKey?{...t,state:next.state,platform_http_status:next.platform_http_status,platform_error_code:next.platform_error_code}:t));
      if(!complete){
        setResults(old=>({...old,[selectedKey]:next}));
        setRefresh(n=>n+1);
      }
    }catch(e){
      const detail=e instanceof Error?e.message:"无法读取刊登结果";
      setMessages(old=>({...old,[selectedKey]:marketplaceSiteLabel(target.site_id)+" · 核实失败，请重试查询："+detail}));
    }finally{setBusy(false);onMutation?.(false);}
  };
  const verifyReceipt=async(seal=false,signal?:AbortSignal)=>{
    if(!receipt?.id)return;
    const life=authLifetime();
    if(seal&&!await ask("确认封存原批次 "+receipt.id+"？仅当服务器确认未登记才会阻止迟到的原请求；已有登记不会撤销或重新刊登。", "封存批次"))return;
    const current=await publicationBatchReceipt(receipt.id,AbortSignal.any([life,...(signal?[signal]:[]),AbortSignal.timeout(15000)]),seal);
    if(life.aborted||signal?.aborted||receipts.get(receiptKey)?.id!==receipt.id)return;
    const storeId=recoverStore;
    if(canReleasePublicationReceipt(current,receipt.id,storeId,product.id,receipt.sites,product.revision)){
      // Remain fail-closed until we can read the exact current product and
      // current authorization again. The new explicit approval is separate.
      const fresh=await getOwnProduct(product.id,AbortSignal.any([life,...(signal?[signal]:[]),AbortSignal.timeout(15000)]));
      const freshTargets=await getPublicationTargets(product.id,AbortSignal.any([life,...(signal?[signal]:[]),AbortSignal.timeout(15000)]));
      if(life.aborted||signal?.aborted||receipts.get(receiptKey)?.id!==receipt.id||fresh.id!==product.id||fresh.archived||fresh.revision!==product.revision){
        if(!signal?.aborted)setLoadMessage("商品版本或授权已变化，请重新读取后核实原批次。");return;
      }
      if(!Array.isArray(freshTargets.targets))return;
      setTargets(freshTargets.targets);
      receipts.drop(receiptKey,receipt.id);
      scope?.clearReceipt(receipt.sites.length?receipt.sites:(destination?.sites??[]));
      setAllowSeal("");
      setMessages({});
      const resolution=current.status==="sealed"?"原批次未登记，已封存":
        !current.admitted_product_ids.includes(product.id)?"本商品未被该批次准入（可能存在其他刊登任务）":
        "原批次已核实";
      setLoadMessage(resolution+"；请重新核对当前站点和授权，不会自动重提。");
      if(batch)batch.refresh();else setRefresh(n=>n+1);
    }else if(current.status==="not_registered"){
      setAllowSeal(receipt.id);setLoadMessage("尚未登记不能证明未发送。可显式封存原批次，阻止迟到请求。");
    }else{
      setAllowSeal("");setLoadMessage("原批次尚未确认可结束，请查看原刊登记录；不会重复提交。");
    }
  };
  // One read-only check on selecting/opening an existing receipt, including
  // success after restart. No automatic seal or POST; no retry loop.
  useEffect(()=>{
    if(!open||!receipt?.id)return;
    const controller=new AbortController(),life=authLifetime();
    void verifyReceipt(false,controller.signal).catch(error=>{
      if(!controller.signal.aborted&&!life.aborted){setAllowSeal("");setLoadMessage(publicationReceiptFailureMessage(error));}
    });
    return ()=>controller.abort();
  },[open,receiptKey,receipt?.id,product.revision]);
  const refreshTarget=async(seal=false)=>{
    if(suspended||busy||loading)return;
    setLoadMessage("");
    if(receipt){
      setBusy(true);
      try{await verifyReceipt(seal);}
      catch(error){setAllowSeal("");setLoadMessage(publicationReceiptFailureMessage(error));}
      finally{setBusy(false);}
    }
    if(batch)batch.refresh();else setRefresh(n=>n+1);
  };
  if(!open)return <button type="button" disabled={disabled||suspended} onClick={()=>{if(suspended)return;setManualMode(null);setOpen(true);}}>准备刊登</button>;
  return <div className="working-draft">
    {(product.managed_copy_images||product.published_listing_source)&&<p className="listing-fields-note">
      独立副本 · 保存与刊登不会改动原商品。{product.managed_copy_images?"在图片页核对主图、规格图和来源资料。":""}
      {target&&!target.state&&product.published_listing_source&&target.store_id!==product.published_listing_source.store_id&&
        <strong>跨店刊登至 {target.store_name}，请核对新店铺的类目、库存与目标净回款。</strong>}
    </p>}
    {batch?.check?.product_revision!=null&&batch.check.product_revision!==product.revision&&<p role="alert">此商品版本已变化，请刷新目标并重新核对。</p>}
    {batch?.check?.product_revision===product.revision&&<BatchIssues check={batch.check}/>}
    {issues.length>0&&<details open className="listing-fields-note">
      <summary>已保存商品有 {issues.length} 项待补充 · 在上方编辑并保存后重新检查</summary>
      <ul>{issues.map((issue,i)=><li key={i}>{issue}</li>)}</ul>
    </details>}
    {pictureMessage&&<p role="status">{pictureMessage}</p>}
    {uploadingPictures&&<Button disabled={stoppingPictures} onClick={()=>{
      pictureStop.current?.abort();
      setStoppingPictures(true);
      setPictureMessage("正在停止后续上传；当前已派发请求等待回执（不会撤销）。");
    }}>停止后续上传</Button>}
    {visibility.ready&&!visibility.loadError&&(batch
      ?batch.check?.product_revision===product.revision?batch.check.picture_targets??[]:[]
      :pictures).filter(g=>isStoreSiteVisible(visibility.hidden,g.store_id,g.site_id)).map(g=>
      g.pending?<div key={g.id} role="status"><Button disabled>{g.store_name} · {marketplaceSiteLabel(g.site_id)} · 图片待核实</Button>
        <p>平台可能已收到图片，请勿重传。请将核对编号交给管理员查询原上传记录。</p>
        <small>核对编号：{g.id}{g.product_revision!=null?" · 商品版本 "+g.product_revision:""}</small>
      </div>:<Button key={g.id} disabled={busy||loading||disabled||suspended||staleRevision} onClick={()=>void upload(g)}>
        {g.store_name} · {marketplaceSiteLabel(g.site_id)} · {busy?"处理中…":"上传已审批图片"}
      </Button>)}
    {!complete&&records.length>0&&<section aria-label="刊登记录">
      <strong>各站点刊登记录（只读）</strong>
      <p>记录不等于刊登授权；同一店铺的新建锁仍然生效。</p>
      <ul>{records.map(record=><li key={record.request_id}>
        <strong>{record.store_name} · {record.site_id} / {record.logistic_type}</strong>{" · "}{publicationRecordLabel(record)}
        {!record.scope_current&&" · 当前授权范围不一致，请核实"}
        {publicationRejectionReason({state:record.state==="success"?"success":"pending_verify",platform_http_status:record.platform_http_status,platform_error_code:record.platform_error_code})&&<p>{publicationRejectionReason({state:record.state==="success"?"success":"pending_verify",platform_http_status:record.platform_http_status,platform_error_code:record.platform_error_code})}</p>}
        {record.state!=="success"&&record.platform_http_status!=null&&record.platform_http_status>=500&&<p>平台服务异常（HTTP {record.platform_http_status}），不代表未创建。</p>}
        <small>提交时间：{new Date(record.submitted_at).toLocaleString()} · 请求 ID：{record.request_id}</small>
      </li>)}</ul>
    </section>}
    {!scope&&visibility.loadError&&<Button disabled={visibility.busy} onClick={()=>void visibility.loadOnce()}>重新读取站点设置</Button>}
    {!scope&&visibility.ready&&!visibility.loadError&&targets.length>0&&!visible.length&&<p role="status">获批站点均已隐藏，请查看店铺设置。</p>}
    {scope ? <div className="up-targets" role="group" aria-label="店铺和站点">
      <label>选择店铺 <select aria-label="选择店铺" value={scope.destination.store} disabled={loading||busy||!visibility.ready}
        onChange={e=>{
          const store=e.target.value;
          const retained=scope.destination.sites.filter(id=>visible.some(t=>t.store_id===store&&t.site_id===id));
          setRemovedSites(scope.destination.sites.filter(id=>!retained.includes(id)));
          scope.change({store,sites:retained});
        }}>
        <option value="" disabled>请选择店铺</option>
        {scope.destination.store&&!stores.has(scope.destination.store)&&<option disabled value={scope.destination.store}>当前店铺无可用目标</option>}
        {Array.from(stores,([id,name])=><option key={id} value={id}>{name}</option>)}
      </select></label>
      {loading && <span role="status">正在核实授权…</span>}
      {visibility.loadError ? <Button variant="secondary" disabled={visibility.busy} onClick={()=>void visibility.loadOnce()}>重新读取站点设置</Button>
        : !visibility.ready ? <span role="status">正在读取站点设置…</span>
        : !loading&&(batch?.targets??targets).length>0&&!visible.length&&<span>获批站点均已隐藏，请查看店铺设置。</span>}
      {removedSites.length>0&&<span role="status">已取消新店铺不可用的站点：{removedSites.map(id=>marketplaceSiteLabel(id)).join("、")}</span>}
      {sites.length>0&&<strong>选择站点 · 自发货</strong>}
      {!batch&&sites.some(t=>!t.state)&&records.some(r=>r.store_id===scope.destination.store&&r.state==="success")&&
        <span>已刊登站点已跳过，仅提交新站点。</span>}
      {sites.length>1&&<Checkbox label="全选" disabled={busy||loading}
        indeterminate={sites.some(t=>scope.destination.sites.includes(t.site_id))&&sites.some(t=>!scope.destination.sites.includes(t.site_id))}
        checked={sites.every(t=>scope.destination.sites.includes(t.site_id))}
        onChange={e=>{setRemovedSites([]);scope.change({...scope.destination,sites:e.target.checked?sites.map(t=>t.site_id):[]})}}/>}
      {sites.map(t=><Checkbox key={key(t)} label={marketplaceSiteLabel(t.site_id)} disabled={busy||loading}
        checked={scope.destination.sites.includes(t.site_id)}
        onChange={e=>{setRemovedSites([]);scope.change({...scope.destination,sites:e.target.checked?
          [...scope.destination.sites,t.site_id]:scope.destination.sites.filter(id=>id!==t.site_id)})}}/>)}
      {staleRevision&&!scope.outcome&&<p role="alert">商品版本已失效，请返回产品库重新读取。</p>}
      {queueStatus ? <p role="status">{queueStatus}，请查看刊登记录。</p>
        : !loading&&scope.destination.sites.some(id=>!sites.some(t=>t.site_id===id)) ?
          <p role="alert">所选站点不适用于当前商品。
            <Button variant="ghost" disabled={busy} onClick={()=>scope.change({...scope.destination,sites:[]})}>清空站点</Button>
          </p>
        : null}
    </div> : complete ? <div className="up-targets" role="group" aria-label="店铺和站点">
      <strong>{retry?"原店铺和站点":"选择店铺和站点"}</strong>
      {loading && <span role="status">正在核实授权…</span>}
      {visible.map(t=><Button key={key(t)} variant="outline" disabled={busy||loading} aria-pressed={key(t)===selection}
        onClick={()=>setSelection(key(t))}>{t.store_name} · {marketplaceSiteLabel(t.site_id)} · 自发货</Button>)}
    </div> : <label>刊登目标
      <select value={target?selection:""} disabled={suspended||busy||loading} onChange={e=>{if(!suspended)setSelection(e.target.value);}}>
        {!target&&<option value="" disabled>{loading?"读取中…":visible.length?"请选择站点":"暂无可见目标"}</option>}
        {visible.map(t=><option key={key(t)} value={key(t)}>{t.store_name} · {t.site_id} / Remote {t.listing_type_id??""}</option>)}
      </select>
    </label>}
    {store&&<>
      <PublicationOptions draft={draft} options={options} locked={busy||suspended||loading} error={ruleMessage}
        update={data=>setDrafts(old=>({...old,[rulesKey]:{data,dirty:true}}))}
        save={()=>void saveRules()} reload={()=>{
          setDrafts(old=>{const next={...old};delete next[rulesKey];return next;});
          setReloadRules(n=>n+1);
        }}/>
      {overrideError&&<p role="alert">{overrideError}</p>}
      <SizeCharts key={chartKey} product={product} store={store} storeName={stores.get(store)??target?.store_name??store}
        sites={chartSites} brand={brand} state={chartState} locked={busy||loading||suspended||disabled||staleRevision||brand===""}
        change={next=>options.setCharts(old=>({...old,[chartKey]:next}))}
        mutation={start=>{if(onMutation&&!onMutation(start))return false;setBusy(start);return true;}}/>
      {invalidChart&&<p role="alert">请为每个规格选择适用于当前站点的尺码行。</p>}
      {chartState.draft&&<p>请先完成或取消尺码表新建。</p>}
    </>}
    {target&&!target.state&&<>
      {complete ? <div>
        <strong>标题策略</strong>
        <SegmentedControl label="标题策略" value={mode??""} items={[
          {id:"platform_auto",label:"平台自动生成",disabled:busy||loading},
          {id:"localized",label:"已保存的站点标题",disabled:busy||loading},
        ]} onChange={next=>{
          if(next==="platform_auto"||next==="localized")setManualMode({accountEpoch:preference.accountEpoch,mode:next});
        }}/>
      </div> : <label>标题策略
        <select value={mode??""} disabled={suspended||busy} onChange={e=>{
          if(suspended)return;
          const next=e.target.value;
          if(next==="platform_auto"||next==="localized")setManualMode({accountEpoch:preference.accountEpoch,mode:next});
        }}>
          {!mode&&<option value="" disabled>请选择本次标题策略</option>}
          <option value="platform_auto">平台自动生成站点标题</option>
          <option value="localized">使用已保存的站点标题</option>
        </select>
      </label>}
      {!mode&&<p role="status">
        {preference.phase==="loading"?"正在读取云端标题偏好，也可手动选择本次标题策略。":
          preference.phase==="saving"?"正在确认标题偏好保存结果，也可手动选择本次标题策略。":"云端标题偏好未确认，请重新读取或手动选择本次标题策略。"}
        {preference.phase!=="loading"&&preference.phase!=="saving"&&
          <button type="button" className="refresh-button" onClick={()=>void reloadTitlePreference()}>重新读取标题偏好</button>}
      </p>}
      {selectedMode&&preference.phase!=="ready"&&<p role="status">已手动选择本次标题策略；云端偏好仍待核实。
        {preference.phase!=="loading"&&preference.phase!=="saving"&&
          <button type="button" className="refresh-button" onClick={()=>void reloadTitlePreference()}>重新读取标题偏好</button>}
      </p>}
      {copy.map(c=><p key={c.lang}>
        {{en:"英文 Family 名",pt:"葡语站点标题",es:"西语站点标题"}[c.lang]} · {c.title||"待填写"}（{c.titleCount}/60） ·
        {c.lang!=="en"&&!c.description.trim()?"沿用英文描述":"描述 "+c.descriptionCount+"/20000"}
      </p>)}
      {tooLong&&<p role="alert">应用规则后文案超过 ERP 预检上限，请缩短标题或描述。{batch&&"后台逐件校验，超限目标不会发送。"}</p>}
      <p>{!batch&&"后台接收后可关闭页面或客户端，在刊登记录查看进度。"}以上为 ERP 上限，后台还会校验类目限制。自动翻译超过 60 字符可能被截断。批量预览仅代表当前商品；后台逐件校验。</p>
    </>}
    {target?.state&&chartSites.length>1&&<p>本次只核实{marketplaceSiteLabel(target.site_id)}，请切换站点查看其他结果。</p>}
    {target?.state&&target.state!=="rejected"&&<p role="status">{target.state==="success"?"官方商品身份已确认":target.state==="submitting"?"正在提交":"刊登结果待核实"}</p>}
    {target?.state==="rejected"&&<p role="alert">刊登失败：{publicationRejectionReason(target)}。已确认未创建，请重新加载商品、修正资料并取得新修订的刊登授权后，再主动刊登。</p>}
    {staleRevision&&target?.state!=="rejected"&&<p>商品修订已变化，请重新加载商品后再提交。</p>}
    {result&&<ul>{result.variants.map(v=><li key={v.Key}>{v.Listing.SKU} · {v.Listing.ItemID}{!v.TitleVerified&&" · 站点标题待核实"}</li>)}
      {result.pending.length>0&&<li>{result.pending.length} 个规格待核实</li>}</ul>}
    {result&&result.state!=="rejected"&&publicationRejectionReason(result)&&<p role="alert">平台返回拒绝：{publicationRejectionReason(result)}。尚无未创建的可靠证据，请联系管理员核实原尝试；确认未创建并取得新修订授权后可重新刊登，不自动重发。</p>}
    {!chosenStore&&pendingStores.length>0&&<label>待核实原批次店铺
      <select aria-label="待核实原批次店铺" value={recoverStore} disabled={busy||loading} onChange={e=>setRecoveryStore(e.target.value)}>
        {pendingStores.map(id=><option key={id} value={id}>{stores.get(id)||id}</option>)}
      </select>
    </label>}
    {message&&<p role="alert">{message}</p>}
    {receipt&&message!==receipt.message&&<p role="status">{receipt.message}。请刷新原批次或查看刊登记录。</p>}
    {siblingReserved&&<p>该店铺已有刊登尝试，请切换到对应站点读取结果，不可重复创建。</p>}
    <div className="own-editor-actions">
      <Button size="compact" variant="secondary" disabled={suspended||busy||loading} onClick={()=>void refreshTarget()}>刷新目标</Button>
      {receipt?.id&&allowSeal===receipt.id&&<Button size="compact" variant="secondary" disabled={suspended||busy||loading} onClick={()=>void refreshTarget(true)}>封存未登记批次</Button>}
      {target&&target.state!=="rejected"&&(!scope||!!target.state||!queueStatus)&&<button type="button" className="primary-button"
        disabled={suspended||busy||loading||(!target.state&&(disabled||siblingReserved||staleRevision||!mode||rulesBlocked))}
        onClick={()=>void submit()}>{busy?"处理中…":target.state?"读取官方结果":batch?"确认批量刊登":complete?"确认上传":"确认刊登"}</button>}
    </div>
  </div>;
}

type ProductCheck=Awaited<ReturnType<typeof getPublicationTargets>>;
function BatchIssues({check}:{check:ProductCheck}){
  const issues=[...(check.draft_issues??[]),...(check.copy_issues??[]).map(imageReasonLabel)];
  return issues.length?<p role="status">请编辑此商品 · {issues.join("；")}</p>:null;
}

type Destination = {store:string; sites:string[]};
type UploadScope = {
  batch?:{items:QueueItem[];check?:ProductCheck;targets:ProductPublicationTarget[];report:(message:string,held:string[])=>void;refresh:()=>void};
  options:ReturnType<typeof usePublicationOptions>;
  destination: Destination;
  change: (next:Destination)=>void;
  outcome?: string;
  clearReceipt:(sites:string[])=>void;
};

type QueueItem = {
  revision?:number;
  product_number?: string;
  id: string;
  title: string;
  retry?: ProductPublicationRecord;
};

export function PublicationQueue({items, close, viewRecords, edit, onMutation}: {
  items: QueueItem[];
  close: (submitted: boolean, error?: string) => void;
  viewRecords: () => void;
  edit: (id: string) => void;
  onMutation?: (start: boolean) => boolean;
}) {
  const [index, setIndex] = useState(0);
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const options=usePublicationOptions();
  const [destination,change]=useState<Destination>({store:"",sites:[]});
  const [outcomes, setOutcomes] = useState<Record<string, string>>({});
  const keys=(i:number)=>(items[i].retry?["retry"]:destination.sites).map(site=>JSON.stringify([i,destination.store,site]));
  const outcome=(i:number)=>[...new Set(keys(i).map(k=>outcomes[k]).filter(Boolean))].join(" / ");
  const report=(indices:number[],message:string|Record<string,string>)=>setOutcomes(old=>({...old,...Object.fromEntries(
    indices.flatMap(i=>keys(i).map((k,n)=>[k,typeof message==="string"?message:items[i].retry?Object.values(message).join(" / "):message[destination.sites[n]]]))
  )}));
  const item = items[index];
  const batchMode=items.length>1&&!item.retry;
  const [batchTargets,setBatchTargets]=useState<ProductPublicationTarget[]>([]);
  const [checks,setChecks]=useState<(ProductCheck|undefined)[]>([]);
  const [changed,setChanged]=useState<string[]>([]);
  const eligible=items.filter((row,i)=>!changed.includes(row.id)&&checks[i]?.product_revision!=null&&checks[i]?.product_revision===row.revision);
  const [targetError,setTargetError]=useState("");
  const [reading,setReading]=useState(false);
  const [reload,reloadTargets]=useState(0);
  useEffect(()=>{
    if(!batchMode)return;
    const controller=new AbortController();
    const signal=AbortSignal.any([controller.signal,authLifetime()]);
    setReading(true);setTargetError("");setBatchTargets([]);setChecks([]);
    // A product with no approved sites must not hide another product's destinations.
    void Promise.allSettled(items.map(row=>getPublicationTargets(row.id,AbortSignal.any([signal,AbortSignal.timeout(15000)])))).then(results=>{
      if(signal.aborted)return;
      const union=new Map<string,ProductPublicationTarget>();
      for(const [i,result] of results.entries()){
        if(result.status==="rejected"||result.value.product_revision==null||result.value.product_revision!==items[i].revision)continue;
        for(const t of result.value.targets){
          if(!t.state&&!result.value.targets.some(other=>other.store_id===t.store_id&&other.state&&other.state!=="rejected"&&other.state!=="success"))
            union.set(publicationTargetKey(t.store_id,t.site_id),t);
        }
      }
      setBatchTargets([...union.values()]);
      setChecks(results.map(result=>result.status==="fulfilled"?result.value:undefined));
      setReading(false);
      if(!union.size)setTargetError(results.every((r,i)=>r.status==="fulfilled"&&r.value.product_revision!=null&&r.value.product_revision===items[i].revision&&r.value.targets.length>0&&r.value.targets.every(t=>t.state==="success"))
        ?"所选商品的现有目标均已刊登成功，无需重复提交。":"没有可用刊登目标，请检查授权或刷新目标。");
      else if(results.some((r,i)=>r.status==="rejected"||r.value.product_revision==null||r.value.product_revision!==items[i].revision))
        setTargetError("目标未核实或版本变化的商品不会提交，请返回产品库重新读取。");
    });
    return ()=>controller.abort();
  },[items,batchMode,reload]);
  const mutation = (start: boolean) => {
    if (start && inFlight.current) return false;
    if (onMutation && !onMutation(start)) return false;
    inFlight.current = start;
    setBusy(start);
    return true;
  };
  const exit = (action: () => void) => { if (!inFlight.current) action(); };
  const content = (
    <div className="up-queue">
      <nav aria-label="待刊登商品">
        <strong>商品清单 · {items.length}</strong>
        {items.map((row,i)=><button type="button" key={row.retry?.request_id ?? row.id}
          aria-current={i===index ? "step" : undefined} disabled={busy}
          onClick={()=>{if (!inFlight.current) setIndex(i);}}>
          {row.title}
          {row.product_number && <small>商品编号 {row.product_number}</small>}
          {row.retry && <small>{row.retry.store_name} · {marketplaceSiteLabel(row.retry.site_id)}</small>}
          {batchMode&&!reading&&!outcome(i)&&<small>{checks[i]?.product_revision==null?"目标待核实":!eligible.includes(row)?"版本变化 · 不提交":checks[i]?.copy_issues?.length||checks[i]?.draft_issues?.length?"资料待补充":
            checks[i]?.picture_targets?.some(g=>g.pending)?"图片待核实":checks[i]?.picture_targets?.length?"图片待上传":""}</small>}
          {outcome(i) && <small>{outcome(i)}</small>}
        </button>)}
      </nav>
      <section>
        <h3>{item.title}</h3>
        {item.retry && <p>上次未创建 · {publicationRejectionReason({...item.retry,state:undefined},true)||"请核对商品资料"}</p>}
        {item.retry && outcome(index) ? <p role="status">{outcome(index)}，请查看刊登记录。</p> :
          <QueueProduct key={index} item={item} mutation={mutation} onVersionChange={()=>setChanged(old=>old.includes(item.id)?old:[...old,item.id])}
            scope={item.retry?undefined:{options,destination,change,outcome:outcome(index),
              clearReceipt:sites=>setOutcomes(old=>{
                const next={...old};
                for(const site of sites)delete next[JSON.stringify([index,destination.store,site])];
                return next;
              }),
              batch:batchMode?{items:eligible,check:eligible.includes(item)?checks[index]:undefined,targets:batchTargets,refresh:()=>{
                // Invalidate the old batch checks in the same render that
                // releases the mutation lock; effect-driven fetch follows.
                setBatchTargets([]);setChecks([]);setReading(true);reloadTargets(n=>n+1);
              },
                report:(message,held)=>{
                  const indices=items.map((_,i)=>i).filter(i=>eligible.includes(items[i]));
                  report(indices.filter(i=>!held.includes(items[i].id)),message);
                  if(held.length)report(indices.filter(i=>held.includes(items[i].id)),"该商品已有原批次待核实，本次未重新提交");
                }}:undefined}}
            complete={message=>report([index],message)}/>}
        <footer>
          <Button variant="ghost" disabled={busy} onClick={()=>exit(()=>edit(item.id))}>编辑商品</Button>
          <Button variant="secondary" disabled={busy} onClick={()=>exit(viewRecords)}>查看刊登记录</Button>
          {index+1<items.length && <Button variant="secondary" disabled={busy} onClick={()=>setIndex(index+1)}>下一件</Button>}
        </footer>
      </section>
    </div>
  );
  if (item.retry) return <Dialog open title="UP 刊登" closeDisabled={busy} onRequestClose={()=>exit(()=>close(Object.keys(outcomes).length>0))}
    onUnavailable={()=>{ close(false, "无法打开刊登页，请重试。"); }}
    onCloseFailure={()=>close(false, "刊登页未能关闭，请重试。")}>
    {content}
  </Dialog>;
  return <section className="up-page" aria-label="批量刊登">
    <Button variant="ghost" disabled={busy} onClick={()=>exit(()=>close(Object.keys(outcomes).length>0))}>返回产品库</Button>
    <h2>批量刊登</h2>
    <p>后台接收后可关闭页面或客户端。在刊登记录中查看结果、重试失败站点。</p>
    {batchMode&&<p role="status">{reading?"正在读取可用站点…":targetError}</p>}
    {content}
  </section>;
}

function QueueProduct({item,mutation,complete,scope,onVersionChange}: {
  onVersionChange:()=>void;
  scope?: UploadScope;
  item:QueueItem; mutation:(start:boolean)=>boolean; complete:(message:string|Record<string,string>)=>void;
}) {
  const [product,setProduct] = useState<OwnProduct>();
  const [error,setError] = useState("");
  useEffect(()=>{
    const controller = new AbortController();
    const life = authLifetime();
    getOwnProduct(item.id,AbortSignal.any([controller.signal,life,AbortSignal.timeout(15000)])).then(p=>{
      if(controller.signal.aborted || life.aborted) return;
      if(p.id!==item.id || p.archived || !Number.isSafeInteger(p.revision) || !p.listing_fields)
        setError("商品不可用，请返回产品库核实。");
      else if(item.retry && !(p.revision>item.retry.product_revision)) setError("请先修正商品资料，保存新版本并取得刊登授权。");
      else {
        if(scope?.batch&&item.revision!==p.revision)onVersionChange();
        setProduct(p);
      }
    }).catch(()=>{if(!controller.signal.aborted) setError("无法读取商品，请关闭后重试。");});
    return ()=>controller.abort();
  },[item.id,item.retry]);
  if(error) return <p role="alert">{error}</p>;
  if(!product) return <p role="status">正在读取商品…</p>;
  const changed=!item.retry&&item.revision!=null&&item.revision!==product.revision;
  return <>
    {changed&&<p role="alert">商品版本已变化，请返回产品库重新读取。</p>}
    <p>当前版本 {product.revision}{product.title!==item.title && " · "+product.title}</p>
    <ProductPublication product={product} disabled={changed||!!(scope?.batch&&!scope.batch.check)} onMutation={mutation} retry={item.retry} complete={complete} scope={scope}/>
  </>;
}
