import { useConfirmation } from "./uiInteractions";
import { useOperationFeedback } from "./operationFeedbackContext";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import ListingFieldsEditor from "./ListingFieldsEditor";
import { createProductDraftStore } from "./productDraftStore";
import { WorkbenchSaveBar, handleWorkbenchSaveKey } from "./WorkbenchSaveBar";
import { initialListingFields, listingTextCount, validateDraftListingFields, type ListingFields, type ListingSource } from "./listingFields";
import { getWorkingDraft, isDraftConflict, isDraftConverted, isDraftRejected, isVariantUpgradeRequired, saveWorkingDraft, type WorkingDraftInput } from "./collections";
import type { WorkbenchLeaveRequest, WorkbenchSaveRegistration, WorkbenchSaveAction } from "./workbenchGuard";
import { saveFailureMessage, WORKBENCH_SAVE_TIMEOUT_MS } from "./workbenchRules";

type DraftFields = Pick<WorkingDraftInput, "title" | "description" | "notes"> & {listing_fields: ListingFields};
type LoadState = "loading" | "ready" | "error";
const charCount = (value: string) => Array.from(value).length;

function validateWorkingDraft(current: DraftFields, previousTitles?: ListingFields["titles"]): string {
  if (charCount(current.description) > 20000) return "历史描述超过 20000 字符，请先处理历史数据";
  if (charCount(current.notes) > 5000) return "整理备注不能超过 5000 字符";
  if (listingTextCount(current.title) > 500) return "商品标题不能超过 500 字符";
  return validateDraftListingFields(current.listing_fields, previousTitles);
}
export default function WorkingDraftEditor({ collectionId, sourceTitle, sourceDescription, sourceProduct, onDirtyChange, onRegisterSave, onRequestLeave, locked }: {
  collectionId: string; sourceTitle: string; sourceDescription: string | null;
  sourceProduct: ListingSource; locked: boolean; onDirtyChange?: (dirty: boolean) => void;
  onRegisterSave: WorkbenchSaveRegistration; onRequestLeave: WorkbenchLeaveRequest;
}) {
  const ask = useConfirmation();
  const [store]=useState(()=>createProductDraftStore({
    title:sourceTitle,description:sourceDescription??"",notes:"",
    listing_fields:initialListingFields(null,sourceProduct,sourceTitle),
  },null));
  const fields=useSyncExternalStore(store.subscribeBase,store.getBaseSnapshot);
  const dirty=useSyncExternalStore(store.subscribeDirty,store.getDirty);
  const [saved,setSaved]=useState<DraftFields|null>(null);
  const saveInFlight=useRef(false);
  const [revision, setRevision] = useState(0);
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [reload, setReload] = useState(0);
  const feedback = useOperationFeedback();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  const saveAction = useRef<WorkbenchSaveAction>(async () => false);
  // Source recapture changes the read-only source, not a mounted working draft.
  // Use the latest source only when explicitly loading/reloading this editor.
  const sourceRef=useRef({sourceTitle,sourceDescription,sourceProduct});
  sourceRef.current={sourceTitle,sourceDescription,sourceProduct};

  useEffect(() => {
    const controller = new AbortController();
    active.current = controller;
    setLoadState("loading");
    setError("");
    void getWorkingDraft(collectionId, controller.signal).then(({ draft }) => {
      if (controller.signal.aborted) return;
      const {sourceTitle,sourceDescription,sourceProduct}=sourceRef.current;
      const next = draft
        ? { title: draft.title, description: draft.description, notes: draft.notes,
            listing_fields: initialListingFields(draft.listing_fields,sourceProduct,draft.title) }
        : { title: sourceTitle, description: sourceDescription ?? "", notes: "",
            listing_fields: initialListingFields(null,sourceProduct,sourceTitle) };
      store.reset(next,draft?next:null);
      setSaved(draft?next:null);
      setRevision(draft?.revision ?? 0);
      setLoadState("ready");
    }).catch((e: unknown) => {
      if (!controller.signal.aborted) {
        setLoadState("error");
        setError((e instanceof Error ? e.message : "无法读取工作稿") + "。当前已禁用保存。");
      }
    });
    return () => controller.abort();
  }, [collectionId, reload,store]);

  // The GET effect owns its request; this cleanup also cancels any active PUT.
  useEffect(() => () => active.current?.abort(), []);

  useLayoutEffect(()=>{onDirtyChange?.(dirty);},[dirty,onDirtyChange]);
  useLayoutEffect(()=>()=>onDirtyChange?.(false),[onDirtyChange]);
  const editable = !locked && loadState === "ready" && !saving;
  const legacyDescriptionOversize = charCount(fields.description) > 20000;
  const notesCount = charCount(fields.notes);
  const validation = useSyncExternalStore(store.subscribe,
    () => validateWorkingDraft(store.getSnapshot(), saved?.listing_fields.titles));

  const change=(key:"description"|"notes",value:string)=>store.updateBase(current=>({...current,[key]:value}));

  const refreshDraft = () => {
    onRequestLeave(() => setReload(n => n + 1), dirty);
  };

  const save = async (): Promise<boolean> => {
    const current=store.getSnapshot();
    if(!editable||saveInFlight.current||(!store.getDirty()&&saved!==null))return false;
    // Revalidate the authoritative snapshot at the write boundary. Invalid
    // content stays visible through the derived alert and never clears an
    // unrelated prior save error or issues a PUT.
    if(validateWorkingDraft(current,saved?.listing_fields.titles))return false;
    saveInFlight.current=true;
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
      }, AbortSignal.any([controller.signal, AbortSignal.timeout(WORKBENCH_SAVE_TIMEOUT_MS)]));
      if (controller.signal.aborted) return false;
      const next = { title: draft.title, description: draft.description, notes: draft.notes,
        listing_fields: initialListingFields(draft.listing_fields,sourceProduct,draft.title) };
      store.reset(next);
      setSaved(next);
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
            : saveFailureMessage(e) ?? ((e instanceof Error ? e.message : "保存失败") + "。保存状态未确认，请重新加载后再试。"));
      }
      return false;
    } finally {
      saveInFlight.current=false;
      controller.signal.removeEventListener("abort", onAbort);
      if (!controller.signal.aborted) setSaving(false);
    }
  };
  saveAction.current = save;
  const aiProduct=useMemo(()=>({source_product_id:collectionId,expected_revision:revision}),[collectionId,revision]);
  const saveDisabled = !editable || !!validation || (saved!==null && !dirty);
  const saveStatus = loadState==="error" ? "保存状态待核实"
    : loadState==="loading" ? "读取中…"
    : !saved ? "尚未保存"
    : dirty ? "有未保存修改" : "已保存";
  useEffect(() => {
    const invokeSave = () => saveAction.current();
    onRegisterSave(invokeSave);
    return () => onRegisterSave(null);
  }, [onRegisterSave]);

  return <section className="detail-section working-draft" onKeyDown={event=>handleWorkbenchSaveKey(event,()=>void save(),saveDisabled)}>
    <div className="working-draft-heading">
      <h3>整理工作稿</h3>
      <span>{loadState === "loading" ? "读取中…" : loadState === "error" ? "状态未知 · 保存禁用"
        : saved ? (dirty ? "有未保存修改" : "已保存") : "尚未保存"}</span>
    </div>
    <ListingFieldsEditor store={store} disabled={!editable}
      aiProduct={aiProduct} aiSaved={saved?.listing_fields}/>
    {legacyDescriptionOversize&&<details className="listing-fields-note">
      <summary>历史描述过长 · 查看及处理（非刊登描述）</summary>
      <textarea rows={4} readOnly value={fields.description} aria-label="超长历史描述，只读"/>
      <p>请先复制需要保留的历史文本。正常历史描述不会显示或被删除。</p>
      <button type="button" disabled={!editable} onClick={async ()=>{
        if(await ask("确认清空超长历史描述？正式多语言商品描述不受影响。", "清空历史描述", true))change("description","");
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
    <WorkbenchSaveBar status={saveStatus}
      label="保存整理工作稿" saving={saving} disabled={saveDisabled} onSave={()=>void save()}/>
  </section>;
}
