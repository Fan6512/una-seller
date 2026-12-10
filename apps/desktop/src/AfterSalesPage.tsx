import { useEffect, useMemo, useRef, useState } from "react";
import "./afterSales.css";
import { Select } from "./ui";
import {
  cachedStores, listAfterSales, listStores, watchStoreList,
  type AfterSalesItem, type AfterSalesKind, type StoreConnection,
} from "./stores";

const kindLabels: Record<AfterSalesKind, string> = {
  question: "售前问答",
  message: "买家消息",
  claim: "投诉与纠纷",
};
const siteLabels: Record<string, string> = {
  MLB: "巴西", MLM: "墨西哥", MLA: "阿根廷", MLC: "智利", MCO: "哥伦比亚",
};
const statusLabels: Record<string, string> = {
  UNANSWERED: "待回复",
  ANSWERED: "已回复",
  CLOSED_UNANSWERED: "已关闭",
  available: "已接收",
  opened: "处理中",
  closed: "已关闭",
  resolved: "已解决",
  cancelled: "已取消",
};

function storeLabel(store: StoreConnection) {
  return store.nickname || store.seller_id;
}
function formatBeijing(value?: string | null) {
  if (!value) return "时间待核实";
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

function AfterSalesRecord({ item, storeName }: { item: AfterSalesItem; storeName: string }) {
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
      <span>记录 ID：{item.resource_id}</span><span>子账号：{item.seller_id}</span>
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
      <span>阶段：{item.stage || "待确认"}</span>
      <span>类型：{item.claim_type || "待确认"}</span>
      <span>原因：{item.reason_code || "待确认"}</span>
      <span>责任证据：{evidenceLabel(item.claim_evidence)}</span>
      <span>核验：{formatBeijing(item.checked_at)}</span>
      {item.due_at && <span>{item.due_kind === "resource" ? "卖家强制动作期限：" : item.evidence_current && item.claim_evidence === "verified" ? "详情核实期限：" : "详情期限（待核实）：" }{formatBeijing(item.due_at)}</span>}
    </div>}
  </article>;
}

export default function AfterSalesPage() {
  const [stores, setStores] = useState<StoreConnection[]>(() => cachedStores() ?? []);
  const [storeId, setStoreId] = useState("");
  const [siteId, setSiteId] = useState("");
  const [kind, setKind] = useState<AfterSalesKind>("claim");
  const [items, setItems] = useState<AfterSalesItem[]>([]);
  const [nextCursor, setNextCursor] = useState("");
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState("");
  const loadMoreController = useRef<AbortController | null>(null);

  useEffect(() => {
    let active = true;
    const unwatch = watchStoreList((next) => { if (active) setStores(next); });
    void listStores().then((next) => { if (active) setStores(next); })
      .catch((e) => { if (active) setError(e instanceof Error ? e.message : "无法读取店铺列表"); });
    return () => { active = false; unwatch(); };
  }, []);

  const siteOptions = useMemo(() => {
    const scope = storeId ? stores.filter((store) => store.id === storeId) : stores;
    const sites = new Set<string>();
    for (const store of scope) {
      for (const market of store.marketplaces) sites.add(market.site_id);
    }
    return [...sites].sort();
  }, [stores, storeId]);

  useEffect(() => {
    if (siteId && !siteOptions.includes(siteId)) setSiteId("");
  }, [siteId, siteOptions]);

  useEffect(() => {
    const controller = new AbortController();
    loadMoreController.current?.abort();
    loadMoreController.current = null;
    setLoading(true);
    setLoadingMore(false);
    setError("");
    setItems([]);
    setNextCursor("");
    void listAfterSales({ storeId, siteId, kind, limit: 50 }, controller.signal)
      .then((page) => {
        if (controller.signal.aborted) return;
        setItems(page.items);
        setNextCursor(page.next_cursor ?? "");
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "无法读取售后记录");
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => { controller.abort(); loadMoreController.current?.abort(); };
  }, [storeId, siteId, kind]);

  async function loadMore() {
    if (!nextCursor || loadingMore) return;
    const controller = new AbortController();
    loadMoreController.current?.abort();
    loadMoreController.current = controller;
    setLoadingMore(true);
    setError("");
    try {
      const page = await listAfterSales({ storeId, siteId, kind, limit: 50, cursor: nextCursor }, controller.signal);
      if (controller.signal.aborted) return;
      setItems((current) => [...current, ...page.items]);
      setNextCursor(page.next_cursor ?? "");
    } catch (e) {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "无法读取更多售后记录");
    } finally {
      if (!controller.signal.aborted) setLoadingMore(false);
    }
  }

  return <section className="after-sales-page" aria-busy={loading}>
    <header className="page-heading">
      <div>
        <h1>售后管理</h1>
        <p>只读查看已接收并保存的问答、消息和索赔通知。</p>
      </div>
    </header>
    <div className="after-sales-filters">
      <label>店铺
        <Select size="compact" aria-label="售后店铺" value={storeId}
          onChange={(event) => setStoreId(event.currentTarget.value)}>
          <option value="">全部店铺</option>
          {stores.map((store) => <option key={store.id} value={store.id}>{storeLabel(store)}</option>)}
        </Select>
      </label>
      <label>站点
        <Select size="compact" aria-label="售后站点" value={siteId}
          onChange={(event) => setSiteId(event.currentTarget.value)}>
          <option value="">全部站点</option>
          {siteOptions.map((site) => <option key={site} value={site}>{siteLabels[site] || site}</option>)}
        </Select>
      </label>
    </div>
    <div className="after-sales-tabs" role="group" aria-label="售后记录类型">
      {(["question", "message", "claim"] as const).map((value) =>
        <button type="button" aria-pressed={kind === value} key={value}
          className={kind === value ? "active" : ""}
          onClick={() => setKind(value)}>{kindLabels[value]}</button>)}
    </div>
    <p className="after-sales-data-note">
      {kind === "question"
        ? "仅显示已接收的问答通知；该主题尚未启用或尚未收到事件时，空列表不代表平台没有待回复问题。"
        : kind === "message"
          ? "仅显示已接收的单条消息通知；该主题当前未启用或尚未收到事件，不代表未读状态；空列表不代表平台没有买家消息。"
          : "仅显示已接收的索赔通知；真实样本仍待验收。详情责任和详情期限只有在当前证据核验通过时才视为确定；平台资源中已确认的卖家强制动作与期限仍会保留。空列表不代表平台没有索赔。"}
      页面不会自动标记已读，也不提供回复、发消息或处理索赔等平台写入操作。
    </p>
    {error && <p className="after-sales-error" role="alert">{error}</p>}
    {loading ? <div className="after-sales-empty">正在读取本地售后记录…</div>
      : items.length === 0 ? <div className="after-sales-empty">
        <strong>暂未观测到记录</strong>
        <span>这里只展示 UNA Seller 已接收并完成归属校验的本地记录，没有历史回填。请勿将空列表理解为平台没有待处理事项。</span>
      </div>
      : <div className="after-sales-record-list">{items.map((item) =>
          <AfterSalesRecord key={JSON.stringify([item.kind, item.store_id, item.site_id, item.seller_id, item.resource_id])} item={item} storeName={stores.find((store) => store.id === item.store_id) ? storeLabel(stores.find((store) => store.id === item.store_id)!) : item.store_id}/>)}</div>}
    {nextCursor && <div className="after-sales-load-more">
      <button type="button" className="refresh-button" disabled={loadingMore} onClick={() => void loadMore()}>
        {loadingMore ? "读取中…" : "加载更多"}
      </button>
    </div>}
  </section>;
}
