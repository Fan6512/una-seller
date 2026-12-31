import { useConfirmation } from "./uiInteractions";
import { useEffect, useMemo, useRef, useState } from "react";
import "./afterSales.css";
import { ClaimActions } from "./ClaimActions";
import { explicitOpenFailure, readRefreshedAfterSales, readThenRefreshAfterSales, refreshAndReadAfterSales,
  type AfterSalesRefreshResult } from "./afterSalesConversation";
import { Button, Select } from "./ui";
import { Dialog, Tooltip } from "./uiInteractions";
import { authLifetime } from "./auth";
import { StoreSitePreferenceStatus, useStoreSitePreferences } from "./StoreSitePreferences";
import { storeDisplayName } from "./storeDisplayName";
import { marketplaceSiteLabel } from "./marketplaceLabels";
import { visibleStoreMarkets } from "./storeSiteVisibility";
import {
  recheckAfterSalesReply, submitAfterSalesReply, claimReplyLocked, StoreRequestError, readClaimThread, type ClaimThread, type ReplyDraftEvidence, cachedStores, listAfterSales, listStores, refreshAfterSalesConversation, openAfterSalesConversation, watchStoreList, discoverAfterSalesUnread, resolveAfterSalesOrder, translateAfterSalesText, type AfterSalesTranslationLanguage, readAfterSalesClaimEvidence, claimEvidenceRemaining, type TimedAfterSalesClaimEvidence, type AfterSalesClaimEvidence,
  type AfterSalesConversation, type AfterSalesProduct, type AfterSalesItem, type AfterSalesKind, type AfterSalesPage, type AfterSalesUnreadHint, type StoreConnection,
} from "./stores";

const kindLabels: Record<AfterSalesKind, string> = {
  question: "售前问答",
  message: "售后消息",
  claim: "投诉与纠纷",
};
const statusLabels: Record<string, string> = {
  ON_HOLD: "暂停答复",
  DELETED: "已删除",
  UNANSWERED: "待回复",
  ANSWERED: "已回复",
  CLOSED_UNANSWERED: "已关闭",
  available: "已接收",
  opened: "处理中",
  closed: "已关闭",
  resolved: "已解决",
  cancelled: "已取消",
};

// Verified platform enums and exact published reason example, never a prefix-based guess.
// https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/manage-claims
const claimStageLabels = new Map([
  ["claim", "买卖双方协商"], ["dispute", "平台介入调解"], ["recontact", "关闭后再次联系"],
  ["none", "不适用"], ["stale", "买家与平台处理"],
]);
const claimTypeLabels = new Map([
  ["mediations", "买卖双方索赔"], ["returns", "退货"], ["fulfillment", "平台履约索赔"], ["ml_case", "延迟发货取消"],
  ["cancel_sale", "卖家取消交易"], ["cancel_purchase", "买家取消购买"], ["change", "换货"], ["service", "服务取消"],
]);
const claimReasonLabels = new Map([["PNR9502", "卖家未回复"]]);
// The official reason_id categories are documented independently of individual
// reason details. Classify only the exact category + numeric code format.
function claimReasonLabel(code?: string) {
  return claimReasonLabels.get(code ?? "") ?? "具体原因未核实";
}

function RecordIdentifier({ item, prefix }: { item: AfterSalesItem; prefix: string }) {
  const details = ["子账号：" + (item.seller_id || "待核实")];
  if (item.kind === "claim") details.push(
    "阶段原码：" + (item.stage || "未返回"),
    "类型原码：" + (item.claim_type || "未返回"),
    "原因原码：" + (item.reason_code || "未返回"),
  );
  return <Tooltip<HTMLSpanElement> text={details.join(" · ")}>{binding =>
    <span {...binding} tabIndex={0}>{prefix}{item.resource_id}</span>
  }</Tooltip>;
}

function ClaimMetadataLabel({ field, code, label }: { field: string; code?: string; label: string }) {
  if (!code) return <span>{field}：{label}</span>;
  return <Tooltip<HTMLSpanElement> text={"平台原码：" + code}>{binding =>
    <span {...binding}>{field}：{label}</span>
  }</Tooltip>;
}

function formatBeijing(value?: string | null) {
  if (!value || value.startsWith("0001-")) return "时间待核实";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "时间待核实" :
    date.toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hour12: false });
}
function responsibilityLabel(item: AfterSalesItem) {
  if (item.seller_mandatory) return item.claim_evidence === "conflict" ? "卖家需处理 · 详情冲突" : "卖家需处理";
  if (!item.evidence_current || item.claim_evidence !== "verified") return "责任待核实";
  if (item.action_responsible === "buyer") return "买家负责";
  if (item.action_responsible === "mediator") return "平台处理";
  if (item.action_responsible === "seller") return "卖家负责";
  return "当前无卖家强制动作";
}
function evidenceLabel(value: string) {
  if (value === "verified") return "证据已核实";
  if (value === "incomplete") return "证据不完整";
  if (value === "conflict") return "证据冲突";
  return "证据待核实";
}

const verifiedQuestionReply = "已在美客多核实相同答复，无需重发";
const verifiedClaimReply = "已收到美客多索赔发送回执，送达及审核状态以平台为准";

function ReplyReceiptCheck({ item, onAccepted }: { item: AfterSalesItem; onAccepted?: () => void }) {
  const busyRef = useRef(false);
  const [busy, setBusy] = useState(false);
  const [accepted, setAccepted] = useState(false);
  const [message, setMessage] = useState(item.kind === "message"
    ? "这笔订单有回复待确认，先不要重发。可重新核验，或到美客多卖家中心确认原回复是否已发出。"
    : "发送结果待确认，勿重复发送");
  async function check() {
    if (busyRef.current || accepted) return;
    busyRef.current = true;
    setBusy(true);
    try {
      const lifetime = authLifetime();
      const pending = pendingReplyDraft(item, lifetime);
      const evidence = pending ? await replyDraftEvidence(pending.draft).catch(() => undefined) : undefined;
      if (lifetime.aborted) return;
      const result = await recheckAfterSalesReply(item, evidence);
      if (result.status === "accepted" && !lifetime.aborted) {
        setAccepted(true);
        setMessage(verifiedQuestionReply);
        // Only a match-fenced check can clear a locally retained attempt.
        if (pending && evidence && pending.drafts.get(pending.key) === pending.draft) {
          pending.drafts.set(pending.key, { text: "", blocked: true, result: verifiedQuestionReply, revision: pending.draft.revision });
          onAccepted?.();
        }
      }
    } catch {
      setMessage("尚未确认发送结果，请核对平台或稍后重新核验；不会重发");
    } finally {
      busyRef.current = false;
      setBusy(false);
    }
  }
  return <div className="after-sales-record-scope">
    <span role="status">{message}</span>
    {!accepted && <Button variant="outline" loading={busy} onClick={() => void check()}>重新核验</Button>}
  </div>;
}

type ReplyDraft = { text: string; result?: string; blocked?: boolean; revision?: string; sourceDraft?: string };
const replyDrafts = new WeakMap<AbortSignal, Map<string, ReplyDraft>>();
function replyDraftSession(lifetime: AbortSignal) {
  let drafts = replyDrafts.get(lifetime);
  if (!drafts) {
    drafts = new Map();
    replyDrafts.set(lifetime, drafts);
    const owned = drafts;
    lifetime.addEventListener("abort", () => owned.clear(), { once: true });
  }
  return drafts;
}

function pendingReplyDraft(item: AfterSalesItem, lifetime: AbortSignal) {
  const drafts = replyDraftSession(lifetime);
  const prefix = [item.kind, item.store_id, item.site_id, item.seller_id, item.related_id, item.resource_id];
  const matches = [...drafts].filter(([key, draft]) => draft.blocked && draft.text && draft.revision &&
    prefix.every((value, index) => JSON.parse(key)[index] === (value ?? null)));
  return matches.length === 1 ? { key: matches[0][0], draft: matches[0][1], drafts } : undefined;
}
async function replyDraftEvidence(draft: ReplyDraft): Promise<ReplyDraftEvidence> {
  // Match the Go receipt's CRLF and Unicode TrimSpace normalization.
  const normalized = draft.text.replace(/\r\n/g, "\n").replace(/^[\u0009-\u000d\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+|[\u0009-\u000d\u0020\u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+$/gu, "");
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(normalized));
  return { revision: draft.revision!, content_hash: Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, "0")).join("") };
}

