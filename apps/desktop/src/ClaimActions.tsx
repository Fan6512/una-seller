import { useConfirmation } from "./uiInteractions";
import { useEffect, useRef, useState } from "react";
import { Button, Select } from "./ui";
import {
  readClaimActionOptions, recheckClaimAction, recoverClaimAction, submitClaimAction, StoreRequestError,
  type ClaimActionOperation, type ClaimActionOptions, type AfterSalesItem, type ClaimActionIntent,
} from "./stores";

function actionLabel(action: ClaimActionOperation["action"]) {
  if (action === "open_dispute") return "请求平台调解";
  if (action === "partial_refund") return "部分退款";
  return "全额退款";
}

function operationMessage(operation?: ClaimActionOperation) {
  if (!operation) return "";
  if (operation.state === "accepted") {
    if (operation.action === "open_dispute") return "平台已确认进入调解阶段，后续索赔消息将发送给平台调解员。";
    if (operation.action === "partial_refund") return "平台已确认部分退款完成。";
    return "平台已确认全额退款完成（不代表已确认由本次操作发起）。";
  }
  if (operation.state === "submitted") {
    if (operation.action === "partial_refund") return "部分退款方案已提交，等待买家确认；这不代表退款已经到账。";
    if (operation.action === "refund") return "全额退款方案已提交，等待平台最终确认；暂不标记为退款成功。";
    return "调解请求已提交，正在核对平台阶段。";
  }
  if (operation.state === "rejected") return operation.check_reason === "never_dispatched" ? "服务端已确认原请求未发送并安全终止，请重新读取操作权限。" : "平台未接受上次操作。请先重新读取索赔状态，再决定下一步。";
  return "操作结果待核验。请先查询平台状态，禁止重复提交。";
}

const pendingStates = ["reserved", "verifying", "unknown", "submitted"];
const isPending = (operation?: ClaimActionOperation) => Boolean(operation && pendingStates.includes(operation.state));

function pendingKey(item: AfterSalesItem) {
  return "una.claim-action.v1:" + JSON.stringify([item.store_id, item.site_id, item.seller_id, item.resource_id]);
}

function readPending(key: string): string {
  try { return localStorage.getItem(key) ?? ""; }
  catch { return "storage-unavailable"; }
}

// The list keys each record by its exact store/site/seller/claim identity.
// This additional key also prevents a late response from replacing another
// claim if a parent reuses the component.
export function ClaimActions({ item, onBusyChange }: { item: AfterSalesItem; onBusyChange?: (busy: boolean) => void }) {
  if (!item.can_claim_actions) return null;
  return <ClaimActionPanel key={pendingKey(item)} item={item} onBusyChange={onBusyChange} />;
}

