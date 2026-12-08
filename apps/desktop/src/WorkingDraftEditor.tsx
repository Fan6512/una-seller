import { useOperationFeedback } from "./operationFeedbackContext";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import ListingFieldsEditor from "./ListingFieldsEditor";
import { WorkbenchSaveBar, handleWorkbenchSaveKey } from "./WorkbenchSaveBar";
import { initialListingFields, listingTextCount, preferredTitle, validateListingFields, type ListingFields, type ListingSource } from "./listingFields";
import { getWorkingDraft, isDraftConflict, isDraftConverted, isDraftRejected, isVariantUpgradeRequired, saveWorkingDraft, type WorkingDraftInput } from "./collections";
import type { WorkbenchLeaveRequest, WorkbenchSaveRegistration, WorkbenchSaveAction } from "./workbenchGuard";

type DraftFields = Pick<WorkingDraftInput, "title" | "description" | "notes"> & {listing_fields: ListingFields};
type LoadState = "loading" | "ready" | "error";
const charCount = (value: string) => Array.from(value).length;
function sameDraftValue(a:unknown,b:unknown):boolean {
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

export default function WorkingDraftEditor({ collectionId, sourceTitle, sourceDescription, sourceProduct, onDirtyChange, onRegisterSave, onRequestLeave, locked }: {
  collectionId: string; sourceTitle: string; sourceDescription: string | null;
  sourceProduct: ListingSource; locked: boolean; onDirtyChange?: (dirty: boolean) => void;
  onRegisterSave: WorkbenchSaveRegistration; onRequestLeave: WorkbenchLeaveRequest;
}) {
  const [fields, setFields] = useState<DraftFields>({
    title: sourceTitle, description: sourceDescription ?? "", notes: "",
    listing_fields: initialListingFields(null,sourceProduct,sourceTitle),
  });
  const fieldsRef=useRef(fields);
  const [saved, setSaved] = useState<DraftFields | null>(null);
  const [touched, setTouched] = useState(false);
  const [dirtyState,setDirtyState]=useState(false);
  const dirtyRef=useRef(false);
  const dirtyVariantIndexesRef=useRef<Set<number>>(new Set());
  const [revision, setRevision] = useState(0);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [reload, setReload] = useState(0);
  const feedback = useOperationFeedback();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  const saveAction = useRef<WorkbenchSaveAction>(async () => false);

  useEffect(() => {
    const controller = new AbortController();
    active.current = controller;
    setLoadState("loading");
    setError("");
    void getWorkingDraft(collectionId, controller.signal).then(({ draft }) => {
      if (controller.signal.aborted) return;
      const next = draft
        ? { title: draft.title, description: draft.description, notes: draft.notes,
            listing_fields: initialListingFields(draft.listing_fields,sourceProduct,draft.title) }
        : { title: sourceTitle, description: sourceDescription ?? "", notes: "",
            listing_fields: initialListingFields(null,sourceProduct,sourceTitle) };
      fieldsRef.current=next;setFields(next);
      setSaved(draft ? next : null);
      setTouched(false);dirtyVariantIndexesRef.current.clear();dirtyRef.current=false;setDirtyState(false);
      setRevision(draft?.revision ?? 0);
      setLoadState("ready");
    }).catch((e: unknown) => {
      if (!controller.signal.aborted) {
        setLoadState("error");
        setError((e instanceof Error ? e.message : "无法读取工作稿") + "。当前已禁用保存。");
      }
    });
    return () => controller.abort();
  }, [collectionId, sourceTitle, sourceDescription, sourceProduct, reload]);

  // The GET effect owns its request; this cleanup also cancels any active PUT.
  useEffect(() => () => active.current?.abort(), []);

  const setDirty=useCallback((next:boolean)=>{
    if(dirtyRef.current===next)return;
    dirtyRef.current=next;setDirtyState(next);
  },[]);
  const isDraftDirty=useCallback((next:DraftFields)=>!saved||next.title!==saved.title||next.description!==saved.description||
    next.notes!==saved.notes||!sameDraftValue(next.listing_fields,saved.listing_fields),[saved]);
  const isDraftDirtyWithoutVariants=useCallback((next:DraftFields)=>{
    if(!saved)return true;
    return next.title!==saved.title||next.description!==saved.description||next.notes!==saved.notes||
      !sameListingFieldsExceptVariants(next.listing_fields,saved.listing_fields);
  },[saved]);
  const refreshDirtyVariantIndexes=useCallback((next:DraftFields)=>{
    dirtyVariantIndexesRef.current=saved
      ?collectDirtyVariantIndexes(next.listing_fields.variants,saved.listing_fields.variants)
      :new Set<number>();
  },[saved]);
  const isDraftDirtyForVariant=useCallback((next:DraftFields,index:number)=>{
    if(!saved)return true;
    const rows=next.listing_fields.variants??[];
    const baseline=saved.listing_fields.variants??[];
    if(rows.length!==baseline.length||index<0||index>=rows.length||index>=baseline.length)
      refreshDirtyVariantIndexes(next);
    else if(sameDraftValue(rows[index]??null,baseline[index]??null))
      dirtyVariantIndexesRef.current.delete(index);
    else dirtyVariantIndexesRef.current.add(index);
    return isDraftDirtyWithoutVariants(next)||dirtyVariantIndexesRef.current.size>0;
  },[saved,refreshDirtyVariantIndexes,isDraftDirtyWithoutVariants]);
  const isDraftDirtyIncremental=useCallback((next:DraftFields)=>
    isDraftDirtyWithoutVariants(next)||dirtyVariantIndexesRef.current.size>0,
    [isDraftDirtyWithoutVariants]);
  const dirty=dirtyRef.current||dirtyState;
  // Only edited text is unsaved: an untouched source copy is not an obstacle.
  useLayoutEffect(() => {
    onDirtyChange?.(touched && dirty);
    return () => onDirtyChange?.(false);
  }, [touched,dirty,onDirtyChange]);
  const editable = !locked && loadState === "ready" && !saving;
  const titleCount = listingTextCount(fields.title);
  const legacyDescriptionOversize = charCount(fields.description) > 20000;
  const notesCount = charCount(fields.notes);
  const validation = legacyDescriptionOversize ? "历史描述超过 20000 字符，请先处理历史数据"
    : notesCount > 5000 ? "整理备注不能超过 5000 字符"
    : titleCount > 500 ? "商品标题不能超过 500 字符"
    : validateListingFields(fields.listing_fields, saved?.listing_fields.titles);

  const change = (key: keyof DraftFields, value: string) => {
    const next={...fieldsRef.current,[key]:value};
    fieldsRef.current=next;setFields(next);setTouched(true);setDirty(isDraftDirtyIncremental(next));
  };
  const handleListingFieldsChange=useCallback((listing_fields:ListingFields,meta?:{deferParentRender?:boolean;variantIndex?:number})=>{
    const next={...fieldsRef.current,title:preferredTitle(listing_fields.titles),listing_fields};
    fieldsRef.current=next;setTouched(true);
    const nextDirty=meta?.variantIndex!==undefined
      ?isDraftDirtyForVariant(next,meta.variantIndex)
      :(refreshDirtyVariantIndexes(next),isDraftDirty(next));
    if(meta?.deferParentRender){
      setDirty(nextDirty);
      return;
    }
    setFields(next);setDirty(nextDirty);
  },[isDraftDirty,setDirty,isDraftDirtyForVariant,refreshDirtyVariantIndexes]);

  const refreshDraft = () => {
    onRequestLeave(() => setReload(n => n + 1), touched && dirty);
  };

  const save = async (): Promise<boolean> => {
    const current=fieldsRef.current;
    const currentDirty=isDraftDirty(current);
    if (!editable || !currentDirty) {if(!currentDirty)setDirty(false);return false;}
    const currentValidation=charCount(current.description)>20000?"历史描述超过 20000 字符，请先处理历史数据":
      charCount(current.notes)>5000?"整理备注不能超过 5000 字符":
      listingTextCount(current.title)>500?"商品标题不能超过 500 字符":
      validateListingFields(current.listing_fields,saved?.listing_fields.titles);
    if(currentValidation||!current.title.trim()){
      setFields(current);setError("");setDirty(true);return false;
    }
    setFields(current);
    const controller = new AbortController();
    active.current?.abort();
    active.current = controller;
    const task = feedback.task({ scope: String(collectionId), key: "working-draft-save" }, "正在保存工作稿");
    const onAbort = () => task.finish("warning", "工作稿保存等待已结束");
    controller.signal.addEventListener("abort", onAbort, { once: true });
    setSaving(true);
    setError("");
    try {
      const { draft } = await saveWorkingDraft(collectionId, {
        ...current, expected_revision: revision,
      }, controller.signal);
      if (controller.signal.aborted) return false;
      const next = { title: draft.title, description: draft.description, notes: draft.notes,
        listing_fields: initialListingFields(draft.listing_fields,sourceProduct,draft.title) };
      fieldsRef.current=next;setFields(next);
      setSaved(next);
      dirtyVariantIndexesRef.current.clear();
      setTouched(false);setDirty(false);
      setRevision(draft.revision);
      task.finish("success", "工作稿已保存", "关闭窗口后可恢复");
      return true;
    } catch (e) {
      if (!controller.signal.aborted) {
        task.finish("error", "工作稿保存未完成");
        // A timed-out PUT may have committed. Never blindly retry the same revision.
        if (!isDraftRejected(e)) setLoadState("error");
        setError(isDraftConverted(e)
          ? "商品已在另一窗口转入产品箱，原工作稿停止编辑。请先复制当前修改，再到「工作台 → 产品箱」编辑商品。"
          : isDraftConflict(e)
          ? "工作稿已被其他窗口或上一次提交修改（409），本次没有覆盖服务器内容。请复制需要保留的文本，再重新加载。"
          : isVariantUpgradeRequired(e)
            ? "旧版变体编辑无法安全保存，请先复制未保存的修改，再升级支持新版变体字段的客户端。本次未写入。"
          : isDraftRejected(e)
            ? "服务器拒绝保存（请求格式或长度不符合要求），内容没有写入。请修改后重新保存。"
            : (e instanceof Error ? e.message : "保存失败") + "。保存状态未确认，请重新加载后再试。");
      }
      return false;
    } finally {
      controller.signal.removeEventListener("abort", onAbort);
      if (!controller.signal.aborted) setSaving(false);
    }
  };
  saveAction.current = save;
  const aiProduct=useMemo(()=>({source_product_id:collectionId,expected_revision:revision}),[collectionId,revision]);
  useEffect(() => {
    const invokeSave = () => saveAction.current();
    onRegisterSave(invokeSave);
    return () => onRegisterSave(null);
  }, [onRegisterSave]);

  return <section className="detail-section working-draft" onKeyDown={event=>handleWorkbenchSaveKey(event,()=>void save(),!editable||!dirty)}>
    <div className="working-draft-heading">
      <h3>整理工作稿</h3>
      <span>{loadState === "loading" ? "读取中…" : loadState === "error" ? "状态未知 · 保存禁用"
        : saved ? (dirty ? "有未保存修改" : "已保存") : "尚未保存"}</span>
    </div>
    <ListingFieldsEditor value={fields.listing_fields} disabled={!editable}
      aiProduct={aiProduct} aiSaved={saved?.listing_fields} onChange={handleListingFieldsChange}/>
    {legacyDescriptionOversize&&<details className="listing-fields-note">
      <summary>历史描述过长 · 查看及处理（非刊登描述）</summary>
      <textarea rows={4} readOnly value={fields.description} aria-label="超长历史描述，只读"/>
      <p>请先复制需要保留的历史文本。正常历史描述不会显示或被删除。</p>
      <button type="button" disabled={!editable} onClick={()=>{
        if(window.confirm("确认清空超长历史描述？正式多语言商品描述不受影响。"))change("description","");
      }}>清空超长历史描述</button>
    </details>}
    <label>供应商 / 规格 / 包装等整理备注（仅内部使用，不直接刊登）
      <textarea rows={3} value={fields.notes} readOnly={!editable}
        onChange={(e) => change("notes", e.target.value)} />
      <small>{notesCount} / 5000 字符</small>
    </label>
    {loadState === "ready" && validation && <p className="working-draft-error" role="alert">{validation}</p>}
    {error && <p className="working-draft-error" role="alert">{error}</p>}
    {loadState === "error" && <button type="button" className="refresh-button"
      disabled={locked} onClick={refreshDraft}>重新加载工作稿</button>}
    <WorkbenchSaveBar status={loadState==="error"?"保存状态待核实":loadState==="loading"?"读取中…":dirty?"有未保存修改":"已保存"}
      label="保存整理工作稿" saving={saving} disabled={!editable||!dirty} onSave={()=>void save()}/>
  </section>;
}