function TranslationControl({source,target,onAdopt}: {source:string;target:AfterSalesTranslationLanguage;onAdopt?:(translated:string,source:string)=>void}) {
  const [translation,setTranslation] = useState<{text:string;source:string;target:AfterSalesTranslationLanguage;lifetime:AbortSignal}|null>(null);
  const lifetime=authLifetime();
  const [failed,setFailed] = useState("");
  const [busy,setBusy] = useState(false);
  const request = useRef<AbortController|null>(null);
  const current = useRef({source,target,lifetime});
  current.current={source,target,lifetime};
  const translated=translation && translation.source===source && translation.target===target && translation.lifetime===lifetime && !lifetime.aborted ? translation : null;
  useEffect(()=>{setTranslation(null);setFailed("");setBusy(false);return()=>{request.current?.abort();request.current=null;}},[source,target,lifetime]);
  async function run() {
    if(!source.trim() || Array.from(source).length>500 || request.current) return;
    const controller=new AbortController();request.current=controller;setBusy(true);setFailed("");
    try {
      const result=await translateAfterSalesText(source,target,AbortSignal.any([controller.signal,lifetime,AbortSignal.timeout(20_000)]));
      if(!controller.signal.aborted&&!lifetime.aborted&&current.current.source===source&&current.current.target===target&&current.current.lifetime===lifetime)
        setTranslation({text:result.text,source,target,lifetime});
    } catch(error) {if(!controller.signal.aborted&&!lifetime.aborted)setFailed(error instanceof Error?error.message:"翻译未完成，原文保留");}
    finally {if(request.current===controller){request.current=null;setBusy(false);}}
  }
  return <div className="after-sales-translation-control">
    <button type="button" className="refresh-button" disabled={busy||!source.trim()||Array.from(source).length>500} onClick={()=>void run()}>
      {busy?"翻译中…":target==="zh"?"翻译为中文":target==="pt"?"翻译为葡萄牙语":"翻译为西班牙语"}
    </button>
    <span>点击后将必要原文发送至已绑定的第三方翻译服务（≤500字）；请先去除姓名、地址及联系方式。</span>
    {failed&&<p role="status">{failed}</p>}
    {translated&&<><p className="after-sales-record-translation">译文：{translated.text}</p>
      {onAdopt&&<button type="button" className="refresh-button" onClick={()=>{const now=current.current;if(!translated.lifetime.aborted&&now.lifetime===translated.lifetime&&now.source===translated.source&&now.target===translated.target)onAdopt(translated.text,translated.source);}}>采用译文到回复草稿</button>}</>}
  </div>;
}

function ReplyEditor({ item, recipient, thread, onBusyChange }: {
  item: AfterSalesItem; recipient: string; thread?: ClaimThread; onBusyChange?: (busy: boolean) => void;
}) {
  const ask = useConfirmation();
  const lifetime = authLifetime();
  const draftKey = JSON.stringify([item.kind, item.store_id, item.site_id, item.seller_id,
    item.related_id, item.resource_id, recipient, thread?.seller_role, thread?.receiver_role]);
  const drafts = replyDraftSession(lifetime);
  const revision = thread?.revision ?? item.resource_id;
  const initial = drafts.get(draftKey);
  const acceptedBefore = initial?.result === verifiedClaimReply || initial?.result === verifiedQuestionReply;
  const [step, setStep] = useState<"closed" | "edit" | "review" | "sending" | "done">(initial?.blocked && (!acceptedBefore || initial.revision === revision) ? "done" : "closed");
  const [text, setText] = useState(initial?.text ?? "");
  const currentText=useRef(text);
  const [originalDraft,setOriginalDraft]=useState(initial?.sourceDraft ?? "");
  const originalDraftRef=useRef(originalDraft);
  const [targetLanguage,setTargetLanguage]=useState<"es"|"pt"|"">(item.site_id==="MLB"?"pt": ["MLA","MLC","MCO","MLM"].includes(item.site_id)?"es":"");

  const [result, setResult] = useState(acceptedBefore && initial?.revision !== revision ? "" : initial?.result ?? "");
  function keepDraft(value: string, message?: string, blocked = false) {
    if (lifetime.aborted) return;
    if (!value && !blocked) drafts.delete(draftKey);
    else drafts.set(draftKey, { text: value, result: message, blocked, revision, sourceDraft:value?originalDraftRef.current:undefined });
  }
  function editText(value: string) { currentText.current=value; setText(value); keepDraft(value); }
  useEffect(() => {
    onBusyChange?.(step === "sending");
    return () => onBusyChange?.(false);
  }, [step, onBusyChange]);
  const submitted = useRef(false);
  const length = Array.from(text).length;
  async function send() {
    if (lifetime.aborted || submitted.current || step !== "review") return;
    submitted.current = true;
    setStep("sending");
    const unknown = item.kind === "claim" ? claimReplyLocked : "发送结果待确认，请先到平台查看，勿重复发送";
    keepDraft(text, unknown, true);
    try {
      const response = await submitAfterSalesReply(item, text, thread);
      if (lifetime.aborted) return;
      const accepted = response.status === "accepted";
      const message = accepted ? (item.kind === "claim" ? verifiedClaimReply : verifiedQuestionReply) : unknown;
      setResult(message);
      if (accepted) {
        keepDraft("", message, true);
        setText("");
      } else keepDraft(text, message, true);
    } catch (e) {
      if (lifetime.aborted) return;
      const message = e instanceof StoreRequestError && (e.code.startsWith("after_sales_") || ["store_read_only","store_operations_paused","store_messages_paused"].includes(e.code)) ? e.message : unknown;
      setResult(message);
      // Only explicit pre-dispatch refusals may be edited and manually retried
      // after the current platform/permission checks are refreshed.
      const refused = e instanceof StoreRequestError && ["store_read_only","store_operations_paused","store_messages_paused",
        "after_sales_disabled","after_sales_invalid","after_sales_scope","after_sales_history_changed",
        "after_sales_conversation_blocked","after_sales_conversation_unverified","after_sales_reply_history_too_long",
        "after_sales_translation_pending"].includes(e.code);
      keepDraft(text, message, !refused);
    }
    setStep("done");
  }
  if (step === "done") return <div className="after-sales-record-answer">
    {result === "发送结果待确认，请先到平台查看，勿重复发送" && item.kind !== "claim"
      ? <ReplyReceiptCheck item={item} onAccepted={() => { keepDraft("", verifiedQuestionReply, true); setText(""); setResult(verifiedQuestionReply); }} /> : <p role="status" className="after-sales-data-note">{result}</p>}
    {text && <><span>本次回复草稿已保留，不会自动重发。</span><p className="after-sales-record-body">{text}</p>{originalDraft&&<p className="after-sales-record-translation">采用译文前的草稿：{originalDraft}</p>}</>}
  </div>;
  if (step === "closed") return <div><Button variant="outline" onClick={() => setStep("edit")}>{text ? "继续编辑回复" : "回复"}</Button></div>;
  return <section className="after-sales-record-answer" aria-label="回复编辑" data-motion-entry="content">
    {step === "edit" && result && <p role="status">{result}</p>}
    <span>{recipient} · {marketplaceSiteLabel(item.site_id)} · 记录 {item.resource_id}</span>
    {step === "edit" ? <>
      <textarea autoFocus aria-label="回复正文" rows={4} value={text} onChange={e => editText(e.currentTarget.value)} />
      <label className="after-sales-translation-language">目标语言 <select aria-label="回复翻译语言" value={targetLanguage} onChange={event=>setTargetLanguage(event.currentTarget.value as "es"|"pt"|"")}>
        <option value="">选择语言</option><option value="es">西班牙语</option><option value="pt">葡萄牙语</option></select></label>
      {targetLanguage&&<TranslationControl source={text} target={targetLanguage} onAdopt={(translated,source)=>{if(currentText.current===source){if(!originalDraftRef.current){originalDraftRef.current=source;setOriginalDraft(source);}editText(translated);}}}/>}
      {originalDraft&&<div><p className="after-sales-record-translation">采用译文前的草稿：{originalDraft}</p><button type="button" className="refresh-button" onClick={()=>editText(originalDraft)}>恢复原草稿</button></div>}
      <span>{length} / 2000 字符 · 关闭当前详情保留未发送草稿（本次登录）</span>
      <div className="after-sales-record-scope">
        <Button disabled={!text.trim() || length > 2000} onClick={() => setStep("review")}>核对回复</Button>
        <Button variant="ghost" onClick={async () => {
          if (text.trim() && !await ask("放弃这条回复草稿？已输入的内容将无法恢复。", "放弃草稿", true)) return;
          originalDraftRef.current=""; setOriginalDraft(""); editText(""); setResult(""); setStep("closed");
        }}>{text.trim() ? "放弃草稿" : "取消"}</Button>
      </div>
    </> : <>
      <p className="after-sales-record-body">{text}</p>
      <div className="after-sales-record-scope">
        <Button loading={step === "sending"} onClick={() => void send()}>确认发送至美客多</Button>
        <Button disabled={step === "sending"} variant="ghost" onClick={() => setStep("edit")}>返回修改</Button>
      </div>
    </>}
  </section>;
}

