import { Button } from "./ui";
import { useConfirmation } from "./uiInteractions";
import GroupBatchCandidates from "./GroupBatchCandidates";
import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject } from "react";
import { authLifetime } from "./auth";
import {
  getProductGroup, updateGroupCopy, type ProductGroup, type GroupCopyCandidates,
  type GroupCopyCandidate, type GroupCopyStep, type GroupCopyRequest, type GroupCopyValue, type GroupCopyBatchTarget,
} from "./collections";
import type { WorkbenchSaveAction } from "./workbenchGuard";

type Target = { step: GroupCopyStep; source?: string };
type Edit = Target & { value: GroupCopyCandidate; original: GroupCopyCandidate; digest: string; facts: number };
type Props = {
  group: ProductGroup;
  disabled: boolean;
  onGroup: (group: ProductGroup) => void;
  onDirtyChange: (dirty: boolean) => void;
  onBusyChange: (busy: boolean) => void;
  saveRef: MutableRefObject<WorkbenchSaveAction | null>;
};

function candidateSet(group: ProductGroup): GroupCopyCandidates | undefined {
  const value = group.candidates?.ai03 as GroupCopyCandidates | undefined;
  if (!value || value.input_digest !== group.input_digest || value.facts_version !== group.facts_version) return undefined;
  return value;
}

function candidateFor(candidates: GroupCopyCandidates | undefined, target: Target): GroupCopyCandidate | undefined {
  return target.step === "titles" ? candidates?.titles?.[target.source ?? ""]
    : target.step === "english" ? candidates?.english : candidates?.translation;
}

function withoutAdopted(value: GroupCopyCandidate): GroupCopyCandidate {
  const { adopted: _adopted, ...rest } = value;
  return rest;
}
const count = (value: string) => Array.from(value.normalize("NFC")).length;
const invalidTitle = (value: GroupCopyCandidate) => "english" in value &&
  (!value.english.trim() || !value.spanish.trim() || !value.portuguese.trim() ||
    count(value.spanish) > 60 || count(value.portuguese) > 60);
const label = (target: Target) => target.step === "titles" ? "三语标题" : target.step === "english" ? "英文详情" : "西语及葡语详情";
const statusOf = (error: unknown) => typeof error === "object" && error && "status" in error ? Number(error.status) : undefined;

