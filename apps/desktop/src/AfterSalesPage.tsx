import { useEffect, useMemo, useRef, useState } from "react";
import "./afterSales.css";
import { ClaimActions } from "./ClaimActions";
import { explicitOpenFailure, readRefreshedAfterSales, readThenRefreshAfterSales, refreshAndReadAfterSales,
  type AfterSalesRefreshResult } from "./afterSalesConversation";
import { Button, Select } from "./ui";
import { Tooltip } from "./uiInteractions";
import { StoreSitePreferenceStatus, useStoreSitePreferences } from "./StoreSitePreferences";
import { storeDisplayName } from "./storeDisplayName";
import { visibleStoreMarkets } from "./storeSiteVisibility";
import {
  recheckAfterSalesReply, submitAfterSalesReply, claimReplyLocked, StoreRequestError, readClaimThread, type ClaimThread, cachedStores, listAfterSales, listStores, refreshAfterSalesConversation, openAfterSalesConversation, watchStoreList,
  type AfterSalesConversation, type AfterSalesItem, type AfterSalesKind, type AfterSalesPage, type AfterSalesUnreadHint, type StoreConnection,
} from "./stores";

const kindLabels: Record<AfterSalesKind, string> = {
  question: "售前问答",
  message: "售后消息",
  claim: "投诉与纠纷",
};
const siteLabels: Record<string, string> = {
  MLB: "巴西", MLM: "墨西哥", MLA: "阿根廷", MLC: "智利", MCO: "哥伦比亚",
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
const claimReasonCategories = new Map([
  ["PDD", "商品错误或有缺陷"], ["PNR", "商品未收到"], ["CS", "取消购买"],
]);
function claimReasonLabel(code?: string) {
  const exact = claimReasonLabels.get(code ?? "");
  if (exact) return exact;
  const category = claimReasonCategories.get(/^(PDD|PNR|CS)[0-9]+$/.exec(code ?? "")?.[1] ?? "");
  return category ? category + "（具体原因待核实）" : "待核实";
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

function ReplyReceiptCheck({ item }: { item: AfterSalesItem }) {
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
      const result = await recheckAfterSalesReply(item);
      if (result.status === "accepted") {
        setAccepted(true);
        setMessage(verifiedQuestionReply);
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

function ReplyEditor({ item, recipient, thread }: { item: AfterSalesItem; recipient: string; thread?: ClaimThread }) {
  const [step, setStep] = useState<"closed" | "edit" | "review" | "sending" | "done">("closed");
  const [text, setText] = useState("");
  const [result, setResult] = useState("");
  const submitted = useRef(false);
  const length = Array.from(text).length;
  async function send() {
    if (submitted.current || step !== "review") return;
    submitted.current = true;
    setStep("sending");
    const unknown = item.kind === "claim" ? claimReplyLocked : "发送结果待确认，请先到平台查看，勿重复发送";
    try {
      const response = await submitAfterSalesReply(item, text, thread);
      setResult(response.status === "accepted" ? (item.kind === "claim" ? verifiedClaimReply : verifiedQuestionReply) : unknown);
    } catch (e) {
      setResult(e instanceof StoreRequestError && (e.code.startsWith("after_sales_") || ["store_read_only","store_operations_paused","store_messages_paused"].includes(e.code)) ? e.message : unknown);
    }
    setStep("done");
  }
  if (step === "done") return result === "发送结果待确认，请先到平台查看，勿重复发送" && item.kind !== "claim"
    ? <ReplyReceiptCheck item={item} /> : <p role="status" className="after-sales-data-note">{result}</p>;
  if (step === "closed") return <div><Button variant="outline" onClick={() => setStep("edit")}>回复</Button></div>;
  return <section className="after-sales-record-answer" aria-label="回复编辑" data-motion-entry="content">
    {step === "edit" && result && <p role="status">{result}</p>}
    <span>{recipient} · {item.site_id} · 记录 {item.resource_id}</span>
    {step === "edit" ? <>
      <textarea autoFocus aria-label="回复正文" rows={4} value={text} onChange={e => setText(e.currentTarget.value)} />
      <span>{length} / 2000 字符 · 离开记录将清空草稿</span>
      <div className="after-sales-record-scope">
        <Button disabled={!text.trim() || length > 2000} onClick={() => setStep("review")}>核对回复</Button>
        <Button variant="ghost" onClick={() => {
          if (text.trim() && !window.confirm("放弃这条回复草稿？已输入的内容将无法恢复。")) return;
          setText(""); setResult(""); setStep("closed");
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

function ClaimMessages({ item }: { item: AfterSalesItem }) {
  const [thread, setThread] = useState<ClaimThread>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);
  async function load() {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    setThread(undefined);
    setError("");
    try {
      const result = await readClaimThread(item, AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]));
      if (!controller.signal.aborted) setThread(result);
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
        {busy ? "正在读取…" : thread ? "更新索赔对话" : "查看索赔对话"}
      </button>
      读取可能改变平台已读状态，仅显示文本。
    </div>
    {error && <p role="alert" className="after-sales-error">{error}</p>}
    {thread && (thread.messages.length === 0 ? <p role="status">本次未返回索赔消息</p> :
      thread.messages.map((m, index) => <div key={index} className="after-sales-record-answer">
        <span>{claimRole(m.sender_role, thread.seller_role)} 发给 {claimRole(m.receiver_role, thread.seller_role)} · {formatBeijing(m.date_created)}</span>
        <p className="after-sales-record-body">{m.message || "暂无可展示正文"}</p>
        {m.translated_message && <p className="after-sales-record-translation">{m.translated_message}</p>}
      </div>))}
    {thread?.ambiguous_messages && <p role="status">有消息的参与方无法核实，正文未显示，暂不能回复。</p>}
    {thread?.reply_state && !item.reply_state && <p role="status">{thread.reply_state === "accepted" ? verifiedClaimReply :
      thread.reply_state === "rejected" ? (thread.can_reply ? "美客多明确拒绝了上次发送。处理授权后，可再手动确认一次。" : "美客多明确拒绝了发送，工作台不再重试。") : claimReplyLocked}</p>}
    {thread?.can_reply && thread.receiver_role &&
      <ReplyEditor key={thread.revision} item={item} thread={thread}
        recipient={"索赔回复给" + claimRole(thread.receiver_role, thread.seller_role)} />}
  </section>;
}

function AfterSalesRecord({ item, storeName, onOpenConversation, packReady }: {
  packReady: boolean;
  item: AfterSalesItem; storeName: string; onOpenConversation?: (value: AfterSalesConversation) => void;
}) {
  return <article className="after-sales-record">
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
      {storeName} · {siteLabels[item.site_id] || item.site_id} · {item.related_id ? "关联 " + item.related_id : "无关联编号"}
      <RecordIdentifier item={item} prefix="记录 ID：" />
      {onOpenConversation && item.kind === "message" && /^[0-9]{1,30}$/.test(item.related_id) && item.related_id !== "0" &&
        /^[0-9]{1,30}$/.test(item.seller_id) && item.seller_id !== "0" &&
        <button type="button" className="refresh-button" onClick={() => onOpenConversation({
          storeId: item.store_id, siteId: item.site_id, sellerId: item.seller_id, packId: item.related_id,
        })}>查看本单消息</button>}
    </div>
    {item.kind !== "claim" && <>
      {item.body && <p className="after-sales-record-body">{item.body}</p>}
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
      <ReplyEditor key={item.checked_at} item={item} recipient={"订单包 " + item.related_id + " 的买家"} />}
    {item.reply_state === "unknown" && item.kind !== "claim" && (item.kind === "question" || item.direction === "incoming") ? <ReplyReceiptCheck key={item.checked_at} item={item} /> : item.reply_state && <p role="status">{item.reply_state === "accepted" ? (item.kind === "claim" ? verifiedClaimReply : verifiedQuestionReply) : item.kind === "claim" ? claimReplyLocked : item.reply_state === "verifying" ? "正在核验，发送结果待确认，勿重复发送" : "发送结果待确认，请到平台核实，勿重复发送"}</p>}
    {item.kind === "question" && item.can_reply && <ReplyEditor key={item.checked_at} item={item} recipient="售前公开答复" />}
    {item.kind === "claim" && item.can_claim_actions && <ClaimActions item={item} />}
    {item.kind === "claim" && item.can_read_claim && <ClaimMessages item={item} />}
  </article>;
}

type RefreshState =
  | { kind: "local" | "syncing" | "rereading" }
  | { kind: "success" | "readback_failed"; result: AfterSalesRefreshResult }
  | { kind: "refresh_failed"; error: string; history: boolean }
  | { kind: "open_not_dispatched" | "open_unknown"; error: string };

type ConversationAttempt = { scopeKey: string } & (
  | { kind: "initial" }
  | { kind: "refresh"; historyCursor?: string }
  | { kind: "open" }
  | { kind: "readback"; result: AfterSalesRefreshResult }
);

export default function AfterSalesPage({ initialConversation = null }: { initialConversation?: AfterSalesConversation | null }) {
  const [stores, setStores] = useState<StoreConnection[]>(() => cachedStores() ?? []);
  const [storeId, setStoreId] = useState("");
  const { hidden } = useStoreSitePreferences();
  const [siteId, setSiteId] = useState("");
  const [kind, setKind] = useState<AfterSalesKind>(initialConversation ? "message" : "claim");
  const [conversation, setConversation] = useState<AfterSalesConversation | null>(initialConversation);
  const [refreshState, setRefreshState] = useState<RefreshState>({ kind: "local" });
  const [items, setItems] = useState<AfterSalesItem[]>([]);
  const [canOpen, setCanOpen] = useState(false);
  const [unreadHints, setUnreadHints] = useState<AfterSalesUnreadHint[]>([]);
  const [nextCursor, setNextCursor] = useState("");
  const [loading, setLoading] = useState(true);
  const [requestScope, setRequestScope] = useState("");
  const [attempt, setAttempt] = useState<ConversationAttempt | null>(null);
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

  useEffect(() => {
    if (siteId && !siteOptions.includes(siteId)) setSiteId("");
  }, [siteId, siteOptions]);

  useEffect(() => {
    const controller = new AbortController();
    loadMoreController.current?.abort();
    loadMoreController.current = null;
    const sameScope = presentedScope.current === scopeKey;
    const retry = sameScope && attempt?.scopeKey === scopeKey ? attempt : null;
    setRequestScope(scopeKey);
    setLoading(!sameScope);
    setLoadingMore(false);
    setError("");
    setRefreshState({ kind: "local" });
    if (!sameScope) {
      presentedScope.current = "";
      setItems([]);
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
        if (retry?.kind === "open") {
          if (dispatchedOpen.current === retry) {
            // A prior attempt's effect was retired; only local readback is safe.
            setRefreshState(explicitOpenFailure(""));
            const page = await read();
            if (!controller.signal.aborted) options.present(page);
            return;
          }
          dispatchedOpen.current = retry;
        }
        const historyCursor = retry?.kind === "refresh" ? retry.historyCursor : undefined;
        const flow = {
          ...options,
          refresh: () => retry?.kind === "open"
            ? openAfterSalesConversation(scope, AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]))
            : refreshAfterSalesConversation(scope, AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]), historyCursor),
          syncing: () => { setRefreshState({ kind: "syncing" }); setLoading(false); },
          refreshFailed: (e: unknown) => setRefreshState(
            retry?.kind === "open" ? explicitOpenFailure(e instanceof StoreRequestError ? e.code : "") : {
              kind: "refresh_failed", history: Boolean(historyCursor),
              error: e instanceof Error ? e.message : "未能从美客多更新会话",
            }),
        };
        if (retry?.kind === "refresh" || retry?.kind === "open") await refreshAndReadAfterSales(flow);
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
        <p>查看售前问答、售后消息和索赔通知。</p>
      </div>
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
          {siteOptions.map((site) => <option key={site} value={site}>{siteLabels[site] || site}</option>)}
        </Select>
      </label>
    </div>
    <div className="after-sales-tabs" role="group" aria-label="售后记录类型">
      {(["question", "message", "claim"] as const).map((value) =>
        <button type="button" aria-pressed={kind === value} key={value}
          className={kind === value ? "active" : ""}
          onClick={() => { if (kind !== value) { setConversation(null); setKind(value); } }}>{kindLabels[value]}</button>)}
    </div>
    <p className="after-sales-data-note">
      {kind === "question"
        ? "仅显示已接收的问答通知；该主题尚未启用或尚未收到事件时，空列表不代表平台没有待回复问题。"
        : kind === "message"
          ? "列表显示已保存的消息，不代表平台未读状态；未收到事件时，空列表不代表平台没有买家消息。"
          : "列表仅显示已接收的索赔通知，不含索赔沟通记录。授权后可单独查看对话。详情责任和期限须经核验；平台资源中已确认的卖家强制动作与期限仍会保留。空列表不代表平台没有索赔。"}
      页面不会自动标记已读。主动读取平台会话可能将平台消息标为已读；回复、调解和退款操作均需单独核验平台权限、二次确认，并回查平台结果。
    </p>
    {!reading && !conversation && kind === "message" && unreadHints.length > 0 && <section className="after-sales-record-list" aria-label="上次观察的未读消息提示">
      <p className="after-sales-data-note">最近 50 个已核实订单包的未读提示（上次观察，未读状态待确认；不代表当前未读状态）。后台不读取正文，也不自动标记已读。</p>
      {unreadHints.map(hint => <div className="after-sales-record-scope" key={JSON.stringify([hint.store_id, hint.site_id, hint.seller_id, hint.pack_id])}>
        <span>{storeNames.get(hint.store_id) ?? hint.store_id} · {siteLabels[hint.site_id] || hint.site_id} · 订单包 {hint.pack_id}</span>
        <span>上次观察 {hint.unread_count} 条未读 · {formatBeijing(hint.observed_at)}</span>
        <button type="button" className="refresh-button" onClick={() => setConversation({ storeId: hint.store_id, siteId: hint.site_id, sellerId: hint.seller_id, packId: hint.pack_id })}>查看本单消息</button>
      </div>)}
    </section>}
    {conversation && <div className="after-sales-record-scope" role="group" aria-label="当前订单包">
      <button type="button" className="refresh-button" onClick={() => setConversation(null)}>返回消息列表</button>
      <span>{storeNames.get(conversation.storeId) ?? conversation.storeId} · {siteLabels[conversation.siteId] || conversation.siteId}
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
    </div>}
    {!reading && error && <p className="after-sales-error" role="alert">{error}</p>}
    {reading ? <div className="after-sales-empty" role="status">正在读取本地售后记录…</div>
      : error && items.length === 0 ? <div className="after-sales-empty">
        <button type="button" className="refresh-button" onClick={() => setAttempt({ scopeKey, kind: "initial" })}>重试读取</button>
      </div>
      : items.length === 0 && updating ? null
      : items.length === 0 ? <div className="after-sales-empty">
        <strong>{refreshState.kind === "readback_failed" ? "上次读取暂无本地消息" : "暂未观测到记录"}</strong>
        <span>这里只展示 UNA Seller 已接收并完成归属校验的本地记录。请勿将空列表理解为平台没有待处理事项。</span>
      </div>
      : <div className="after-sales-record-list">{items.map((item) =>
          <AfterSalesRecord key={JSON.stringify([item.kind, item.store_id, item.site_id, item.seller_id, item.resource_id])} item={item}
            packReady={Boolean(conversation && refreshState.kind === "success" && refreshState.result.reply_preflight_eligible)}
            storeName={storeNames.get(item.store_id) ?? item.store_id}
            onOpenConversation={conversation ? undefined : setConversation}/>)}</div>}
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
  </section>;
}