function claimRole(role: string, seller: string) {
  if (role === seller) return "本店";
  return ({ mediator: "平台调解员", complainant: "申诉方", respondent: "被申诉方" } as Record<string, string>)[role] ?? "其他参与方";
}

const claimThreadCache = new WeakMap<AbortSignal, Map<string, ClaimThread>>();
function claimThreadSession(lifetime: AbortSignal) {
  let threads = claimThreadCache.get(lifetime);
  if (!threads) {
    threads = new Map(); claimThreadCache.set(lifetime, threads);
    const owned = threads;
    lifetime.addEventListener("abort", () => owned.clear(), { once: true });
  }
  return threads;
}

function ClaimMessages({ item, onReadBusy, onReplyBusy }: { item: AfterSalesItem; onReadBusy?: (busy: boolean) => void; onReplyBusy?: (busy: boolean) => void }) {
  const lifetime = authLifetime();
  const threads = claimThreadSession(lifetime);
  const key = JSON.stringify([item.store_id, item.site_id, item.seller_id, item.resource_id, item.checked_at]);
  const [thread, setThread] = useState<ClaimThread | undefined>(() => threads.get(key));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => { onReadBusy?.(busy); return () => onReadBusy?.(false); }, [busy, onReadBusy]);
  async function load() {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    setThread(undefined);
    threads.delete(key);
    setError("");
    try {
      const pending = pendingReplyDraft(item, lifetime);
      const evidence = pending ? await replyDraftEvidence(pending.draft).catch(() => undefined) : undefined;
      if (controller.signal.aborted || lifetime.aborted) return;
      const result = await readClaimThread(item, AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]), evidence);
      if (!controller.signal.aborted && !lifetime.aborted) {
        if (pending && evidence && pending.drafts.get(pending.key) === pending.draft) {
          if (result.draft_receipt_state === "accepted") {
            pending.drafts.set(pending.key, { text: "", blocked: true, result: verifiedClaimReply, revision: pending.draft.revision });
          } else if (result.draft_receipt_state === "rejected" && result.reply_state === "rejected" && result.can_reply) {
            pending.drafts.set(pending.key, { ...pending.draft, blocked: false, result: "平台确认原回复未被接受。草稿保留，需重新核对并手动确认。" });
          }
        }
        threads.set(key, result);
        if (threads.size > 30) threads.delete(threads.keys().next().value!);
        setThread(result);
      }
    } catch (e) {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "索赔对话读取失败");
    } finally {
      request.current = null;
      setBusy(false);
    }
  }
  return <section aria-label="索赔对话" aria-busy={busy}>
    <div className="after-sales-record-scope">
      <button type="button" className="refresh-button" disabled={busy} onClick={() => void load()}>
        {busy ? "正在读取…" : thread ? "更新平台对话（可能标为已读）" : "读取平台对话（可能标为已读）"}
      </button>
      读取可能改变平台已读状态，仅显示文本。{thread && " 当前为本次登录已读取的对话；发送前仍需重新核实。"}
    </div>
    {error && <p role="alert" className="after-sales-error">{error}</p>}
    {thread && (thread.messages.length === 0 ? <p role="status">本次未返回索赔消息</p> :
      thread.messages.map((m, index) => <div key={index} className="after-sales-record-answer">
        <span>{claimRole(m.sender_role, thread.seller_role)} 发给 {claimRole(m.receiver_role, thread.seller_role)} · {formatBeijing(m.date_created)}</span>
        <p className="after-sales-record-body">{m.message || "暂无可展示正文"}</p>
        {m.translated_message && <p className="after-sales-record-translation">平台译文：{m.translated_message}</p>}
        {m.message && m.sender_role !== thread.seller_role && <TranslationControl source={m.message} target="zh"/>}
      </div>))}
    {thread?.ambiguous_messages && <p role="status">有消息的参与方无法核实，正文未显示，暂不能回复。</p>}
    {thread?.reply_state && !item.reply_state && <p role="status">{thread.reply_state === "accepted" ? verifiedClaimReply :
      thread.reply_state === "rejected" ? (thread.can_reply ? "美客多明确拒绝了上次发送。处理授权后，可再手动确认一次。" : "美客多明确拒绝了发送，工作台不再重试。") : claimReplyLocked}</p>}
    {thread?.can_reply && thread.receiver_role &&
      <ReplyEditor key={thread.revision + ":" + (thread.draft_receipt_state ?? "")} item={item} thread={thread}
        recipient={"索赔回复给" + claimRole(thread.receiver_role, thread.seller_role)} onBusyChange={onReplyBusy} />}
  </section>;
}

