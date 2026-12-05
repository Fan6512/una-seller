import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  PAGE_SIZE, addProductGroupMember, createProductGroup, deleteProductGroup,
  formatMoney, formatShortDate, generateProductGroupAICopy, getCollection, getCollectionPage,
  getProductGroup, getWorkingDraft, listProductGroups, saveWorkingDraft,
  removeProductGroupMember, updateProductGroup,
  type CollectionSummary, type ProductGroup, type ProductGroupInput,
} from "./collections";
import { initialListingFields, listingTextCount, localizedTitleLimit, preferredTitle } from "./listingFields";
import { useWorkbenchSplit, WorkbenchSplitter } from "./workbenchSplit";
import { workbenchGridTemplateColumns } from "./workbenchSplitLayout";
import type { WorkbenchLeaveRequest, WorkbenchSaveAction, WorkbenchSaveRegistration } from "./workbenchGuard";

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

export default function ProductGroupsPage({ onDirtyChange, onRegisterSave, onRequestLeave }: {
  onDirtyChange?: (dirty: boolean) => void;
  onRegisterSave: WorkbenchSaveRegistration;
  onRequestLeave: WorkbenchLeaveRequest;
}) {
  const [groups, setGroups] = useState<ProductGroup[]>([]);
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
  const [aiBusy, setAIBusy] = useState<string | null>(null);
  const [aiError, setAIError] = useState("");
  const [aiStatus, setAIStatus] = useState("");
  const [pickerMode, setPickerMode] = useState<PickerMode | null>(null);
  const [pickerQueryDraft, setPickerQueryDraft] = useState("");
  const [pickerQuery, setPickerQuery] = useState("");
  const [pickerComposing, setPickerComposing] = useState(false);
  const [pickerOffset, setPickerOffset] = useState(0);
  const [pickerReload, setPickerReload] = useState(0);
  const [pickerItems, setPickerItems] = useState<CollectionSummary[]>([]);
  const [pickerHasMore, setPickerHasMore] = useState(false);
  const [pickerLoading, setPickerLoading] = useState(false);
  const [pickerError, setPickerError] = useState("");
  const [pickerNotice, setPickerNotice] = useState("");
  const [pickerSelected, setPickerSelected] = useState<Set<string>>(() => new Set());
  const [newGroupName, setNewGroupName] = useState("");
  const workspaceRef = useRef<HTMLDivElement>(null);
  const split = useWorkbenchSplit("una-seller:workbench-split:groups");
  const saveAction = useRef<WorkbenchSaveAction>(async () => false);
  const currentGroupRef = useRef<ProductGroup | null>(null);
  const setCurrentGroup = (value: ProductGroup | null) => {
    currentGroupRef.current = value;
    setGroup(value);
  };

  const dirty = !!group && JSON.stringify(editor) !== JSON.stringify(editorFromGroup(group));
  useLayoutEffect(() => onDirtyChange?.(dirty), [dirty, onDirtyChange]);
  useLayoutEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);

  useEffect(() => {
    const controller = new AbortController();
    setListLoading(true);
    setListError("");
    void listProductGroups(100, 0, controller.signal).then(result => {
      if (controller.signal.aborted) return;
      setGroups(result.items);
      setSelectedID(previous => previous && result.items.some(item => item.id === previous)
        ? previous : result.items[0]?.id ?? null);
    }).catch(error => {
      if (controller.signal.aborted) return;
      setListError(error instanceof Error ? error.message : "同款组读取失败");
      setGroups([]);
      setSelectedID(null);
    }).finally(() => {
      if (!controller.signal.aborted) setListLoading(false);
    });
    return () => controller.abort();
  }, [reload]);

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
    setPickerError("");
    void getCollectionPage(pickerQuery, pickerOffset, controller.signal, false).then(page => {
      if (controller.signal.aborted) return;
      const items = page.items.filter(item => item.source_platform === "amazon");
      setPickerItems(items);
      setPickerSelected(previous => {
        const next = new Set(previous);
        for (const item of items) if (item.group_id || item.own_product_id) next.delete(item.id);
        return next;
      });
      setPickerHasMore(page.hasMore);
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
    if (!group || saving || unknown || !dirty || !valid) return false;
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
      const result = await updateProductGroup(group.id, input, new AbortController().signal);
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
      } else if (code === undefined || code >= 500) {
        setUnknown(true);
        setStatus("保存结果未确认，请重新读取服务器状态，勿重复提交。");
      } else {
        setStatus(error instanceof Error ? error.message : "同款组保存失败");
      }
      return false;
    } finally {
      setSaving(false);
    }
  };
  saveAction.current = save;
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

  const refresh = () => {
    const reloadFromServer = () => {
      setUnknown(false);
      setReload(value => value + 1);
    };
    if (unknown) {
      if (!window.confirm("当前操作需要重新读取服务器状态。重新读取会覆盖本地未保存修改，是否继续？")) return;
      reloadFromServer();
      return;
    }
    onRequestLeave(reloadFromServer, dirty);
  };
  const selectGroup = (id: string) => {
    if (id === selectedID) return;
    onRequestLeave(() => setSelectedID(id), dirty);
  };
  const openPicker = (mode: PickerMode) => {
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
    onRequestLeave(action, dirty);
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
        setGroups(previous => [result.group, ...previous.filter(item => item.id !== result.group.id)]);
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
    if (!group || saving || unknown) return;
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
    onRequestLeave(() => { void action(); }, dirty);
  };

  const deleteGroup = () => {
    if (!group || saving || unknown) return;
    const action = async () => {
      const latest = currentGroupRef.current;
      if (!latest) return;
      setEditor(editorFromGroup(latest));
      if (!window.confirm("确定删除同款组“" + latest.name + "”吗？只会删除同款关系，不会删除采集商品、工作稿或已转入产品箱的独立商品。")) return;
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
    onRequestLeave(() => { void action(); }, dirty);
  };

  const generateGroupAI = async (operation: "member_titles" | "group_english" | "group_translations", memberID?: string) => {
    const latest = currentGroupRef.current;
    if (!latest || dirty || saving || unknown || aiBusy) return;
    const key = operation + (memberID ? ":" + memberID : "");
    setAIBusy(key);
    setAIError("");
    setAIStatus("");
    try {
      const result = await generateProductGroupAICopy(latest.id, {
        operation,
        ...(memberID ? { member_id: memberID } : {}),
        expected_input_digest: latest.input_digest,
        expected_facts_version: latest.facts_version,
      }, new AbortController().signal);
      setCurrentGroup(result.group);
      setGroups(previous => previous.map(item => item.id === result.group.id ? result.group : item));
      setAIStatus(operation === "member_titles" ? "该来源的三语标题候选已保存，可单独重试。"
        : operation === "group_english" ? "组级英文详情候选已保存。"
          : "组级西语/葡语详情候选已保存。");
    } catch (error) {
      const code = errorStatus(error);
      if (code === 409) {
        setUnknown(true);
        setAIError("同款组资料版本已变化，候选未保存。请重新读取服务器状态后再生成。");
      } else {
        setAIError(error instanceof Error ? error.message : "AI 文案生成失败，请稍后重试。");
      }
    } finally {
      setAIBusy(null);
    }
  };

  const adoptGroupAICandidate = async (member: ProductGroup["members"][number]) => {
    const latest = currentGroupRef.current;
    const sourceID = member.source_product_id;
    if (!latest || !sourceID || member.lifecycle !== "active" || dirty || saving || unknown || aiBusy) return;
    const candidates = latest.candidates;
    if (candidates.input_digest !== latest.input_digest || candidates.facts_version !== latest.facts_version) return;
    const titles = candidates.member_titles?.[member.id]?.titles;
    const english = candidates.group_english?.description;
    const translations = candidates.group_translations;
    if (!titles && !english && !translations) return;
    setAIBusy("adopt:" + member.id);
    setAIError("");
    setAIStatus("");
    try {
      const signal = new AbortController().signal;
      const detail = await getCollection(sourceID, signal);
      const { draft } = await getWorkingDraft(sourceID, signal);
      const source = { images: detail.images, variants: detail.variants, bullet_points: detail.bullet_points };
      const fields = initialListingFields(draft?.listing_fields ?? null, source, draft?.title ?? detail.title);
      if (titles) fields.titles = { ...fields.titles, ...titles };
      if (english || translations) {
        const previous = fields.descriptions ?? { en: "", es: "", pt: "" };
        fields.descriptions = {
          en: english ?? previous.en,
          es: translations?.es ?? previous.es,
          pt: translations?.pt ?? previous.pt,
        };
        // A newly adopted English source invalidates any previous translation provenance.
        fields.description_translation = undefined;
      }
      await saveWorkingDraft(sourceID, {
        title: preferredTitle(fields.titles) || draft?.title || detail.title,
        description: draft?.description ?? detail.description ?? "",
        notes: draft?.notes ?? "",
        listing_fields: fields,
        expected_revision: draft?.revision ?? 0,
      }, signal);
      setAIStatus("候选已明确采纳到该来源的工作稿；采集来源快照与产品箱商品未被修改。");
    } catch (error) {
      const code = errorStatus(error);
      setAIError(code === 409
        ? "工作稿或来源状态已变化，本次未覆盖。请重新读取并核对后再采纳。"
        : error instanceof Error ? error.message : "采纳工作稿失败，请刷新后核实。");
    } finally {
      setAIBusy(null);
    }
  };

  const activeMembers = group ? effectiveCount(group) : 0;
  const visibleMembers = group ? group.members.filter(member => member.lifecycle !== "transferred") : [];
  const currentAICandidates = group && group.candidates.input_digest === group.input_digest &&
    group.candidates.facts_version === group.facts_version ? group.candidates : null;
  const groupEnglishCandidate = currentAICandidates?.group_english?.description ?? "";
  const groupTranslationCandidate = currentAICandidates?.group_translations;
  const aiActionsDisabled = saving || unknown || dirty || !!aiBusy;

  return (
    <div ref={workspaceRef} className="workspace product-groups-workspace"
      style={{ gridTemplateColumns: workbenchGridTemplateColumns(split.ratio, 250, 320), columnGap: 0, rowGap: 0 }}>
      <section className="list-pane" aria-label="同款组列表">
        <div className="list-toolbar product-groups-list-toolbar">
          <div><strong>同款整理组</strong><small>{listLoading ? "读取中…" : groups.length + " 个组"}</small></div>
          <button type="button" className="primary-button" onClick={() => openPicker("create")} disabled={saving || unknown}>新建同款组</button>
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
      </section>
      <WorkbenchSplitter containerRef={workspaceRef} ratio={split.ratio} onRatioChange={split.update} onCommit={split.commit} />
      <section className="detail-pane" aria-label="同款组采购信息和成员">
        {detailError ? <div className="load-error" role="alert"><h2>同款组暂时无法打开</h2><p>{detailError}</p><button type="button" onClick={refresh}>重新加载</button></div>
          : detailLoading ? <div className="loading-state">正在读取同款组…</div>
          : !group ? <div className="empty-state"><h2>选择一个同款组</h2><p>也可以新建同款组，从采集箱选择 3–5 个商品。</p></div>
          : <div className="product-detail product-group-editor">
            <div className="detail-toolbar">
              <span className="detail-eyebrow">同款组 · {activeMembers} / 5 个有效来源</span>
              <div className="detail-actions">
                <button type="button" className="refresh-button" onClick={refresh} disabled={saving}>{unknown ? "重新读取核实" : "刷新"}</button>
                <button type="button" className="refresh-button" onClick={() => openPicker("add")} disabled={saving || unknown || activeMembers >= 5}>添加来源</button>
                <button type="button" className="delete-source-button" onClick={deleteGroup} disabled={saving || unknown}>删除组</button>
              </div>
            </div>
            <label className="product-group-field">同款组名称
              <input value={editor.name} maxLength={120} onChange={event => setEditor(value => ({ ...value, name: event.target.value }))} disabled={saving || unknown} />
            </label>
            <section className="product-group-members">
              <div className="product-group-section-heading"><h3>组内来源</h3><span>{visibleMembers.length} 条记录</span></div>
              <div className="product-group-member-list">
                {visibleMembers.map(member => <article key={member.id} className={"product-group-member " + member.lifecycle}>
                  {member.main_image_url ? <img src={member.main_image_url} alt="" loading="lazy" referrerPolicy="no-referrer" /> : <span className="product-group-member-image">暂无图片</span>}
                  <div className="product-group-member-copy"><strong>{member.source_title}</strong><small>{lifecycleLabel(member.lifecycle)}</small></div>
                  {member.lifecycle !== "removed" && <button type="button" onClick={() => removeMember(member.id)} disabled={saving || unknown}>移除</button>}
                </article>)}
              </div>
            </section>
            <fieldset className="product-group-procurement">
              <legend>采购信息 A</legend>
              <label className="product-group-field">供应商原始信息
                <textarea rows={5} maxLength={20000} value={editor.procurement_raw_text}
                  onChange={event => setEditor(value => ({ ...value, procurement_raw_text: event.target.value }))}
                  disabled={saving || unknown} placeholder="粘贴供应商提供的产品资料、规格、材质、包装说明等原始信息" />
                <small>{count(editor.procurement_raw_text)} / 20000</small>
              </label>
              <p className="product-group-note">保存原始资料与包装/成本字段；缺失参数不自动推断。</p>
              <div className="product-group-fields-grid">
                <label className="product-group-field">包装重量（g）
                  <input inputMode="decimal" value={editor.package_weight_g} onChange={event => setEditor(value => ({ ...value, package_weight_g: event.target.value }))} disabled={saving || unknown} placeholder="例如 850" />
                </label>
                <label className="product-group-field">包装长度（cm）
                  <input inputMode="decimal" value={editor.package_length_cm} onChange={event => setEditor(value => ({ ...value, package_length_cm: event.target.value }))} disabled={saving || unknown} placeholder="例如 30" />
                </label>
                <label className="product-group-field">包装宽度（cm）
                  <input inputMode="decimal" value={editor.package_width_cm} onChange={event => setEditor(value => ({ ...value, package_width_cm: event.target.value }))} disabled={saving || unknown} placeholder="例如 20" />
                </label>
                <label className="product-group-field">包装高度（cm）
                  <input inputMode="decimal" value={editor.package_height_cm} onChange={event => setEditor(value => ({ ...value, package_height_cm: event.target.value }))} disabled={saving || unknown} placeholder="例如 10" />
                </label>
                <label className="product-group-field">组级采购成本（CNY）
                  <input inputMode="decimal" value={editor.purchase_cost_cny} onChange={event => setEditor(value => ({ ...value, purchase_cost_cny: event.target.value }))} disabled={saving || unknown} placeholder="例如 16.80" />
                </label>
              </div>
            </fieldset>
            {validation && <p className="working-draft-error" role="alert">{validation}</p>}
            <div className="own-editor-actions">
              <span>{dirty ? "有未保存修改" : "已保存"}</span>
              <button type="button" className="primary-button" disabled={!dirty || !valid || saving || unknown} onClick={() => void save()}>
                {saving ? "保存中…" : "保存采购信息"}
              </button>
            </div>
            {status && <p role="status" className="workspace-feedback">{status}</p>}
            {unknown && <p role="alert" className="workspace-feedback">当前操作需要重新读取服务器状态。请先点击“重新读取核实”，勿重复提交。</p>}
            <section className="product-group-ai" aria-label="同款组 AI 文案候选">
              <div className="product-group-ai-heading">
                <div><h3>AI 整理候选</h3><small>标题逐来源生成；详情按同款组生成。每一步成功即保存，可独立重试，不生成五点卖点。</small></div>
                <span>{currentAICandidates ? "候选与当前资料版本一致" : "尚无当前版本候选"}</span>
              </div>
              {dirty && <p className="product-group-note">请先保存采购信息，再生成 AI 候选。</p>}
              <div className="product-group-ai-actions">
                <button type="button" className="refresh-button" disabled={aiActionsDisabled}
                  onClick={() => void generateGroupAI("group_english")}>
                  {aiBusy === "group_english" ? "生成中…" : groupEnglishCandidate ? "重新生成英文详情" : "生成组级英文详情"}
                </button>
                <button type="button" className="refresh-button" disabled={aiActionsDisabled || !groupEnglishCandidate}
                  onClick={() => void generateGroupAI("group_translations")}>
                  {aiBusy === "group_translations" ? "翻译中…" : groupTranslationCandidate ? "重新生成西语/葡语详情" : "生成西语/葡语详情"}
                </button>
              </div>
              {groupEnglishCandidate && <article className="product-group-ai-copy">
                <strong>组级英文详情候选</strong>
                <p>{groupEnglishCandidate}</p>
              </article>}
              {groupTranslationCandidate && <article className="product-group-ai-copy">
                <strong>组级本地化详情候选</strong>
                <p><b>ES-MX</b> · {groupTranslationCandidate.es}</p>
                <p><b>PT-BR</b> · {groupTranslationCandidate.pt}</p>
                {groupTranslationCandidate.review_terms.length > 0 &&
                  <small>需要人工核对：{groupTranslationCandidate.review_terms.join("、")}</small>}
              </article>}
              <div className="product-group-ai-members">
                {visibleMembers.map(member => {
                  const titles = currentAICandidates?.member_titles?.[member.id]?.titles;
                  const busyKey = "member_titles:" + member.id;
                  const adoptKey = "adopt:" + member.id;
                  const regionalTitleTooLong = !!titles &&
                    (listingTextCount(titles.es) > localizedTitleLimit || listingTextCount(titles.pt) > localizedTitleLimit);
                  const canAdopt = member.lifecycle === "active" && !!member.source_product_id && !regionalTitleTooLong &&
                    (!!titles || !!groupEnglishCandidate || !!groupTranslationCandidate);
                  return <article key={member.id} className="product-group-ai-member">
                    <div className="product-group-ai-member-title">
                      <strong>{member.source_title}</strong>
                      <small>{lifecycleLabel(member.lifecycle)}</small>
                    </div>
                    {member.lifecycle === "active" && member.source_product_id &&
                      <button type="button" className="refresh-button" disabled={aiActionsDisabled}
                        onClick={() => void generateGroupAI("member_titles", member.id)}>
                        {aiBusy === busyKey ? "生成中…" : titles ? "重新生成三语标题" : "生成三语标题"}
                      </button>}
                    {titles && <div className="product-group-ai-titles">
                      <p><b>EN</b> ({listingTextCount(titles.en)}) · {titles.en}</p>
                      <p><b>ES-MX</b> ({listingTextCount(titles.es)}) · {titles.es}</p>
                      <p><b>PT-BR</b> ({listingTextCount(titles.pt)}) · {titles.pt}</p>
                      {regionalTitleTooLong && <small>西语或葡语标题超过 60 字符，需重新生成或在工作稿中修正后再采纳。</small>}
                    </div>}
                    {canAdopt && <button type="button" className="primary-button" disabled={aiActionsDisabled}
                      onClick={() => void adoptGroupAICandidate(member)}>
                      {aiBusy === adoptKey ? "采纳中…" : "采纳到该来源工作稿"}
                    </button>}
                  </article>;
                })}
              </div>
              {aiError && <p className="workspace-feedback" role="alert">{aiError}</p>}
              {aiStatus && <p className="workspace-feedback" role="status">{aiStatus}</p>}
            </section>
            <p className="product-group-note">删除组会删除组内采购信息与快照，来源商品保留。</p>
          </div>}
      </section>

      {pickerMode && <div className="product-group-picker-backdrop">
        <section className="product-group-picker" role="dialog" aria-modal="true"
          aria-labelledby="product-group-picker-title">
          <div className="product-group-picker-header">
            <div><h2 id="product-group-picker-title">{pickerMode === "create" ? "新建同款组" : "添加同款来源"}</h2>
              <p>{pickerMode === "create" ? "选择 3–5 个 Amazon 商品建立同款关系；原商品不会合并或删除。" : "选择仍在采集箱、未转库且未加入其他同款组的 Amazon 商品。"}</p></div>
            <button type="button" onClick={() => setPickerMode(null)} disabled={saving || unknown}>关闭</button>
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
              <button type="button" disabled={pickerOffset === 0 || pickerLoading} onClick={() => setPickerOffset(value => Math.max(0, value - PAGE_SIZE))}>上一页</button>
              <button type="button" disabled={!pickerHasMore || pickerLoading} onClick={() => setPickerOffset(value => value + PAGE_SIZE)}>下一页</button>
            </div>
            <div>{unknown && <button type="button" onClick={() => {
              setPickerMode(null);
              setPickerError("");
              setUnknown(false);
              setReload(value => value + 1);
            }} disabled={saving}>刷新核实</button>}
              <button type="button" onClick={() => setPickerMode(null)} disabled={saving || unknown}>取消</button>
              <button type="button" className="primary-button" onClick={() => void submitPicker()}
                disabled={saving || unknown || pickerLoading || (pickerMode === "create" ? pickerSelected.size < 3 || pickerSelected.size > 5 : pickerSelected.size !== 1)}>
                {saving ? "处理中…" : pickerMode === "create" ? "创建同款组" : "添加到同款组"}
              </button></div>
          </div>
        </section>
      </div>}
    </div>
  );
}