function ClaimActionPanel({ item, onBusyChange }: { item: AfterSalesItem; onBusyChange?: (busy: boolean) => void }) {
  const ask = useConfirmation(pendingKey(item));
  const key = pendingKey(item);
  const [pending, setPending] = useState(() => readPending(key));
  const [options, setOptions] = useState<ClaimActionOptions>();
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [selectedPercentage, setSelectedPercentage] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [disabled, setDisabled] = useState(false);
  const guard = useRef(false);
  const optionsRef = useRef<ClaimActionOptions | undefined>(undefined);
  const mounted = useRef(true);
  const readController = useRef<AbortController | null>(null);
  const target = {
    store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id,
  };
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; readController.current?.abort(); };
  }, []);

  useEffect(() => { onBusyChange?.(loading || Boolean(busy)); return () => onBusyChange?.(false); }, [loading, busy, onBusyChange]);

  function clearPending(expected: string) {
    try {
      if (localStorage.getItem(key) !== expected) return;
      localStorage.removeItem(key);
      if (mounted.current) setPending("");
    } catch {
      if (mounted.current) setPending("storage-unavailable");
    }
  }

  function applyOptions(result: ClaimActionOptions) {
    if (!mounted.current) return;
    optionsRef.current = result;
    setOptions(result);
    setSelectedPercentage("");
    if (result.operation) {
      setNotice(operationMessage(result.operation));
      const saved = readPending(key);
      if (saved && saved === result.operation.request_id && !isPending(result.operation)) clearPending(saved);
    }
  }

  async function readOptions() {
    const controller = new AbortController();
    optionsRef.current = undefined;
    readController.current = controller;
    if (mounted.current) { setLoading(true); setError(""); setOptions(undefined); setSelectedPercentage(""); }
    try {
      const result = await readClaimActionOptions(target, AbortSignal.any([controller.signal, AbortSignal.timeout(25000)]));
      if (!controller.signal.aborted) applyOptions(result);
    } catch (e) {
      if (!mounted.current || controller.signal.aborted) return;
      if (e instanceof StoreRequestError && e.code === "after_sales_disabled") setDisabled(true);
      else setError(e instanceof Error ? e.message : "无法读取索赔操作权限");
    } finally {
      readController.current = null;
      if (mounted.current) setLoading(false);
    }
  }

  async function load() {
    if (guard.current) return;
    guard.current = true;
    try { await readOptions(); }
    finally { guard.current = false; }
  }

  async function perform(action: ClaimActionOperation["action"]) {
    const options = optionsRef.current;
    if (guard.current || readPending(key) || !options || isPending(options.operation)) return;
    if ((action === "refund" && !options.can_refund) || (action === "open_dispute" && !options.can_open_dispute) ||
        (action === "partial_refund" && !options.can_partial_refund)) return;
    const offer = action === "partial_refund"
      ? (options.available_offers ?? []).find(x => x.percentage === selectedPercentage)
      : undefined;
    if (action === "partial_refund" && (!offer || !options.currency_id)) return;
    guard.current = true;
    try {
      const confirmation = action === "open_dispute"
        ? "确认请求 Mercado Libre 介入调解？进入 dispute 后，后续消息将切换发送给平台调解员。"
        : action === "partial_refund"
          ? `确认向买家提出部分退款方案：${offer?.percentage}%（${offer?.amount} ${options.currency_id}）？买家接受后才会实际退款。`
          : "确认通过索赔向买家执行全额退款？提交后将回查平台结果，不能重复提交。";
      if (!await ask(confirmation, actionLabel(action), action !== "open_dispute")) return;
      if (readPending(key) || options !== optionsRef.current) return;
      const intent: ClaimActionIntent = {
        request_id: crypto.randomUUID(), action,
        ...(offer ? { percentage: offer.percentage, amount: offer.amount, currency_id: options.currency_id } : {}),
      };
      try {
        localStorage.setItem(key, intent.request_id);
      } catch {
        setError("无法持久化操作编号，已禁止提交。");
        setPending("storage-unavailable");
        return;
      }
      setPending(intent.request_id);
      setBusy(action);
      setNotice("");
      setError("");
      optionsRef.current = undefined;
      setOptions(undefined);
      try {
        const result = await submitClaimAction(target, intent);
        if (mounted.current) setNotice(operationMessage(result));
        if (!isPending(result) && result.request_id === intent.request_id) clearPending(intent.request_id);
      } catch (e) {
        if (mounted.current) setNotice(e instanceof StoreRequestError ? e.message : "操作结果待核验，请勿重复提交。");
        // Only explicit pre-write refusals can clear the local request fence.
        // Transport/unknown/rejected outcomes must be verified by receipt.
        if (e instanceof StoreRequestError && ["store_operations_paused", "store_messages_paused", "store_read_only", "after_sales_invalid", "after_sales_claim_action_unavailable", "after_sales_claim_action_conflict", "after_sales_claim_action_restricted", "after_sales_platform_access", "after_sales_disabled", "after_sales_scope"].includes(e.code)) clearPending(intent.request_id);
      }
      if (mounted.current) await readOptions();
    } finally {
      guard.current = false;
      if (mounted.current) setBusy("");
    }
  }

  async function recheck() {
    if (guard.current) return;
    guard.current = true;
    setBusy("recheck");
    setError("");
    optionsRef.current = undefined;
    setOptions(undefined);
    try {
      const saved = readPending(key);
      if (saved) {
        if (saved === "storage-unavailable") {
          if (mounted.current) setNotice("无法读取本地操作编号，请恢复本地存储后核验。");
          return;
        }
        const result = await recoverClaimAction(target, saved);
        if (result.request_id !== saved) throw new Error("核验编号不一致");
        if (result.sealed === true && !result.operation) {
          clearPending(saved);
          if (mounted.current) setNotice("服务端已封存原请求，确认不会再发送；请重新读取操作权限。");
        } else if (result.sealed === false && result.operation?.request_id === saved) {
          if (mounted.current) setNotice(operationMessage(result.operation));
          if (!isPending(result.operation)) clearPending(saved);
        } else {
          throw new Error("未获得匹配的服务端核验结果");
        }
      } else {
        const result = await recheckClaimAction(target);
        if (mounted.current) setNotice(operationMessage(result));
      }
    } catch (e) {
      if (mounted.current) setNotice(e instanceof StoreRequestError ? e.message : "暂未获得平台确认；不会重新发送操作。");
    } finally {
      if (mounted.current) await readOptions();
      guard.current = false;
      if (mounted.current) setBusy("");
    }
  }

  if (disabled) return <p className="after-sales-data-note">索赔处理操作尚未启用。</p>;
  const operation = options?.operation;
  const blocked = Boolean(pending || isPending(operation));
  const needsRecheck = blocked;

  return <section className="after-sales-record-answer" aria-label="索赔处理操作" aria-busy={loading || Boolean(busy)}>
    <div className="after-sales-record-scope">
      <strong>索赔处理</strong>
      {options && <span>{options.claim_status === "closed" ? "已关闭" : options.claim_status} · {options.stage || "阶段待核实"}</span>}
      <Button size="compact" variant="ghost" disabled={loading || Boolean(busy)} onClick={() => void load()}>
        {loading ? "读取中…" : options ? "刷新操作权限" : "读取可用操作"}
      </Button>
    </div>
    {error && <p role="alert" className="after-sales-error">{error}</p>}
    {notice && <p role="status" className="after-sales-data-note">{notice}</p>}
    {operation && <div className="after-sales-record-scope">
      <span>最近操作：{actionLabel(operation.action)}</span>
      <span>状态：{operation.state}</span>
      {operation.action === "partial_refund" && operation.amount && <span>金额：{operation.amount} {operation.currency_id}</span>}
      {operation.action === "partial_refund" && operation.percentage && <span>比例：{operation.percentage}%</span>}
    </div>}
    {needsRecheck && <div className="after-sales-record-scope">
      <span>操作结果待核验，禁止重复提交；按原请求编号核验或安全封存。</span>
      <Button size="compact" loading={busy === "recheck"} disabled={loading || Boolean(busy)} onClick={() => void recheck()}>核验平台结果</Button>
    </div>}
    {options && !blocked && !loading && <>
      {options.can_open_dispute && <Button size="compact" disabled={loading || Boolean(busy)} loading={busy === "open_dispute"}
        onClick={() => void perform("open_dispute")}>请求调解</Button>}
      {options.can_partial_refund && (options.available_offers?.length ?? 0) > 0 && <div className="after-sales-record-scope">
        <Select size="compact" aria-label="选择平台允许的部分退款比例和金额" value={selectedPercentage}
          onChange={event => setSelectedPercentage(event.currentTarget.value)}>
          <option value="">选择退款比例和金额</option>
          {(options.available_offers ?? []).map(offer =>
            <option key={offer.percentage} value={offer.percentage}>
              {offer.percentage}% · {offer.amount} {options.currency_id}
            </option>)}
        </Select>
        <Button size="compact" disabled={loading || !selectedPercentage || Boolean(busy)} loading={busy === "partial_refund"}
          onClick={() => void perform("partial_refund")}>部分退款</Button>
      </div>}
      {options.can_refund && <Button size="compact" disabled={loading || Boolean(busy)} loading={busy === "refund"}
        onClick={() => void perform("refund")}>全额退款</Button>}
      {!options.can_open_dispute && !options.can_partial_refund && !options.can_refund &&
        <p className="after-sales-data-note">当前索赔状态没有可执行操作；以美客多最新权限为准。</p>}
    </>}
  </section>;
}