function AfterSalesRecord({ item, storeName, onOpenConversation, onOpenClaim, packReady, onReplyBusy }: {
  packReady: boolean; onReplyBusy?:(busy:boolean)=>void;
  item: AfterSalesItem; storeName: string; onOpenConversation?: (value: AfterSalesConversation) => void; onOpenClaim?: (item: AfterSalesItem) => void;
}) {
  return <article className={"after-sales-record" + (item.kind === "claim" ? " after-sales-claim-card" : "")}
    onClick={event => { if (item.kind === "claim" && !(event.target instanceof Element && event.target.closest("button,a,input,textarea,select,[tabindex]"))) onOpenClaim?.(item); }}>
    <div className="after-sales-record-top">
      <div className="after-sales-record-tags">
        <span className="after-sales-kind-tag">{kindLabels[item.kind]}</span>
        <span className="after-sales-status-tag">{statusLabels[item.status] || item.status || "状态待确认"}</span>
        {item.kind === "message" && <span className="after-sales-direction-tag">
          {item.direction === "incoming" ? "买家发来" : item.direction === "outgoing" ? "卖家发出" : "方向待确认"}
        </span>}
        {item.kind === "claim" && <span className="after-sales-direction-tag">{responsibilityLabel(item)}</span>}
      </div>
      <time>{item.time_kind === "updated" ? "平台更新 " : "创建 "}{formatBeijing(item.created_at)}</time>
    </div>
    <div className="after-sales-record-scope">
      {storeName} · {marketplaceSiteLabel(item.site_id)} · {item.related_id ? "关联 " + item.related_id : "无关联编号"}
      <RecordIdentifier item={item} prefix="记录 ID：" />
      {onOpenConversation && item.kind === "message" && /^[0-9]{1,30}$/.test(item.related_id) && item.related_id !== "0" &&
        /^[0-9]{1,30}$/.test(item.seller_id) && item.seller_id !== "0" &&
        <button type="button" className="refresh-button" onClick={() => onOpenConversation({
          storeId: item.store_id, siteId: item.site_id, sellerId: item.seller_id, packId: item.related_id,
        })}>查看本单消息</button>}
    </div>
    {item.kind !== "claim" && <>
      {item.body && <p className="after-sales-record-body">{item.body}</p>}
      {item.body && (item.kind==="question"||item.direction==="incoming") && <TranslationControl source={item.body} target="zh"/>}
      {item.translated_body && item.translated_body !== item.body &&
        <p className="after-sales-record-translation">{item.translated_body}</p>}
      {item.answer && <div className="after-sales-record-answer">
        <span>平台记录的回复</span>
        <p>{item.answer}</p>
      </div>}
    </>}
    {item.kind === "claim" && <div className="after-sales-claim-meta">
      <span>状态：{statusLabels[item.status] || item.status || "待确认"}</span>
      <ClaimMetadataLabel field="阶段" code={item.stage} label={claimStageLabels.get(item.stage ?? "") ?? "待核实"} />
      <ClaimMetadataLabel field="类型" code={item.claim_type} label={claimTypeLabels.get(item.claim_type ?? "") ?? "待核实"} />
      <ClaimMetadataLabel field="原因" code={item.reason_code} label={claimReasonLabel(item.reason_code)} />
      <span>责任证据：{evidenceLabel(item.claim_evidence)}</span>
      <span>核验：{formatBeijing(item.checked_at)}</span>
      {item.due_at && <span>{item.due_kind === "resource" ? "卖家强制动作期限：" : item.evidence_current && item.claim_evidence === "verified" ? "详情核实期限：" : "详情期限（待核实）：" }{formatBeijing(item.due_at)}</span>}
    </div>}
    {item.kind === "message" && packReady && item.can_reply &&
      <ReplyEditor key={item.checked_at} item={item} recipient={"订单包 " + item.related_id + " 的买家"} onBusyChange={onReplyBusy} />}
    {item.reply_state === "unknown" && item.kind !== "claim" && (item.kind === "question" || item.direction === "incoming") ? <ReplyReceiptCheck key={item.checked_at} item={item} /> : item.reply_state && <p role="status">{item.reply_state === "accepted" ? (item.kind === "claim" ? verifiedClaimReply : verifiedQuestionReply) : item.kind === "claim" ? claimReplyLocked : item.reply_state === "verifying" ? "正在核验，发送结果待确认，勿重复发送" : "发送结果待确认，请到平台核实，勿重复发送"}</p>}
    {item.kind === "question" && item.can_reply && <ReplyEditor key={item.checked_at} item={item} recipient="售前公开答复" />}
    {item.kind === "claim" && <div><Button variant="outline" size="compact" onClick={() => onOpenClaim?.(item)}>查看详情</Button></div>}
  </article>;
}

function ProductThumbnail({ product }: { product: AfterSalesProduct }) {
  const [failed, setFailed] = useState(false);
  const src = product.product_image_url;
  let safe = false;
  if (src) {
    try { const url = new URL(src); safe = url.protocol === "https:" && !url.username && !url.password &&
      !url.port && (url.hostname === "mlstatic.com" || url.hostname.endsWith(".mlstatic.com")); } catch { /* not a confirmed image */ }
  }
  useEffect(() => setFailed(false), [src]);
  return <span className="after-sales-thumb">{safe && src && !failed
    ? <img src={src} alt="" loading="lazy" referrerPolicy="no-referrer" onError={() => setFailed(true)} />
    : <span aria-label="暂无核实商品图">暂无图片</span>}</span>;
}

function productScope(product: AfterSalesProduct, fallback: string) {
  return product.order_id ? "订单 " + product.order_id : product.item_id ? "商品 " + product.item_id : fallback;
}

function AfterSalesSummary({ item, storeName, onOpen, evidence }: { item: AfterSalesItem; storeName: string; onOpen: () => void; evidence?:AfterSalesClaimEvidence }) {
  const canOpen = item.kind !== "message" || /^[0-9]{1,30}$/.test(item.related_id) && item.related_id !== "0" && /^[0-9]{1,30}$/.test(item.seller_id) && item.seller_id !== "0";
  const snippet = item.kind === "claim" ? (evidence?.reason_detail || claimReasonLabel(item.reason_code)) :
    item.body || item.answer || "尚未取得可确认的对话内容";
  return <article className="after-sales-summary" onClick={event => {
    if (canOpen && !(event.target instanceof Element && event.target.closest("button,a,[tabindex]"))) onOpen();
  }}>
    <ProductThumbnail product={item} />
    <div className="after-sales-summary-content">
      <strong>{item.product_title || "商品待核实"}</strong>
      <span>{storeName} · {marketplaceSiteLabel(item.site_id)} · {productScope(item, item.kind === "question" ? "商品待核实" : "订单待核实")}</span>
      <p>{snippet}</p>
    </div>
    <div className="after-sales-summary-status">
      <time>{formatBeijing(item.created_at)}</time>
      <span className="after-sales-status-tag">{statusLabels[item.status] || item.status || "状态待核实"}</span>
      {evidence?.affects_reputation==="affected"&&<span className="after-sales-reputation-affected">已确认影响绩效</span>}
      <Button variant="outline" size="compact" disabled={!canOpen} onClick={onOpen}>{item.kind === "message" ? "查看本单消息" : "查看详情"}</Button>
    </div>
  </article>;
}

function QuestionDetail({item,storeName,close}: {item:AfterSalesItem;storeName:string;close:()=>void}) {
  const [busy,setBusy] = useState(false);
  const [composing,setComposing] = useState(false);
  const [closeError,setCloseError] = useState("");
  return <Dialog open title="售前问答详情" description={storeName + " · " + (marketplaceSiteLabel(item.site_id))}
    closeDisabled={busy || composing} onRequestClose={close} onUnavailable={close} onCloseFailure={()=>setCloseError("暂时无法关闭详情，请稍后重试。")}>
    <div className="after-sales-question-detail" onCompositionStart={()=>setComposing(true)} onCompositionEnd={()=>setComposing(false)}>
      <div className="after-sales-product-strip"><ProductThumbnail product={item}/><div><strong>{item.product_title || "商品待核实"}</strong><p>{productScope(item,"商品待核实")}</p></div></div>
      <RecordIdentifier item={item} prefix="记录 ID：" />
      {item.body && <p className="after-sales-record-body">{item.body}</p>}
      {item.body && <TranslationControl source={item.body} target="zh"/>}
      {item.translated_body && item.translated_body !== item.body && <p className="after-sales-record-translation">{item.translated_body}</p>}
      {item.answer && <div className="after-sales-record-answer"><span>平台记录的回复</span><p>{item.answer}</p></div>}
      {item.reply_state === "unknown" ? <ReplyReceiptCheck item={item}/> : item.can_reply && <ReplyEditor item={item} recipient="售前公开答复" onBusyChange={setBusy}/>}
      {closeError&&<p role="alert">{closeError}</p>}<Button variant="outline" disabled={busy || composing} onClick={close}>关闭详情</Button>
    </div>
  </Dialog>;
}

function claimKey(item: AfterSalesItem) {
  return JSON.stringify([item.kind, item.store_id, item.site_id, item.seller_id, item.resource_id]);
}