export default function GroupCopyPanel({ group, disabled, onGroup, onDirtyChange, onBusyChange, saveRef }: Props) {
  const ask = useConfirmation(group.id + group.input_digest);
  const [selectedSource, setSource] = useState("");
  const [step, setStep] = useState<GroupCopyStep>("titles");
  const [edit, setEdit] = useState<Edit | null>(null);
  const [busy, setBusy] = useState(false);
  const [readback, setReadback] = useState(false);
  const [cancelledWait, setCancelledWait] = useState(false);
  const [writePending, setWritePending] = useState(false);
  const [notice, setNotice] = useState("");
  const [failure, setFailure] = useState("");
  const active = useRef<AbortController | null>(null);
  const members = group.members.filter(member => member.lifecycle === "active" && member.source_product_id);
  const source = members.some(member => member.source_product_id === selectedSource)
    ? selectedSource : members[0]?.source_product_id ?? "";
  const target: Target = { step, source: step === "titles" ? source : undefined };
  const retained = group.candidates?.ai03 as GroupCopyCandidates | undefined;
  const candidates = candidateSet(group);
  const candidate = candidateFor(candidates, target);
  const stale = !!retained && !candidates;
  const reference = stale ? candidateFor(retained, target) : undefined;
  const editFresh = !!edit && edit.digest === group.input_digest && edit.facts === group.facts_version &&
    (edit.step !== "titles" || members.some(member => member.source_product_id === edit.source)) &&
    (edit.step !== "translate" || candidates?.translation?.source_digest === (edit.value as {source_digest?: string}).source_digest);
  const changed = !!edit && JSON.stringify(edit.value) !== JSON.stringify(edit.original);
  const editInvalid = !!edit && invalidTitle(edit.value);

  useEffect(() => () => {
    active.current?.abort();
    onBusyChange(false);
    onDirtyChange(false);
  }, [onBusyChange, onDirtyChange]);
  useLayoutEffect(() => { onDirtyChange(!!edit || readback); }, [edit, readback, onDirtyChange]);

  async function request(operation: "generate" | "save" | "adopt", nextTarget: Target, value?: GroupCopyValue) {
    return performRequest({
      operation, step: nextTarget.step, expected_revision: group.revision,
      ...(nextTarget.source ? { source_product_id: nextTarget.source } : {}),
      ...(value ? { value } : {}),
    });
  }

  function adoptBatch(targets: GroupCopyBatchTarget[]) {
    if (edit || targets.length < 2 || targets.length > 7) return;
    void performRequest({operation: "adopt_batch", step: "batch", expected_revision: group.revision, targets});
  }

  const missingTitles = members.map(member => member.source_product_id!).filter(id => !candidates?.titles?.[id]);
  async function performRequest(input: GroupCopyRequest, batch?: string[]) {
    const operation = input.operation;
    if (disabled || active.current || readback || !members.length || (input.step === "titles" && !input.source_product_id)) return false;
    const controller = new AbortController();
    const session = authLifetime();
    active.current = controller;
    setBusy(true); onBusyChange(true); setWritePending(true); setCancelledWait(false); setFailure(""); setNotice("");
    try {
      if (batch) {
        let current = group;
        for (const [index, id] of batch.entries()) {
          if (controller.signal.aborted || session.aborted) return false;
          if (candidateSet(current)?.titles?.[id] || !current.members.some(m => m.lifecycle === "active" && m.source_product_id === id))
            throw new Error("成员或候选已变化，已停止批量生成");
          setNotice("已保存 " + index + " / " + batch.length + " 个标题候选");
          const { group: next } = await updateGroupCopy(group.id, { ...input, source_product_id: id, expected_revision: current.revision },
            AbortSignal.any([controller.signal, session, AbortSignal.timeout(60_000)]));
          if (controller.signal.aborted || session.aborted) return false;
          if (next.id !== group.id || next.input_digest !== group.input_digest || next.facts_version !== group.facts_version ||
              next.revision <= current.revision || !candidateSet(next)?.titles?.[id])
            throw new Error("无法核实最新版本或标题，已停止批量生成");
          current = next;
          onGroup(next);
        }
        setNotice("已保存 " + batch.length + " 个三语标题候选，请逐项核对。");
        return true;
      }
      const result = await updateGroupCopy(group.id, input, AbortSignal.any([controller.signal, session, AbortSignal.timeout(60_000)]));
      if (controller.signal.aborted || session.aborted) return false;
      onGroup(result.group);
      setEdit(null);
      setNotice(operation === "adopt" || operation === "adopt_batch" ? "已在同款组采纳，并未修改来源或产品箱商品。"
        : operation === "generate" ? "候选已生成并保存。" : "编辑已保存；可重新核对并采纳。");
      return true;
    } catch (error) {
      if (controller.signal.aborted || session.aborted) return false;
      const code = statusOf(error);
      const needsReadback = code === undefined || code === 401 || code === 409 || code === 404 || code >= 500;
      setReadback(needsReadback);
      const detail = error instanceof Error ? error.message : "操作未完成，请稍后再试";
      setFailure(needsReadback ? detail + "。请重新读取云端候选，保留当前编辑，不要重复生成。" : detail);
      return false;
    } finally {
      if (active.current === controller) {
        active.current = null; setBusy(false); setWritePending(false); onBusyChange(false);
      }
    }
  }

  function cancelWait() {
    if (!writePending || !active.current) return;
    const controller = active.current;
    active.current = null;
    controller.abort();
    setBusy(false); setWritePending(false); onBusyChange(false);
    setCancelledWait(true); setReadback(true); setNotice("");
    setFailure("已停止本地等待，云端请求可能仍在处理。请先重新读取云端候选；无法确认上游已取消。");
  }

  async function reload() {
    if (active.current) return;
    const controller = new AbortController();
    const session = authLifetime();
    active.current = controller; setBusy(true); onBusyChange(true); setFailure(""); setNotice("");
    try {
      const result = await getProductGroup(group.id, AbortSignal.any([controller.signal, session, AbortSignal.timeout(20_000)]));
      if (controller.signal.aborted || session.aborted) return;
      onGroup(result.group);
      setReadback(false);
      setNotice(edit ? "已读取最新云端候选，本地编辑保留。请核对两个版本；只有继续保存才会更新云端。"
        : cancelledWait ? "已读取云端候选，原请求仍可能完成。请核对结果，不要急于重复生成。"
        : "已读取最新云端候选，请核对结果后决定下一步。");
    } catch (error) {
      if (!controller.signal.aborted && !session.aborted) setFailure(error instanceof Error ? error.message : "云端候选读取失败");
    } finally {
      if (active.current === controller) {
        active.current = null; setBusy(false); onBusyChange(false);
      }
    }
  }
  const save = async () => {
    if (!edit || readback || busy) return false;
    if (editInvalid) { setFailure("请填写完整标题，并将西语、葡语标题分别缩短至 60 字符以内。"); return false; }
    if (!changed) { setEdit(null); return true; }
    if (!editFresh) return false;
    const latest = candidateFor(candidates, edit);
    if (JSON.stringify(latest && withoutAdopted(latest)) !== JSON.stringify(edit.original) &&
        !await ask("此候选已被其他操作更新。确定以当前编辑替换最新云端候选？", "替换候选", true)) return false;
    let value: GroupCopyValue;
    if ("missing_facts" in edit.value) value = {
      description: edit.value.description, missing_facts: edit.value.missing_facts.map(fact => fact.trim()).filter(Boolean),
    };
    else if ("source_digest" in edit.value) value = {
      spanish: edit.value.spanish, portuguese: edit.value.portuguese, review_terms: edit.value.review_terms,
    };
    else value = { english: edit.value.english, spanish: edit.value.spanish, portuguese: edit.value.portuguese };
    return request("save", edit, value);
  };
  useLayoutEffect(() => { saveRef.current = save; return () => { saveRef.current = null; }; });
  const patch = (value: Partial<GroupCopyCandidate>) => setEdit(previous => previous ?
    { ...previous, value: { ...previous.value, ...value } as GroupCopyCandidate } : null);
  const fields = (value: GroupCopyCandidate, editable: boolean) => {
    if ("description" in value) return <>
      <label className="product-group-field">组级英文详情<textarea rows={7} value={value.description}
        readOnly={!editable} onChange={event => patch({ description: event.target.value })}/></label>
      <label className="product-group-field">缺失或冲突事实（请人工核对，每行一条）
        <textarea rows={3} value={value.missing_facts.join("\n")} readOnly={!editable}
          onChange={event => patch({ missing_facts: event.target.value.split("\n") })}/>
      </label>
    </>;
    if ("english" in value) return <>
      {(["english", "spanish", "portuguese"] as const).map(language => <label className="product-group-field" key={language}>
        {{ english: "英语 EN", spanish: "西语 MX", portuguese: "葡语 BR" }[language]} · {count(value[language])}{language !== "english" ? " / 60" : ""} 字符
        <input value={value[language]} readOnly={!editable}
          aria-invalid={editable && (!value[language].trim() || language !== "english" && count(value[language]) > 60)}
          onChange={event => patch({ [language]: event.target.value })}/>
        {language !== "english" && count(value[language]) > 60 && <small role="alert">超出 60 字符，无法保存，请缩短标题。</small>}
        {editable && !value[language].trim() && <small role="alert">标题不能为空。</small>}
      </label>)}
    </>;
    return <>
      <label className="product-group-field">西语 MX 详情<textarea rows={6} value={value.spanish}
        readOnly={!editable} onChange={event => patch({ spanish: event.target.value })}/></label>
      <label className="product-group-field">葡语 BR 详情<textarea rows={6} value={value.portuguese}
        readOnly={!editable} onChange={event => patch({ portuguese: event.target.value })}/></label>
      {!!value.review_terms?.length && <p className="product-group-note">{value.review_terms.join("；")}</p>}
    </>;
  };
  const copyText = async (value: GroupCopyCandidate, referenceOnly = false) => {
    const text = "description" in value ? value.description
      : "english" in value ? ["EN: " + value.english, "MX: " + value.spanish, "BR: " + value.portuguese].join("\n")
      : ["MX:\n" + value.spanish, "BR:\n" + value.portuguese].join("\n\n");
    try {
      await navigator.clipboard.writeText(text);
      setNotice(referenceOnly ? "已复制过期参考文案。请人工核对事实，不代表已采纳。" : "已复制采纳文案，请手动粘贴到需要的商品工作稿。");
    } catch { setNotice("复制未完成，请手动选择云端候选文本复制。"); }
  };
  const locked = disabled || busy || readback;
  return <fieldset className="product-group-procurement" aria-label="同款组 AI 文案">
    <legend>同款组 AI 文案</legend>
    <p className="product-group-note">按所选步骤生成，可能消耗 AI 额度。候选独立保存；人工采纳仅标记组内版本，不会覆盖商品。</p>
    {disabled && <p className="product-group-note">请先保存采购信息并核实当前组版本。</p>}
    {!members.length ? <p>暂无有效来源。</p> : <>
      <label className="product-group-field">文案步骤<select value={step} disabled={locked || !!edit}
        onChange={event => { setStep(event.target.value as GroupCopyStep); setFailure(""); setNotice(""); }}>
        <option value="titles">1. 成员三语标题</option><option value="english">2. 组级英文详情</option>
        <option value="translate">3. 西语及葡语详情</option>
      </select></label>
      {step === "titles" && <label className="product-group-field">有效来源<select value={source} disabled={locked || !!edit}
        onChange={event => { setSource(event.target.value); setNotice(""); setFailure(""); }}>
        {members.map(member => <option value={member.source_product_id!} key={member.id}>{member.source_title}</option>)}
      </select></label>}
      {stale && <p role="alert">输入事实已变化，旧候选只供参考，不可编辑或采纳。重新生成将替换过期候选。</p>}
      {step === "translate" && !candidates?.english && <p>请先生成或保存有效英文详情。</p>}
      <div className="detail-actions">
        <button type="button" className="refresh-button" disabled={locked || !!edit || (step === "translate" && !candidates?.english)}
          onClick={async () => {
            const warning = stale ? "重新生成将以当前事实替换过期候选。确定继续？"
              : candidate ? "确定重新生成并替换此步骤的已保存候选？"
              : cancelledWait ? "原请求仍可能完成。重新生成可能消耗额外 AI 额度，确定继续？" : "";
            if (!warning || await ask(warning, "生成文案")) void request("generate", target);
          }}>
          {candidate || reference ? "重新生成" : "生成"}{label(target)}
        </button>
        {candidate && !edit && <>
          <button type="button" className="refresh-button" disabled={locked}
            onClick={() => setEdit({ ...target, value: withoutAdopted(candidate), original: withoutAdopted(candidate), digest: group.input_digest, facts: group.facts_version })}>编辑候选</button>
          <button type="button" className="refresh-button" disabled={locked || !!candidate.adopted}
            onClick={() => void request("adopt", target)}>{candidate.adopted ? "已采纳" : "采纳当前候选"}</button>
          {candidate.adopted && <button type="button" className="refresh-button" disabled={locked}
            onClick={() => void copyText(candidate)}>复制当前文案</button>}
        </>}
        {step === "titles" && !stale && missingTitles.length > 1 && <Button variant="secondary" size="compact"
          disabled={locked || !!edit || cancelledWait} onClick={async () => {
            if (!await ask("为当前同款组中缺少标题的 " + missingTitles.length + " 个有效来源依次生成三语标题？每个来源可能消耗一次 AI 额度。遇错停止，已保存候选保留。", "批量生成标题")) return;
            void performRequest({operation:"generate",step:"titles",expected_revision:group.revision,source_product_id:missingTitles[0]}, missingTitles);
          }}>批量补齐标题（{missingTitles.length}）</Button>}
        {writePending && <button type="button" className="refresh-button" onClick={cancelWait}>停止等待</button>}
        {readback && <button type="button" className="refresh-button" disabled={busy} onClick={() => void reload()}>重新读取云端候选</button>}
      </div>
      {busy && <p role="status">正在处理，请勿重复操作…</p>}
      {candidate && <>
        <span className="detail-eyebrow">{candidate.adopted ? "已采纳 · 可手动复制" : "云端已保存候选"}</span>
        {fields(candidate, false)}
      </>}
      {reference && <>
        <span className="detail-eyebrow">过期参考候选 · 未按当前事实确认</span>
        {fields(reference, false)}
        <button type="button" className="refresh-button" disabled={busy} onClick={() => void copyText(reference, true)}>复制参考文案</button>
      </>}
      {candidates && !edit && <GroupBatchCandidates key={[group.id,group.revision,group.input_digest,group.facts_version].join(":")}
        group={group} candidates={candidates} locked={locked || !!edit} onAdopt={adoptBatch}/>}
      {edit && <fieldset className="product-group-procurement">
        <legend>本地候选编辑</legend>
        {!editFresh && <p role="alert">事实或英文版本已变化。当前编辑仅供手动复制，不可保存到新版候选。</p>}
        {fields(edit.value, !busy && editFresh)}
        <div className="detail-actions">
          <button type="button" className="refresh-button" disabled={locked || !editFresh || !changed || editInvalid} onClick={() => void save()}>保存候选编辑</button>
          <button type="button" className="refresh-button" disabled={busy} onClick={async () => {
            if (!changed || await ask("放弃当前候选编辑？", "放弃编辑", true)) setEdit(null);
          }}>结束编辑</button>
        </div>
      </fieldset>}
    </>}
    {failure && <p role="alert" className="workspace-feedback">{failure}</p>}
    {notice && <p role="status" className="workspace-feedback">{notice}</p>}
  </fieldset>;
}
