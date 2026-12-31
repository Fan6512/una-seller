import { useConfirmation } from "./uiInteractions";
import { ProductPagination,lastProductPageOffset,validProductTotal } from "./ProductPagination";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  PAGE_SIZE, addProductGroupMember, createProductGroup, deleteProductGroup,
  formatMoney, formatShortDate, getCollectionPage, getProductGroup, listProductGroups,
  removeProductGroupMember, updateProductGroup,
  type CollectionSummary, type ProductGroup, type ProductGroupInput,
} from "./collections";
import GroupCopyPanel from "./GroupCopyPanel";
import { useWorkbenchSplit, WorkbenchSplitter, WorkbenchViewControls } from "./workbenchSplit";
import { WorkbenchSaveBar, handleWorkbenchSaveKey } from "./WorkbenchSaveBar";
import { workbenchGridTemplateColumns } from "./workbenchSplitLayout";
import { effectiveWorkbenchView } from "./workbenchPresentation";
import type { WorkbenchLeaveRequest, WorkbenchSaveAction, WorkbenchSaveRegistration } from "./workbenchGuard";
import { saveFailureMessage, saveNeedsReadback, WORKBENCH_SAVE_TIMEOUT_MS } from "./workbenchRules";

type GroupEditor = {
  name: string;
  procurement_raw_text: string;
  package_weight_g: string;
  package_length_cm: string;
  package_width_cm: string;
  package_height_cm: string;
  purchase_cost_cny: string;
};

type PickerMode = "create" | "add";

const EMPTY_EDITOR: GroupEditor = {
  name: "",
  procurement_raw_text: "",
  package_weight_g: "",
  package_length_cm: "",
  package_width_cm: "",
  package_height_cm: "",
  purchase_cost_cny: "",
};

const dimensionPattern = /^(0|[1-9][0-9]{0,8})(\.[0-9]{1,3})?$/;
const costPattern = /^(0|[1-9][0-9]{0,11})(\.\d{1,4})?$/;
const count = (value: string) => Array.from(value).length;

function editorFromGroup(group: ProductGroup): GroupEditor {
  return {
    name: group.name,
    procurement_raw_text: group.procurement_raw_text,
    package_weight_g: group.package_weight_g ?? "",
    package_length_cm: group.package_length_cm ?? "",
    package_width_cm: group.package_width_cm ?? "",
    package_height_cm: group.package_height_cm ?? "",
    purchase_cost_cny: group.purchase_cost_cny ?? "",
  };
}

function nullableNumber(value: string): string | null {
  const normalized = value.trim();
  return normalized ? normalized : null;
}

function errorStatus(error: unknown): number | undefined {
  if (typeof error !== "object" || error === null || !("status" in error)) return undefined;
  const value = Number((error as { status?: unknown }).status);
  return Number.isFinite(value) ? value : undefined;
}

function errorCode(error: unknown): string | undefined {
  if (typeof error !== "object" || error === null || !("code" in error)) return undefined;
  const value = (error as { code?: unknown }).code;
  return typeof value === "string" ? value : undefined;
}

function errorSourceProductID(error: unknown): string | undefined {
  if (typeof error !== "object" || error === null || !("sourceProductID" in error)) return undefined;
  const value = (error as { sourceProductID?: unknown }).sourceProductID;
  return typeof value === "string" ? value : undefined;
}

function lifecycleLabel(value: string) {
  switch (value) {
    case "active": return "整理中";
    case "transferred": return "已转入产品箱";
    case "removed": return "已移除";
    case "source_unavailable": return "来源已删除";
    default: return "状态待确认";
  }
}

function effectiveCount(group: ProductGroup) {
  return group.members.filter(member => member.source_product_id &&
    member.lifecycle === "active").length;
}