function ClaimDetail({ item, storeName, close, evidence, onEvidence }: { item: AfterSalesItem; storeName: string; close: () => void; evidence?:AfterSalesClaimEvidence; onEvidence:(value:TimedAfterSalesClaimEvidence)=>void }) {
  const [readBusy, setReadBusy] = useState(false);
  const [evidenceError,setEvidenceError]=useState("");
  const [evidenceBusy,setEvidenceBusy]=useState(false);
  const proofRequest=useRef<AbortController|null>(null);
  useEffect(()=>()=>proofRequest.current?.abort(),[]);
  async function verifyEvidence() {
    if(proofRequest.current) return;
    const controller=new AbortController();proofRequest.current=controller;setEvidenceBusy(true);setEvidenceError("");
    const lifetime=authLifetime();
    try {
      const proof=await readAfterSalesClaimEvidence(item,AbortSignal.any([controller.signal,lifetime,AbortSignal.timeout(20_000)]));
      if(!controller.signal.aborted&&!lifetime.aborted) {
        if(proof.claim_checked_at!==item.checked_at||proof.reason_id!==item.reason_code) throw Error("索赔本地证据已有变化，请刷新列表。");
        onEvidence(proof);
      }
    } catch(e) { if(!controller.signal.aborted&&!lifetime.aborted) setEvidenceError(e instanceof Error?e.message:"平台证据未核实"); }
    finally {if(proofRequest.current===controller){proofRequest.current=null;setEvidenceBusy(false);}}
  }
  const [replyBusy, setReplyBusy] = useState(false);
  const [actionBusy, setActionBusy] = useState(false);
  const [composing, setComposing] = useState(false);
  const [error, setError] = useState("");
  const closeDisabled = readBusy || replyBusy || actionBusy || composing || evidenceBusy;
  return <Dialog open title="投诉与纠纷详情" description={storeName + " · " + (marketplaceSiteLabel(item.site_id)) + " · 索赔 " + item.resource_id}
    closeDisabled={closeDisabled} onRequestClose={close}
    onUnavailable={close} onCloseFailure={() => setError("暂时无法关闭详情，请稍后重试。")}>
    <div className="after-sales-claim-dialog"
      onCompositionStart={() => setComposing(true)} onCompositionEnd={() => setComposing(false)}
      onKeyDownCapture={event => { if (event.key === "Escape" && (composing || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229)) {
        event.preventDefault(); event.stopPropagation();
      } }}>
      <aside className="after-sales-claim-details">
        <div className="after-sales-product-strip"><ProductThumbnail product={item}/><div><strong>{item.product_title || "商品待核实"}</strong><p>{productScope(item,"订单待核实")}</p></div></div>
        <h3>订单与索赔</h3>
        <RecordIdentifier item={item} prefix="记录 ID：" />
        <dl>
          <dt>店铺</dt><dd>{storeName}</dd>
          <dt>站点</dt><dd>{marketplaceSiteLabel(item.site_id)}</dd>
          <dt>关联资源</dt><dd>{item.related_id || "待核实"}</dd>
          <dt>关联订单 / 商品</dt><dd>{productScope(item,"待核实")}</dd>
          <dt>状态</dt><dd>{statusLabels[item.status] || item.status || "待核实"}</dd>
          <dt>阶段</dt><dd>{claimStageLabels.get(item.stage ?? "") ?? "待核实"}</dd>
          <dt>类型</dt><dd>{claimTypeLabels.get(item.claim_type ?? "") ?? "待核实"}</dd>
          <dt>原因</dt><dd>{evidence?.reason_detail || claimReasonLabel(item.reason_code)}</dd>
          <dt>原因原码</dt><dd>{item.reason_code || "未返回"}</dd>
          <dt>责任</dt><dd>{responsibilityLabel(item)}</dd>
          <dt>责任证据</dt><dd>{evidenceLabel(item.claim_evidence)}</dd>
          <dt>核验时间</dt><dd>{formatBeijing(item.checked_at)}</dd>
          <dt>{item.due_kind === "resource" ? "卖家强制动作期限" : "详情期限"}</dt><dd>{item.due_at ? formatBeijing(item.due_at) : "待核实"}</dd>
        </dl>
        <p className="after-sales-data-note">缺少平台证据时，不推断订单、商品、责任或截止时间。</p>
        {evidence?.reason_detail && <TranslationControl source={evidence.reason_detail} target="zh"/>}
        {evidence?.affects_reputation==="affected" && <p className="after-sales-reputation-affected">已确认影响绩效</p>}
        {evidence?.affects_reputation==="not_affected" && <p role="status">本次核实：不影响绩效</p>}
        {evidence?.affects_reputation==="not_applies" && <p role="status">本次核实：不适用</p>}
        {!evidence?.affects_reputation && <p role="status">绩效影响未核实</p>}
        {evidence?.has_incentive===true&&<p>平台提供及时妥善处理的激励机会，不代表已免除绩效影响。</p>}
        {evidence?.reputation_due_date&&<p>绩效处理期限：{formatBeijing(evidence.reputation_due_date)}</p>}
        <Button variant="outline" loading={evidenceBusy} disabled={!item.can_read_claim_evidence} onClick={()=>void verifyEvidence()}>核实原因与绩效</Button>
        {evidenceError&&<p role="alert">{evidenceError}</p>}
      </aside>
      <div className="after-sales-claim-dialog-main">
        <h3>索赔对话</h3>
        {item.can_read_claim ? <ClaimMessages item={item} onReadBusy={setReadBusy} onReplyBusy={setReplyBusy} />
          : <p className="after-sales-data-note">当前未开放索赔对话读取，请检查店铺状态、只读保护及索赔读取开关。点击详情不会访问美客多。</p>}
        <h3>解决方案与操作回执</h3>
        {item.can_claim_actions ? <ClaimActions item={item} onBusyChange={setActionBusy} />
          : <p className="after-sales-data-note">当前未开放索赔处理操作。店铺只读或相关开关关闭时不能执行；即使启用，也须核实美客多当前允许的操作。</p>}
        <p className="after-sales-data-note">仅显示已核实的操作回执。暂无完整平台日志时，不推断处理结果；退款、调解和回复须单独确认。</p>
      </div>
      <footer className="after-sales-claim-dialog-footer">
        <span>{error || "关闭详情保留本次登录的未发送回复草稿；不会自动发送。"}</span>
        <Button disabled={closeDisabled} onClick={close}>关闭详情</Button>
      </footer>
    </div>
  </Dialog>;
}

type RefreshState =
  | { kind: "local" | "syncing" | "rereading" }
  | { kind: "success" | "readback_failed"; result: AfterSalesRefreshResult }
  | { kind: "refresh_failed"; error: string; history: boolean }
  | { kind: "open_not_dispatched" | "open_unknown"; error: string };

type ConversationAttempt = { scopeKey: string } & (
  | { kind: "initial" }
  | { kind: "enter_open" }
  | { kind: "refresh"; historyCursor?: string }
  | { kind: "open" }
  | { kind: "readback"; result: AfterSalesRefreshResult }
);

const unknownConversationOpens = new WeakMap<AbortSignal, Set<string>>();
function uncertainConversationScopes(lifetime: AbortSignal) {
  let scopes = unknownConversationOpens.get(lifetime);
  if (!scopes) { scopes = new Set(); unknownConversationOpens.set(lifetime, scopes); }
  return scopes;
}
export default function AfterSalesPage({ initialConversation = null, initialOpenIntent }: { initialConversation?: AfterSalesConversation | null; initialOpenIntent?: { consumed:boolean } }) {
  const [stores, setStores] = useState<StoreConnection[]>(() => cachedStores() ?? []);
  const [storeId, setStoreId] = useState("");
  const { hidden } = useStoreSitePreferences();
  const [siteId, setSiteId] = useState("");
  const [kind, setKind] = useState<AfterSalesKind>(initialConversation ? "message" : "claim");
  const [conversation, setConversation] = useState<AfterSalesConversation | null>(initialConversation);
  const [refreshState, setRefreshState] = useState<RefreshState>({ kind: "local" });
  const [items, setItems] = useState<AfterSalesItem[]>([]);
  const [listSnapshot, setListSnapshot] = useState<AfterSalesItem[]>([]);
  const [conversationReplyBusy,setConversationReplyBusy]=useState(false);
  const [conversationComposing,setConversationComposing]=useState(false);
  const [indexBusy, setIndexBusy] = useState(false);
  const indexController = useRef<AbortController | null>(null);
  const [indexStatus, setIndexStatus] = useState("");
  const [orderLookup, setOrderLookup] = useState("");
  const [selectedClaim, setSelectedClaim] = useState("");
  const [claimProofs,setClaimProofs]=useState<Record<string,TimedAfterSalesClaimEvidence>>({});
  useEffect(()=>{
    const lifetime=authLifetime();
    const clear=()=>setClaimProofs({});
    lifetime.addEventListener("abort",clear,{once:true});
    return()=>lifetime.removeEventListener("abort",clear);
  },[]);
  useEffect(()=>{
    const proofs=Object.values(claimProofs);
    if(!proofs.length)return;
    let timer:number|undefined;
    const refresh=()=>{
      window.clearTimeout(timer);
      const remaining=proofs.map(claimEvidenceRemaining);
      if(remaining.some(ms=>ms<=0)){
        setClaimProofs(prev=>Object.fromEntries(Object.entries(prev).filter(([,value])=>claimEvidenceRemaining(value)>0)));
      } else {
        timer=window.setTimeout(refresh,Math.ceil(Math.min(...remaining)));
      }
    };
    refresh();
    window.addEventListener("focus",refresh);
    document.addEventListener("visibilitychange",refresh);
    return()=>{window.clearTimeout(timer);window.removeEventListener("focus",refresh);document.removeEventListener("visibilitychange",refresh);};
  },[claimProofs]);
  function proofFor(item:AfterSalesItem) {
    const proof=claimProofs[claimKey(item)];
    if(!proof||proof.claim_checked_at!==item.checked_at||proof.reason_id!==item.reason_code) return undefined;
    return claimEvidenceRemaining(proof)>0 ? proof:undefined;
  }
  function rememberProof(item:AfterSalesItem,proof:TimedAfterSalesClaimEvidence) {
    setClaimProofs(prev=>{
      const key=claimKey(item);
      const old=prev[key];
      if(old && old.claim_checked_at===proof.claim_checked_at && old.reason_id===proof.reason_id && claimEvidenceRemaining(old)>0) {
        // Preserve previously verified fields only until their older timestamp expires.
        const retainReason=!proof.reason_detail&&!!old.reason_detail;
        const retainReputation=!proof.affects_reputation&&!!old.affects_reputation;
        if(retainReason||retainReputation) {
          return {...prev,[key]:{
            ...proof,
            ...(retainReason?{reason_detail:old.reason_detail}:{}),
            ...(retainReputation?{affects_reputation:old.affects_reputation,has_incentive:old.has_incentive,reputation_due_date:old.reputation_due_date}:{}),
            checked_at:old.checked_at,
            expiresMono:Math.min(old.expiresMono,proof.expiresMono),
            expiresWall:Math.min(old.expiresWall,proof.expiresWall)
          }};
        }
      }
      return {...prev,[key]:proof};
    });
  }
  const [canOpen, setCanOpen] = useState(false);
  const [unreadHints, setUnreadHints] = useState<AfterSalesUnreadHint[]>([]);
  const [nextCursor, setNextCursor] = useState("");
  const [loading, setLoading] = useState(true);
  const [requestScope, setRequestScope] = useState("");
  const [attempt, setAttempt] = useState<ConversationAttempt | null>(() =>
    initialConversation && initialOpenIntent && !initialOpenIntent.consumed
      ? {scopeKey:JSON.stringify({storeId:initialConversation.storeId,siteId:initialConversation.siteId,kind:"message",conversation:initialConversation}),kind:"enter_open"}
      : null);
  useEffect(()=>{if(initialOpenIntent) initialOpenIntent.consumed=true;},[initialOpenIntent]);
  const presentedScope = useRef("");
  const dispatchedOpen = useRef<ConversationAttempt | null>(null);
  const [storeError, setStoreError] = useState("");
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState("");
  const loadMoreController = useRef<AbortController | null>(null);

  useEffect(() => {
    let active = true;
    const unwatch = watchStoreList((next) => { if (active) setStores(next); });
    void listStores().then((next) => { if (active) setStores(next); })
      .catch((e) => { if (active) setStoreError(e instanceof Error ? e.message : "无法读取店铺列表"); });
    return () => { active = false; unwatch(); };
  }, []);

  const siteOptions = useMemo(() => {
    const scope = storeId ? stores.filter((store) => store.id === storeId) : stores;
    const sites = new Set<string>();
    for (const store of scope) {
      for (const market of visibleStoreMarkets(hidden, store.id, store.marketplaces)) sites.add(market.site_id);
    }
    return [...sites].sort();
  }, [hidden, stores, storeId]);
  const storeNames = useMemo(() => new Map(stores.map(store => [store.id, storeDisplayName(store)])), [stores]);
  const effectiveSite = siteOptions.includes(siteId) ? siteId : "";
  const queryStore = conversation?.storeId ?? storeId;
  const querySite = conversation?.siteId ?? effectiveSite;
  const query = useMemo(() => ({
    storeId: queryStore,
    siteId: querySite,
    kind,
    conversation: conversation ?? undefined,
  }), [conversation, querySite, kind, queryStore]);
  const scopeKey = JSON.stringify(query);
  const reading = loading || requestScope !== scopeKey;
  const updating = refreshState.kind === "syncing" || refreshState.kind === "rereading";
  const selected = !reading && !conversation ? items.find(item => claimKey(item) === selectedClaim) : undefined;
  const claim = selected?.kind === "claim" ? selected : undefined;
  const question = selected?.kind === "question" ? selected : undefined;
  function enterConversation(scope: AfterSalesConversation) {
    setListSnapshot(items);
    setConversation(scope);
    setAttempt({scopeKey: JSON.stringify({storeId: scope.storeId, siteId: scope.siteId, kind: "message", conversation: scope}), kind:"enter_open"});
  }
  useEffect(() => () => indexController.current?.abort(), [storeId,effectiveSite,kind]);
  async function discover() {
    if (!storeId || indexController.current) return;
    const controller = new AbortController();
    indexController.current = controller; setIndexBusy(true); setIndexStatus("");
    try {
      const result = await discoverAfterSalesUnread(storeId, AbortSignal.any([controller.signal, AbortSignal.timeout(25_000)]));
      if (controller.signal.aborted) return;
      setIndexStatus(result.status === "empty" ? "本次未返回未读索引（历史提示仍保留）" :
        result.status === "unmatched" ? "未读索引未匹配本地已核实订单，请先同步订单" : "已检查未读索引；仅显示归属核实的提示");
      setAttempt({scopeKey,kind:"initial"});
    } catch(e) { if (!controller.signal.aborted) setIndexStatus(e instanceof Error ? e.message : "未读检查失败"); }
    finally { if(indexController.current===controller){indexController.current=null;setIndexBusy(false);} }
  }
  async function findOrder() {
    if (!storeId || !/^[0-9]{1,30}$/.test(orderLookup) || orderLookup === "0" || indexController.current) return;
    const controller = new AbortController();
    indexController.current = controller; setIndexBusy(true);setIndexStatus("");
    try {
      const result = await resolveAfterSalesOrder(storeId, orderLookup, AbortSignal.any([controller.signal,AbortSignal.timeout(15_000)]));
      if(!controller.signal.aborted) {
        if(effectiveSite&&result.site_id!==effectiveSite) throw Error("订单站点与当前筛选不一致");
        enterConversation({storeId:result.store_id, siteId:result.site_id, sellerId:result.seller_id, packId:result.pack_id});
      }
    } catch(e) {if(!controller.signal.aborted) setIndexStatus(e instanceof Error ? e.message : "没有唯一可信的订单包");}
    finally { if(indexController.current===controller){indexController.current=null;setIndexBusy(false);} }
  }

  useEffect(() => {
    if (siteId && !siteOptions.includes(siteId)) setSiteId("");
  }, [siteId, siteOptions]);

  useEffect(() => {
    const controller = new AbortController();
    loadMoreController.current?.abort();
    loadMoreController.current = null;
    const sameScope = presentedScope.current === scopeKey;
    const retry = attempt?.scopeKey === scopeKey && (sameScope || attempt.kind === "enter_open") ? attempt : null;
    setRequestScope(scopeKey);
    setLoading(!sameScope);
    setLoadingMore(false);
    setError("");
    setRefreshState({ kind: "local" });
    if (!sameScope) {
      presentedScope.current = "";
      setItems([]);
      setSelectedClaim("");
      setCanOpen(false);
      setUnreadHints([]);
      setNextCursor("");
    }
    const read = () => listAfterSales({ ...query, limit: 50 },
      AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]));
    const options = {
      signal: controller.signal, read,
      present: (page: AfterSalesPage) => {
        presentedScope.current = scopeKey;
        setItems(page.items);
        setCanOpen(Boolean(page.can_open));
        setUnreadHints(page.unread_hints ?? []);
        setNextCursor(page.next_cursor ?? "");
      },
      complete: (result: AfterSalesRefreshResult) => setRefreshState({ kind: "success", result }),
      readbackFailed: (result: AfterSalesRefreshResult) => setRefreshState({ kind: "readback_failed", result }),
    };
    const scope = query.conversation;
    async function load() {
      if (retry?.kind === "readback") {
        setRefreshState({ kind: "rereading" });
        await readRefreshedAfterSales(options, retry.result);
      } else if (scope) {
        const explicit = retry?.kind === "open" || retry?.kind === "enter_open";
        const unknownScopes = uncertainConversationScopes(authLifetime());
        if (explicit) {
          if (dispatchedOpen.current === retry || unknownScopes.has(scopeKey)) {
            // A prior attempt's effect was retired; only local readback is safe.
            setRefreshState(explicitOpenFailure(""));
            const page = await read();
            if (!controller.signal.aborted) options.present(page);
            return;
          }
        }
        const historyCursor = retry?.kind === "refresh" ? retry.historyCursor : undefined;
        const flow = {
          ...options,
          refresh: () => explicit
            ? (() => {
                dispatchedOpen.current = retry;
                unknownScopes.add(scopeKey);
                return openAfterSalesConversation(scope, AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]))
                  .then(result => { unknownScopes.delete(scopeKey); return result; })
                  .catch(error => {
                    if (explicitOpenFailure(error instanceof StoreRequestError ? error.code : "").kind === "open_not_dispatched") unknownScopes.delete(scopeKey);
                    throw error;
                  });
              })()
            : refreshAfterSalesConversation(scope, AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]), historyCursor),
          syncing: () => { setRefreshState({ kind: "syncing" }); setLoading(false); },
          refreshFailed: (e: unknown) => setRefreshState(
            explicit ? explicitOpenFailure(e instanceof StoreRequestError ? e.code : "") : {
              kind: "refresh_failed", history: Boolean(historyCursor),
              error: e instanceof Error ? e.message : "未能从美客多更新会话",
            }),
        };
        if (retry?.kind === "enter_open") {
          const page = await read();
          if (controller.signal.aborted) return;
          options.present(page);
          if (page.can_open) await refreshAndReadAfterSales(flow);
          else if (page.can_refresh) await refreshAndReadAfterSales({...flow, refresh: () => refreshAfterSalesConversation(scope, AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)])),
            refreshFailed: (e:unknown) => setRefreshState({kind:"refresh_failed", history:false, error:e instanceof Error?e.message:"未能从美客多更新会话"})});
        } else if (retry?.kind === "refresh" || retry?.kind === "open") await refreshAndReadAfterSales(flow);
        else await readThenRefreshAfterSales({ ...flow, isConversation: true });
      } else {
        const page = await read();
        if (!controller.signal.aborted) options.present(page);
      }
    }
    void load().catch((e) => {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "无法读取售后记录");
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => { controller.abort(); loadMoreController.current?.abort(); };
  }, [query, scopeKey, attempt]);

  async function loadMore() {
    if (reading || updating || !nextCursor || loadMoreController.current) return;
    const controller = new AbortController();
    loadMoreController.current = controller;
    setLoadingMore(true);
    setError("");
    try {
      const page = await listAfterSales({ ...query, limit: 50, cursor: nextCursor },
        AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]));
      if (controller.signal.aborted) return;
      setItems((current) => [...current, ...page.items]);
      setNextCursor(page.next_cursor ?? "");
    } catch (e) {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "无法读取更多售后记录");
    } finally {
      if (loadMoreController.current === controller) {
        loadMoreController.current = null;
        setLoadingMore(false);
      }
    }
  }

  return <section className="after-sales-page" aria-busy={reading || loadingMore}>
    <header className="page-heading">
      <div>
        <h1>售后管理</h1>
      </div>
      {!conversation && <Button variant="outline" disabled={reading || updating || loadingMore} onClick={() => { setSelectedClaim(""); setAttempt({ scopeKey, kind: "initial" }); }}>刷新本地列表</Button>}
    </header>
    <StoreSitePreferenceStatus />
    {storeError && <p className="after-sales-error" role="status">{storeError}</p>}
    <div className="after-sales-filters">
      <label>店铺
        <Select size="compact" aria-label="售后店铺" value={storeId}
          onChange={(event) => { setConversation(null); setStoreId(event.currentTarget.value); }}>
          <option value="">全部店铺</option>
          {stores.map((store) => <option key={store.id} value={store.id}>{storeDisplayName(store)}</option>)}
        </Select>
      </label>
      <label>站点
        <Select size="compact" aria-label="售后站点" value={effectiveSite}
          onChange={(event) => { setConversation(null); setSiteId(event.currentTarget.value); }}>
          <option value="">全部站点</option>
          {siteOptions.map((site) => <option key={site} value={site}>{marketplaceSiteLabel(site)}</option>)}
        </Select>
      </label>
    </div>
    <div className="after-sales-tabs" role="group" aria-label="售后记录类型">
      {(["question", "message", "claim"] as const).map((value) =>
        <button type="button" aria-pressed={kind === value} key={value}
          className={kind === value ? "active" : ""}
          onClick={() => { if (kind !== value) { setConversation(null); setKind(value); } }}>{kindLabels[value]}</button>)}
    </div>
    <p className="after-sales-data-note">仅展示已核实本地记录，空列表不代表平台没有待办。页面不会自动标记已读；<strong>点击订单会话可能标为已读。</strong>回复、调解和退款操作均需单独核验平台权限。</p>
    {!conversation && kind === "message" && <div className="after-sales-inbox-tools">
      <Button variant="outline" disabled={!storeId || indexBusy || reading} onClick={() => void discover()}>检查所选店铺未读索引</Button>
      <input aria-label="已同步订单号" placeholder="输入已同步订单号" value={orderLookup} onChange={event=>setOrderLookup(event.currentTarget.value)} />
      <Button variant="outline" disabled={!storeId || indexBusy || !/^[0-9]{1,30}$/.test(orderLookup)} onClick={()=>void findOrder()}>打开本单（可能标为已读）</Button>
      {!storeId && <span>请先选择店铺</span>}
      {indexStatus && <p role="status">{indexStatus}</p>}
    </div>}
    {!reading && !conversation && kind === "message" && unreadHints.length > 0 && <section className="after-sales-record-list" aria-label="上次观察的未读消息提示">
      <p className="after-sales-data-note">最近 50 个已核实订单包的未读提示（上次观察，未读状态待确认；不代表当前未读状态）。后台不读取正文，也不自动标记已读。</p>
      {unreadHints.map(hint => <div className="after-sales-record-scope" key={JSON.stringify([hint.store_id, hint.site_id, hint.seller_id, hint.pack_id])}>
        <ProductThumbnail product={hint}/><span>{hint.product_title || "商品待核实"} · {storeNames.get(hint.store_id) ?? hint.store_id} · {marketplaceSiteLabel(hint.site_id)} · 订单包 {hint.pack_id}</span>
        <span>上次观察 {hint.unread_count} 条未读 · {formatBeijing(hint.observed_at)}</span>
        <button type="button" className="refresh-button" onClick={() => enterConversation({ storeId: hint.store_id, siteId: hint.site_id, sellerId: hint.seller_id, packId: hint.pack_id })}>查看本单消息</button>
      </div>)}
    </section>}
    {conversation && <div className="after-sales-record-list">{listSnapshot.map(item=>
      <AfterSalesSummary key={claimKey(item)} item={item} evidence={proofFor(item)} storeName={storeNames.get(item.store_id) ?? item.store_id} onOpen={()=>{}}/>)}</div>}
    {conversation ? <Dialog open title="售后消息详情" description="仅此订单包；点击查看可能标记平台已读"
      closeDisabled={conversationReplyBusy||conversationComposing} onRequestClose={()=>setConversation(null)} onUnavailable={()=>setConversation(null)} onCloseFailure={()=>setError("暂时无法关闭详情，请稍后重试。")}>
      <div className="after-sales-conversation-dialog" onCompositionStart={()=>setConversationComposing(true)} onCompositionEnd={()=>setConversationComposing(false)}>
    <div className="after-sales-record-scope" role="group" aria-label="当前订单包">
      <button type="button" className="refresh-button" disabled={conversationReplyBusy||conversationComposing} onClick={() => setConversation(null)}>返回消息列表</button>
      <span>{storeNames.get(conversation.storeId) ?? conversation.storeId} · {marketplaceSiteLabel(conversation.siteId)}
        {" · 订单包 "}{conversation.packId}</span>
      {!reading && <span role="status">
        {refreshState.kind === "syncing" ? "正在从美客多补齐，先显示已保存记录"
          : refreshState.kind === "rereading" ? "正在重新读取本地消息"
          : refreshState.kind === "success" ? (refreshState.result.history_partial ? "已补齐部分消息，仍有历史待补" : "已从美客多更新")
          : refreshState.kind === "refresh_failed" ? (refreshState.history ? "历史补齐失败：" : "") + refreshState.error + "；已保留本地记录"
          : refreshState.kind === "open_not_dispatched" || refreshState.kind === "open_unknown" ? refreshState.error + "；已保留本地记录"
          : refreshState.kind === "readback_failed" ? "已同步到 UNA Seller，但未能重新读取；仍显示上次记录"
          : "仅已保存记录，不是完整平台会话"}
      </span>}
      {!reading && !updating && canOpen && (refreshState.kind === "local" || refreshState.kind === "success") &&
        <button type="button" className="refresh-button" onClick={() => setAttempt({ scopeKey, kind: "open" })}>
          {refreshState.kind === "success" ? "更新美客多会话（可能标为已读）" : "读取美客多会话（可能标为已读）"}
        </button>}
      {!reading && !updating && canOpen && refreshState.kind === "open_not_dispatched" &&
        <button type="button" className="refresh-button" onClick={() => setAttempt({ scopeKey, kind: "open" })}>
          重试读取美客多会话（可能标为已读）
        </button>}
      {!reading && refreshState.kind === "refresh_failed" && !canOpen &&
        <button type="button" className="refresh-button" onClick={() => setAttempt({ scopeKey, kind: "refresh" })}>
          {refreshState.history ? "重新更新会话" : "重试更新"}
        </button>}
      {!reading && refreshState.kind === "readback_failed" &&
        <button type="button" className="refresh-button"
          onClick={() => setAttempt({ scopeKey, kind: "readback", result: refreshState.result })}>重试读取本地消息</button>}
      {!reading && refreshState.kind === "success" && refreshState.result.history_cursor &&
        <button type="button" className="refresh-button"
          onClick={() => setAttempt({ scopeKey, kind: "refresh", historyCursor: refreshState.result.history_cursor })}>补更多历史</button>}
    </div>
    {!reading && error && <p className="after-sales-error" role="alert">{error}</p>}
    {reading ? <div className="after-sales-empty" role="status">正在读取本地售后记录…</div>
      : error && items.length === 0 ? <div className="after-sales-empty">
        <button type="button" className="refresh-button" onClick={() => setAttempt({ scopeKey, kind: "initial" })}>重试读取</button>
      </div>
      : items.length === 0 && updating ? null
      : items.length === 0 ? <div className="after-sales-empty">
        <strong>{refreshState.kind === "readback_failed" ? "上次读取暂无本地消息" : "暂未观测到记录"}</strong>
        <span>{kind === "question" ? "尚无已核实的问答通知；需核对官方通知订阅与首次历史补齐范围。"
          : kind === "message" ? "尚无已核实的消息记录；后台只观察未读提示，需主动读取具体订单会话。"
          : "尚无已核实的索赔通知。"} 请勿将空列表理解为平台没有待处理事项。</span>
      </div>
      : <div className="after-sales-record-list">{items.map((item) =>
          <AfterSalesRecord key={JSON.stringify([item.kind, item.store_id, item.site_id, item.seller_id, item.resource_id])} item={item}
            packReady={Boolean(conversation && refreshState.kind === "success" && refreshState.result.reply_preflight_eligible)}
            storeName={storeNames.get(item.store_id) ?? item.store_id}
            onReplyBusy={setConversationReplyBusy} onOpenConversation={conversation ? undefined : enterConversation} onOpenClaim={item => setSelectedClaim(claimKey(item))}/>)}</div>}
    {conversation && refreshState.kind === "success" && refreshState.result.history_partial &&
      <p role="status" className="after-sales-data-note">
        当前订单包会话较长，工作台尚未读取完整历史，暂不提供回复。{canOpen ? "本次仅读取一页；如需完整历史，请到美客多卖家中心处理。" : "可以继续补齐历史；如需立即回复，请到美客多卖家中心处理。"}
      </p>}
    {conversation && refreshState.kind === "success" && !refreshState.result.history_partial &&
      !refreshState.result.reply_preflight_eligible && items[0]?.can_reply &&
      <p role="status" className="after-sales-data-note">
        {refreshState.result.reply_unavailable_reason === "conversation_blocked" ? "美客多已限制此会话回复，仍可查看已同步消息。"
          : refreshState.result.reply_unavailable_reason === "conversation_unverified" ? "暂时无法确认美客多会话状态，仍可查看已同步消息。"
          : refreshState.result.reply_unavailable_reason === "history_too_long" ? "会话超过工作台的回复范围，仍可查看历史；请到美客多卖家中心处理。"
          : "会话历史可查看；当前无法在工作台完成发送前核验。"}
      </p>}
    {!reading && nextCursor && <div className="after-sales-load-more">
      <button type="button" className="refresh-button" disabled={loadingMore || updating} onClick={() => void loadMore()}>
        {loadingMore ? "读取中…" : "加载更多"}
      </button>
    </div>}
      </div>
    </Dialog> : <>
      {!reading && error && <p role="alert" className="after-sales-error">{error}</p>}
      {reading ? <div className="after-sales-empty" role="status">正在读取本地售后记录…</div> :
        items.length === 0 ? <div className="after-sales-empty"><strong>暂未观测到记录</strong>
          <span>请勿将空列表理解为平台没有待处理事项。</span>
          {error && <button type="button" className="refresh-button" onClick={()=>setAttempt({scopeKey,kind:"initial"})}>重试读取</button>}</div>
        : <div className="after-sales-record-list after-sales-inbox-list">{items.map(item=>
          <AfterSalesSummary key={claimKey(item)} item={item} evidence={proofFor(item)} storeName={storeNames.get(item.store_id) ?? item.store_id}
            onOpen={() => {
              if (item.kind === "message" && /^[0-9]{1,30}$/.test(item.related_id) && item.related_id !== "0")
                enterConversation({storeId:item.store_id,siteId:item.site_id,sellerId:item.seller_id,packId:item.related_id});
              else if (item.kind !== "message") setSelectedClaim(claimKey(item));
            }}/>)}</div>}
      {claim && <ClaimDetail key={claimKey(claim)} item={claim} evidence={proofFor(claim)} onEvidence={proof=>rememberProof(claim,proof)} storeName={storeNames.get(claim.store_id) ?? claim.store_id} close={()=>setSelectedClaim("")}/>}
      {question && <QuestionDetail key={claimKey(question)} item={question} storeName={storeNames.get(question.store_id) ?? question.store_id} close={()=>setSelectedClaim("")}/>}
      {!reading && nextCursor && <div className="after-sales-load-more"><span>已显示 {items.length} 项</span>
        <button type="button" className="refresh-button" disabled={loadingMore} onClick={()=>void loadMore()}>{loadingMore?"读取中…":"加载下一页"}</button></div>}
    </>}
  </section>;
}