export default function ProductGroupsPage({ onDirtyChange, onRegisterSave, onRequestLeave, headerActions }: {
  onDirtyChange?: (dirty: boolean) => void;
  onRegisterSave: WorkbenchSaveRegistration;
  onRequestLeave: WorkbenchLeaveRequest;
  headerActions?: HTMLDivElement|null;
}) {
  const ask = useConfirmation();
  const [groups, setGroups] = useState<ProductGroup[]>([]);
  const [groupOffset,setGroupOffset]=useState(0);
  const [groupTotal,setGroupTotal]=useState<number|null>(null);
  const [groupHasMore,setGroupHasMore]=useState(false);
  const [selectedID, setSelectedID] = useState<string | null>(null);
  const [group, setGroup] = useState<ProductGroup | null>(null);
  const [editor, setEditor] = useState<GroupEditor>(EMPTY_EDITOR);
  const [listLoading, setListLoading] = useState(true);
  const [detailLoading, setDetailLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [detailError, setDetailError] = useState("");
  const [reload, setReload] = useState(0);
  const [saving, setSaving] = useState(false);
  const [unknown, setUnknown] = useState(false);
  const [status, setStatus] = useState("");
  const [pickerMode, setPickerMode] = useState<PickerMode | null>(null);
  const [pickerQueryDraft, setPickerQueryDraft] = useState("");
  const [pickerQuery, setPickerQuery] = useState("");
  const [pickerComposing, setPickerComposing] = useState(false);
  const [pickerOffset, setPickerOffset] = useState(0);
  const [pickerReload, setPickerReload] = useState(0);
  const [pickerItems, setPickerItems] = useState<CollectionSummary[]>([]);
  const [pickerHasMore, setPickerHasMore] = useState(false);
  const [pickerTotal,setPickerTotal]=useState<number|null>(null);
  const [pickerLoading, setPickerLoading] = useState(false);
  const [pickerError, setPickerError] = useState("");
  const [pickerNotice, setPickerNotice] = useState("");
  const [pickerSelected, setPickerSelected] = useState<Set<string>>(() => new Set());
  const [newGroupName, setNewGroupName] = useState("");
  const workspaceRef = useRef<HTMLDivElement>(null);
  const split = useWorkbenchSplit("una-seller:workbench-split:groups");
  const saveAction = useRef<WorkbenchSaveAction>(async () => false);
  const aiSaveAction = useRef<WorkbenchSaveAction | null>(null);
  const [aiDirty, setAiDirty] = useState(false);
  const [aiBusy, setAiBusy] = useState(false);
  const currentGroupRef = useRef<ProductGroup | null>(null);
  const setCurrentGroup = (value: ProductGroup | null) => {
    currentGroupRef.current = value;
    setGroup(value);
  };

  const dirty = !!group && JSON.stringify(editor) !== JSON.stringify(editorFromGroup(group));
  const hasDirty = dirty || aiDirty || aiBusy;
  useLayoutEffect(() => onDirtyChange?.(hasDirty), [hasDirty, onDirtyChange]);
  useLayoutEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);

  useEffect(() => {
    const controller = new AbortController();
    setListLoading(true);
    setGroupTotal(null);
    setListError("");
    void listProductGroups(PAGE_SIZE, groupOffset, controller.signal).then(result => {
      if (controller.signal.aborted) return;
      const count=validProductTotal(result.total);
      if(groupOffset>0&&!result.items.length){setGroupOffset(count===null?Math.max(0,groupOffset-PAGE_SIZE):lastProductPageOffset(count,PAGE_SIZE));return;}
      const items=result.items.slice(0,PAGE_SIZE);
      setGroups(items);setGroupTotal(count);setGroupHasMore(count===null?result.items.length>PAGE_SIZE:groupOffset+items.length<count);
      setSelectedID(previous => previous && items.some(item => item.id === previous)
        ? previous : items[0]?.id ?? null);
    }).catch(error => {
      if (controller.signal.aborted) return;
      setListError(error instanceof Error ? error.message : "同款组读取失败");
      setGroups([]);
      setSelectedID(null);
    }).finally(() => {
      if (!controller.signal.aborted) setListLoading(false);
    });
    return () => controller.abort();
  }, [reload,groupOffset]);

  useEffect(() => {
    if (!selectedID) {
      setCurrentGroup(null);
      setEditor(EMPTY_EDITOR);
      setDetailError("");
      setDetailLoading(false);
      setUnknown(false);
      return;
    }
    const controller = new AbortController();
    setDetailLoading(true);
    setDetailError("");
    setStatus("");
    setUnknown(false);
    void getProductGroup(selectedID, controller.signal).then(result => {
      if (controller.signal.aborted) return;
      setCurrentGroup(result.group);
      setEditor(editorFromGroup(result.group));
    }).catch(error => {
      if (controller.signal.aborted) return;
      setDetailError(error instanceof Error ? error.message : "同款组详情读取失败");
      setCurrentGroup(null);
    }).finally(() => {
      if (!controller.signal.aborted) setDetailLoading(false);
    });
    return () => controller.abort();
  }, [selectedID, reload]);

  useEffect(() => {
    if (pickerComposing) return;
    const next = pickerQueryDraft.trim();
    if (next === pickerQuery) return;
    const timer = window.setTimeout(() => {
      setPickerOffset(0);
      setPickerQuery(next);
    }, 250);
    return () => window.clearTimeout(timer);
  }, [pickerQueryDraft, pickerQuery, pickerComposing]);

  useEffect(() => {
    if (!pickerMode) return;
    const controller = new AbortController();
    setPickerLoading(true);
    setPickerTotal(null);
    setPickerError("");
    void getCollectionPage(pickerQuery, pickerOffset, controller.signal, false,'amazon').then(page => {
      if (controller.signal.aborted) return;
      const items = page.items.filter(item => item.source_platform === "amazon");
      setPickerItems(items);
      setPickerSelected(previous => {
        const next = new Set(previous);
        for (const item of items) if (item.group_id || item.own_product_id) next.delete(item.id);
        return next;
      });
      setPickerHasMore(page.hasMore);
      const count=validProductTotal(page.total);
      if(count!==null&&pickerOffset>lastProductPageOffset(count,PAGE_SIZE)){setPickerOffset(lastProductPageOffset(count,PAGE_SIZE));return;}
      setPickerTotal(count);
    }).catch(error => {
      if (!controller.signal.aborted) {
        setPickerError(error instanceof Error ? error.message : "采集商品读取失败");
        setPickerItems([]);
        setPickerHasMore(false);
      }
    }).finally(() => {
      if (!controller.signal.aborted) setPickerLoading(false);
    });
    return () => controller.abort();
  }, [pickerMode, pickerQuery, pickerOffset, pickerReload]);

  const save = async (): Promise<boolean> => {
    if (!group || saving || unknown || aiBusy || aiDirty || !dirty || !valid) return false;
    setSaving(true);
    setStatus("");
    try {
      const input: ProductGroupInput = {
        name: editor.name.trim(),
        procurement_raw_text: editor.procurement_raw_text,
        procurement_confirmed_facts: group.procurement_confirmed_facts ?? {},
        package_weight_g: nullableNumber(editor.package_weight_g),
        package_length_cm: nullableNumber(editor.package_length_cm),
        package_width_cm: nullableNumber(editor.package_width_cm),
        package_height_cm: nullableNumber(editor.package_height_cm),
        purchase_cost_cny: nullableNumber(editor.purchase_cost_cny),
        expected_revision: group.revision,
      };
      const result = await updateProductGroup(group.id, input, AbortSignal.timeout(WORKBENCH_SAVE_TIMEOUT_MS));
      setCurrentGroup(result.group);
      setEditor(editorFromGroup(result.group));
      setGroups(previous => previous.map(item => item.id === result.group.id ? result.group : item));
      setStatus("采购信息已保存");
      return true;
    } catch (error) {
      const code = errorStatus(error);
      if (code === 409 || code === 404) {
        setUnknown(true);
        setStatus(code === 409
          ? "同款组已被其他操作更新，请重新读取服务器版本后再继续。"
          : "同款组已不存在或不可访问，请重新读取服务器状态。");
      } else if (saveNeedsReadback(code)) {
        setUnknown(true);
        setStatus(saveFailureMessage(error) ?? "保存结果未确认，请重新读取服务器状态，勿重复提交。");
      } else {
        setStatus(error instanceof Error ? error.message : "同款组保存失败");
      }
      return false;
    } finally {
      setSaving(false);
    }
  };
  saveAction.current = () => aiBusy ? Promise.resolve(false) : aiDirty ? aiSaveAction.current?.() ?? Promise.resolve(false) : save();
  useEffect(() => {
    const invoke = () => saveAction.current();
    onRegisterSave(invoke);
    return () => onRegisterSave(null);
  }, [onRegisterSave]);

  const validation = !editor.name.trim() ? "请填写同款组名称"
    : count(editor.name) > 120 ? "同款组名称不能超过 120 字符"
    : count(editor.procurement_raw_text) > 20000 ? "采购原始信息不能超过 20000 字符"
    : [editor.package_weight_g, editor.package_length_cm, editor.package_width_cm, editor.package_height_cm]
      .some(value => value.trim() && !dimensionPattern.test(value.trim())) ? "包装重量和尺寸最多支持 3 位小数"
    : editor.purchase_cost_cny.trim() &&
      (!costPattern.test(editor.purchase_cost_cny.trim()) ||
       editor.purchase_cost_cny.trim().split(".", 1)[0].length > 12) ? "采购成本格式不正确，最多支持 4 位小数"
    : "";
  const valid = !validation;

  const refresh = async () => {
    if (aiBusy) return;
    const reloadFromServer = () => {
      setUnknown(false);
      setReload(value => value + 1);
    };
    if (unknown) {
      if (!await ask("当前操作需要重新读取服务器状态。重新读取会覆盖本地未保存修改，是否继续？", "重新读取")) return;
      reloadFromServer();
      return;
    }
    onRequestLeave(reloadFromServer, hasDirty);
  };
  const selectGroup = (id: string) => {
    if (aiBusy) return;
    if (id === selectedID) { split.revealDetail(); return; }
    onRequestLeave(() => { setSelectedID(id); split.revealDetail(); }, hasDirty);
  };
  const openPicker = (mode: PickerMode) => {
    if (aiBusy || aiDirty) return;
    const action = () => {
      const latest = currentGroupRef.current;
      if (latest) setEditor(editorFromGroup(latest));
      setPickerMode(mode);
      setPickerQueryDraft("");
      setPickerQuery("");
      setPickerOffset(0);
      setPickerSelected(new Set());
      setPickerError("");
      setPickerNotice("");
      setNewGroupName("");
      setPickerReload(value => value + 1);
    };
    onRequestLeave(action, hasDirty);
  };

  const togglePickerItem = (id: string) => {
    setPickerSelected(previous => {
      if (pickerMode === "add") return previous.has(id) ? new Set() : new Set([id]);
      const next = new Set(previous);
      if (next.has(id)) next.delete(id);
      else if (next.size < 5) next.add(id);
      return next;
    });
  };

  const submitPicker = async () => {
    if (!pickerMode || pickerLoading || unknown) return;
    if (pickerMode === "create" && (pickerSelected.size < 3 || pickerSelected.size > 5)) return;
    if (pickerMode === "add" && pickerSelected.size !== 1) return;
    setSaving(true);
    setStatus("");
    try {
      if (pickerMode === "create") {
        const input: ProductGroupInput = {
          name: newGroupName.trim() || "新同款组",
          procurement_raw_text: "",
          procurement_confirmed_facts: {},
          source_product_ids: Array.from(pickerSelected),
          expected_revision: 0,
        };
        const result = await createProductGroup(input, new AbortController().signal);
        setPickerMode(null);
        setPickerNotice("");
        setCurrentGroup(result.group);
        setEditor(editorFromGroup(result.group));
        setSelectedID(result.group.id);
        setGroups(previous => [result.group, ...previous.filter(item => item.id !== result.group.id)].slice(0,PAGE_SIZE));
        setGroupOffset(0);setReload(value=>value+1);
        setStatus("同款组已创建");
      } else {
        const latest = currentGroupRef.current;
        if (!latest) return;
        const sourceID = Array.from(pickerSelected)[0];
        const result = await addProductGroupMember(latest.id, sourceID, latest.revision, new AbortController().signal);
        setPickerMode(null);
        setCurrentGroup(result.group);
        setEditor(editorFromGroup(result.group));
        setGroups(previous => previous.map(item => item.id === result.group.id ? result.group : item));
        setStatus("来源已加入同款组");
      }
    } catch (error) {
      const code = errorStatus(error);
      const sourceAlreadyGrouped = errorCode(error) === "SOURCE_ALREADY_GROUPED";
      const sourceAlreadyPromoted = errorCode(error) === "SOURCE_ALREADY_PROMOTED";
      const knownSourceConflict = sourceAlreadyGrouped || sourceAlreadyPromoted;
      const uncertain = code === undefined || code >= 500 || (code === 409 && !knownSourceConflict);
      setUnknown(uncertain);
      if (knownSourceConflict) {
        const blockedSourceID = errorSourceProductID(error);
        if (blockedSourceID) {
          setPickerSelected(previous => {
            const next = new Set(previous);
            next.delete(blockedSourceID);
            return next;
          });
        }
        setPickerError("");
        setPickerNotice(sourceAlreadyPromoted
          ? "该来源已转入产品箱，不能加入同款组；已自动取消该来源选择，其他已选来源已保留。列表正在刷新。"
          : "已自动取消已属于有效同款组的来源选择；其他已选来源已保留。列表正在刷新并标记该来源。");
        setPickerReload(value => value + 1);
      } else {
        setPickerNotice("");
        setPickerError(uncertain
          ? "操作结果未确认。请刷新同款组列表核实，勿重复提交。"
          : error instanceof Error ? error.message : "同款组操作失败");
      }
    } finally {
      setSaving(false);
    }
  };

  const removeMember = (memberID: string) => {
    if (!group || saving || unknown || aiBusy || aiDirty) return;
    const action = async () => {
      const latest = currentGroupRef.current;
      if (!latest) return;
      setEditor(editorFromGroup(latest));
      setSaving(true);
      setStatus("");
      try {
        await removeProductGroupMember(latest.id, memberID, latest.revision, new AbortController().signal);
        const result = await getProductGroup(latest.id, new AbortController().signal);
        if (effectiveCount(result.group) === 0) {
          // Empty groups are tombstones: remove them from the active workbench
          // immediately and move selection away from the now-hidden group.
          const remainingGroups = groups.filter(item => item.id !== result.group.id);
          setGroups(remainingGroups);
          setSelectedID(remainingGroups[0]?.id ?? null);
          setCurrentGroup(null);
          setEditor(EMPTY_EDITOR);
          setStatus("最后一个有效来源已移除；同款组已从活动列表隐藏，历史关系仍保留");
          setReload(value=>value+1);
        } else {
          setCurrentGroup(result.group);
          setEditor(editorFromGroup(result.group));
          setGroups(previous => previous.map(item => item.id === result.group.id ? result.group : item));
          setStatus("成员已从同款组移除；来源商品仍保留");
        }
      } catch (error) {
        const code = errorStatus(error);
        const requiresReadback = code === 409 || code === 404 || code === undefined || code >= 500;
        setUnknown(requiresReadback);
        setStatus(requiresReadback
          ? code === 409 ? "同款组版本已变化，请重新读取服务器状态后再继续。"
            : code === 404 ? "同款组或成员已不存在，请重新读取服务器状态核实。"
              : "移除结果未确认，请刷新同款组核实，勿重复提交。"
          : error instanceof Error ? error.message : "移除成员失败");
      } finally {
        setSaving(false);
      }
    };
    onRequestLeave(() => { void action(); }, hasDirty);
  };

  const deleteGroup = () => {
    if (!group || saving || unknown || aiBusy || aiDirty) return;
    const action = async () => {
      const latest = currentGroupRef.current;
      if (!latest) return;
      setEditor(editorFromGroup(latest));
      if (!await ask("确定删除同款组“" + latest.name + "”吗？只会删除同款关系，不会删除采集商品、工作稿或已转入产品箱的独立商品。", "删除同款组", true)) return;
      setSaving(true);
      setStatus("");
      try {
        await deleteProductGroup(latest.id, latest.revision, new AbortController().signal);
        setGroups(previous => previous.filter(item => item.id !== latest.id));
        setSelectedID(null);
        setCurrentGroup(null);
        setEditor(EMPTY_EDITOR);
        setReload(value => value + 1);
      } catch (error) {
        const code = errorStatus(error);
        const requiresReadback = code === 409 || code === 404 || code === undefined || code >= 500;
        setUnknown(requiresReadback);
        setStatus(requiresReadback
          ? code === 409 ? "同款组版本已变化，请重新读取服务器状态后再继续。"
            : code === 404 ? "同款组已不存在，请刷新列表核实。"
              : "删除结果未确认，请刷新同款组列表核实，勿重复提交。"
          : error instanceof Error ? error.message : "删除同款组失败");
      } finally {
        setSaving(false);
      }
    };
    onRequestLeave(() => { void action(); }, hasDirty);
  };

  const activeMembers = group ? effectiveCount(group) : 0;
  const visibleMembers = group ? group.members.filter(member => member.lifecycle !== "transferred") : [];

  const viewControls=<WorkbenchViewControls view={split.view} onChange={split.setView} detailAvailable={selectedID!==null&&!listError} />;
  return (
    <>
    {headerActions===undefined?viewControls:headerActions?createPortal(viewControls,headerActions):null}
    <div ref={workspaceRef} className="workspace product-groups-workspace" data-workbench-view={effectiveWorkbenchView(split.view,selectedID!==null&&!listError)}
      style={{ gridTemplateColumns: workbenchGridTemplateColumns(split.ratio, 250, 320), columnGap: 0, rowGap: 0 }}>
      <section className="list-pane" aria-label="同款组列表">
        <div className="list-toolbar product-groups-list-toolbar">
          <div><strong>同款整理组</strong><small>{listLoading ? "读取中…" : (groupTotal===null?groups.length+' 个组（本页）':groupTotal+' 个组')}</small></div>
          <button type="button" className="primary-button" onClick={() => openPicker("create")} disabled={saving || unknown || aiBusy || aiDirty}>新建同款组</button>
        </div>
        {listError ? <p role="alert" className="workspace-feedback">{listError} <button type="button" onClick={refresh}>重试</button></p>
          : listLoading && !groups.length ? <div className="loading-state">正在加载同款组…</div>
          : !groups.length ? <div className="empty-state"><h2>还没有同款组</h2><p>从 3–5 个 Amazon 采集商品开始整理。</p></div>
          : <div className="product-group-list">
            {groups.map(item => {
              const count = effectiveCount(item);
              const image = item.members.find(member => member.lifecycle === "active" && member.main_image_url)?.main_image_url;
              return <button key={item.id} type="button"
                className={"product-group-list-card " + (item.id === selectedID ? "selected" : "")}
                onClick={() => selectGroup(item.id)}>
                {image ? <img src={image} alt="" loading="lazy" referrerPolicy="no-referrer" /> : <span className="product-group-list-image">同款</span>}
                <span className="product-group-list-copy"><strong>{item.name}</strong>
                  <small>{count} 个有效来源 · {formatShortDate(item.updated_at)}</small></span>
              </button>;
            })}
          </div>}
        {!listError&&(groups.length>0||groupOffset>0||groupTotal!==null)&&<ProductPagination offset={groupOffset} pageSize={PAGE_SIZE} total={groupTotal}
          hasMore={groupHasMore} disabled={listLoading||saving||aiBusy||unknown||hasDirty}
          onChange={value=>onRequestLeave(()=>setGroupOffset(value),hasDirty)} />}
      </section>
      <WorkbenchSplitter containerRef={workspaceRef} ratio={split.ratio} onRatioChange={split.update} onCommit={split.commit} />
      <section className="detail-pane" aria-label="同款组采购信息和成员">
        {detailError ? <div className="load-error" role="alert"><h2>同款组暂时无法打开</h2><p>{detailError}</p><button type="button" onClick={refresh}>重新加载</button></div>
          : detailLoading ? <div className="loading-state">正在读取同款组…</div>
          : !group ? <div className="empty-state"><h2>选择一个同款组</h2><p>也可以新建同款组，从采集箱选择 3–5 个商品。</p></div>
          : <div className="product-detail product-group-editor" onKeyDown={event=>handleWorkbenchSaveKey(event,()=>void saveAction.current(), aiDirty ? aiBusy||saving||unknown : !dirty||!valid||saving||unknown||aiBusy)}>
            <div className="detail-toolbar">
              <span className="detail-eyebrow">同款组 · {activeMembers} / 5 个有效来源</span>
              <div className="detail-actions">
                <button type="button" className="refresh-button" onClick={refresh} disabled={saving || aiBusy}>{unknown ? "重新读取核实" : "刷新"}</button>
                <button type="button" className="refresh-button" onClick={() => openPicker("add")} disabled={saving || unknown || aiBusy || aiDirty || activeMembers >= 5}>添加来源</button>
                <button type="button" className="delete-source-button" onClick={deleteGroup} disabled={saving || unknown || aiBusy || aiDirty}>删除组</button>
              </div>
            </div>
            <label className="product-group-field">同款组名称
              <input value={editor.name} maxLength={120} onChange={event => setEditor(value => ({ ...value, name: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} />
            </label>
            <section className="product-group-members">
              <div className="product-group-section-heading"><h3>组内来源</h3><span>{visibleMembers.length} 条记录</span></div>
              <div className="product-group-member-list">
                {visibleMembers.map(member => <article key={member.id} className={"product-group-member " + member.lifecycle}>
                  {member.main_image_url ? <img src={member.main_image_url} alt="" loading="lazy" referrerPolicy="no-referrer" /> : <span className="product-group-member-image">暂无图片</span>}
                  <div className="product-group-member-copy"><strong>{member.source_title}</strong><small>{lifecycleLabel(member.lifecycle)}</small></div>
                  {member.lifecycle !== "removed" && <button type="button" onClick={() => removeMember(member.id)} disabled={saving || unknown || aiBusy || aiDirty}>移除</button>}
                </article>)}
              </div>
            </section>
            <fieldset className="product-group-procurement">
              <legend>采购信息 A</legend>
              <label className="product-group-field">供应商原始信息
                <textarea rows={5} maxLength={20000} value={editor.procurement_raw_text}
                  onChange={event => setEditor(value => ({ ...value, procurement_raw_text: event.target.value }))}
                  disabled={saving || unknown || aiBusy || aiDirty} placeholder="粘贴供应商提供的产品资料、规格、材质、包装说明等原始信息" />
                <small>{count(editor.procurement_raw_text)} / 20000</small>
              </label>
              <p className="product-group-note">保存原始资料与包装/成本字段；缺失参数不自动推断。</p>
              <div className="product-group-fields-grid">
                <label className="product-group-field">包装重量（g）
                  <input inputMode="decimal" value={editor.package_weight_g} onChange={event => setEditor(value => ({ ...value, package_weight_g: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} placeholder="例如 850" />
                </label>
                <label className="product-group-field">包装长度（cm）
                  <input inputMode="decimal" value={editor.package_length_cm} onChange={event => setEditor(value => ({ ...value, package_length_cm: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} placeholder="例如 30" />
                </label>
                <label className="product-group-field">包装宽度（cm）
                  <input inputMode="decimal" value={editor.package_width_cm} onChange={event => setEditor(value => ({ ...value, package_width_cm: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} placeholder="例如 20" />
                </label>
                <label className="product-group-field">包装高度（cm）
                  <input inputMode="decimal" value={editor.package_height_cm} onChange={event => setEditor(value => ({ ...value, package_height_cm: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} placeholder="例如 10" />
                </label>
                <label className="product-group-field">组级采购成本（CNY）
                  <input inputMode="decimal" value={editor.purchase_cost_cny} onChange={event => setEditor(value => ({ ...value, purchase_cost_cny: event.target.value }))} disabled={saving || unknown || aiBusy || aiDirty} placeholder="例如 16.80" />
                </label>
              </div>
            </fieldset>
            {validation && <p className="working-draft-error" role="alert">{validation}</p>}
            <WorkbenchSaveBar status={unknown?"保存状态待核实":dirty ? "有未保存修改" : "已保存"} label="保存采购信息"
              saving={saving} disabled={!dirty||!valid||unknown||aiDirty||aiBusy} onSave={()=>void save()}/>
            <GroupCopyPanel key={group.id + ":" + reload} group={group}
              disabled={dirty || saving || unknown} onDirtyChange={setAiDirty} onBusyChange={setAiBusy}
              saveRef={aiSaveAction} onGroup={updated => {
                if (currentGroupRef.current?.id !== updated.id) return;
                setCurrentGroup(updated);
                setEditor(editorFromGroup(updated));
                setGroups(previous => previous.map(item => item.id === updated.id ? updated : item));
              }} />
            {status && <p role="status" className="workspace-feedback">{status}</p>}
            {unknown && <p role="alert" className="workspace-feedback">当前操作需要重新读取服务器状态。请先点击“重新读取核实”，勿重复提交。</p>}
            <p className="product-group-note">删除组会删除组内采购信息与快照，来源商品保留。</p>
          </div>}
      </section>

      {pickerMode && <div className="product-group-picker-backdrop">
        <section className="product-group-picker" role="dialog" aria-modal="true"
          aria-labelledby="product-group-picker-title">
          <div className="product-group-picker-header">
            <div><h2 id="product-group-picker-title">{pickerMode === "create" ? "新建同款组" : "添加同款来源"}</h2>
              <p>{pickerMode === "create" ? "选择 3–5 个 Amazon 商品建立同款关系；原商品不会合并或删除。" : "选择仍在采集箱、未转库且未加入其他同款组的 Amazon 商品。"}</p></div>
            <button type="button" onClick={() => setPickerMode(null)} disabled={saving || unknown || aiBusy || aiDirty}>关闭</button>
          </div>
          {pickerMode === "create" && <label className="product-group-field">同款组名称
            <input value={newGroupName} maxLength={120} onChange={event => setNewGroupName(event.target.value)} placeholder="例如：不锈钢厨房置物架" />
          </label>}
          <label className="search-box product-group-picker-search">
            <input type="search" value={pickerQueryDraft} maxLength={200} onChange={event => setPickerQueryDraft(event.target.value)}
              onCompositionStart={() => setPickerComposing(true)}
              onCompositionEnd={event => { setPickerComposing(false); setPickerQueryDraft(event.currentTarget.value); }}
              placeholder="搜索采集商品" aria-label="搜索采集商品" />
          </label>
          {(pickerError || pickerNotice) && <p role="alert" className="workspace-feedback">{pickerError || pickerNotice}</p>}
          {pickerLoading && !pickerItems.length ? <div className="loading-state">正在读取采集商品…</div>
            : !pickerItems.length ? <div className="empty-state"><h2>没有可选择的商品</h2><p>只可选择仍在采集箱、未转库且未加入其他同款组的 Amazon 商品。</p></div>
            : <div className="product-group-picker-grid">
              {pickerItems.map(item => {
                const checked = pickerSelected.has(item.id);
                const alreadyGrouped = !!item.group_id;
                const alreadyPromoted = !!item.own_product_id;
                const inCurrentGroup = pickerMode === "add" && item.group_id === group?.id;
                const disabled = alreadyGrouped || alreadyPromoted || (pickerMode === "create" && !checked && pickerSelected.size >= 5);
                return <label key={item.id} className={"product-group-picker-item " +
                  (checked ? "selected " : "") + ((alreadyGrouped || alreadyPromoted) ? "already-grouped" : "")}>
                  <input type="checkbox" checked={checked} disabled={disabled || saving}
                    onChange={() => togglePickerItem(item.id)} />
                  {item.main_image_url ? <img src={item.main_image_url} alt="" loading="lazy" referrerPolicy="no-referrer" /> : <span className="product-group-picker-image">暂无图片</span>}
                  <span><strong>{item.title}</strong>
                    <small>{formatMoney(item.price, item.currency)} · {item.source_site}</small>
                    {alreadyPromoted
                      ? <small>已转入产品箱，不能加入同款组</small>
                      : alreadyGrouped && <small>{inCurrentGroup ? "已在当前同款组" : "已属于其他有效同款组"}</small>}
                  </span>
                </label>;
              })}
            </div>}
          <div className="product-group-picker-footer">
            <span>已选择 {pickerSelected.size} {pickerMode === "create" ? " / 3–5 件" : " / 1 件"}</span>
            <div className="page-actions">
              <ProductPagination offset={pickerOffset} pageSize={PAGE_SIZE} total={pickerError?null:pickerTotal} hasMore={pickerHasMore} disabled={pickerLoading} onChange={setPickerOffset}/>
            </div>
            <div>{unknown && <button type="button" onClick={() => {
              setPickerMode(null);
              setPickerError("");
              setUnknown(false);
              setReload(value => value + 1);
            }} disabled={saving}>刷新核实</button>}
              <button type="button" onClick={() => setPickerMode(null)} disabled={saving || unknown || aiBusy || aiDirty}>取消</button>
              <button type="button" className="primary-button" onClick={() => void submitPicker()}
                disabled={saving || unknown || pickerLoading || (pickerMode === "create" ? pickerSelected.size < 3 || pickerSelected.size > 5 : pickerSelected.size !== 1)}>
                {saving ? "处理中…" : pickerMode === "create" ? "创建同款组" : "添加到同款组"}
              </button></div>
          </div>
        </section>
      </div>}
    </div></>
  );
}
