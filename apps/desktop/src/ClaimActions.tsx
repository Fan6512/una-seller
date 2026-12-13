import { useCallback, useEffect, useMemo, useState } from "react";
import { Button, Select } from "./ui";
import {
  readClaimActionOptions, recheckClaimAction, submitClaimAction, StoreRequestError,
  type ClaimActionOperation, type ClaimActionOptions, type AfterSalesItem,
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
    return "平台已确认全额退款完成。";
  }
  if (operation.state === "submitted") {
    if (operation.action === "partial_refund") return "部分退款方案已提交，等待买家确认；这不代表退款已经到账。";
    if (operation.action === "refund") return "全额退款方案已提交，等待平台最终确认；暂不标记为退款成功。";
    return "调解请求已提交，正在核对平台阶段。";
  }
  if (operation.state === "rejected") return "平台未接受上次操作。请先重新读取索赔状态，再决定下一步。";
  return "操作结果待核验。请先查询平台状态，禁止重复提交。";
}

export function ClaimActions({ item }: { item: AfterSalesItem }) {
  const [options, setOptions] = useState<ClaimActionOptions>();
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState("");
  const [selectedPercentage, setSelectedPercentage] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const target = useMemo(() => ({
    store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id,
  }), [item.store_id, item.site_id, item.seller_id, item.resource_id]);

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const result = await readClaimActionOptions(target);
      setOptions(result);
      setSelectedPercentage(current => current && !(result.available_offers ?? []).some(x => x.percentage === current) ? "" : current);
      if (result.operation) setNotice(operationMessage(result.operation));
    } catch (e) {
      setError(e instanceof Error ? e.message : "无法读取索赔操作权限");
    } finally {
      setLoading(false);
    }
  }, [target]);

  useEffect(() => {
    void load();
  }, [load]);

  async function perform(action: ClaimActionOperation["action"]) {
    if (busy) return;
    const offer = action === "partial_refund"
      ? (options?.available_offers ?? []).find(x => x.percentage === selectedPercentage)
      : undefined;
    if (action === "partial_refund" && !offer) return;
    const confirmation = action === "open_dispute"
      ? "确认请求 Mercado Libre 介入调解？进入 dispute 后，后续消息将切换发送给平台调解员。"
      : action === "partial_refund"
        ? `确认向买家提出部分退款方案：${offer?.percentage}%（${offer?.amount} ${options?.currency_id}）？买家接受后才会实际退款。`
        : "确认通过索赔向买家执行全额退款？提交后将回查平台结果，不能重复提交。";
    if (!window.confirm(confirmation)) return;
    setBusy(action);
    setNotice("");
    setError("");
    try {
      const result = await submitClaimAction(target, action, offer?.percentage);
      setNotice(operationMessage(result));
    } catch (e) {
      setNotice(e instanceof StoreRequestError ? e.message : "操作结果待核验，请勿重复提交。");
    } finally {
      setBusy("");
      await load();
    }
  }

  async function recheck() {
    if (busy) return;
    setBusy("recheck");
    setError("");
    try {
      const result = await recheckClaimAction(target);
      setNotice(operationMessage(result));
    } catch (e) {
      setNotice(e instanceof StoreRequestError ? e.message : "暂未获得平台确认；不会重新发送操作。");
    } finally {
      setBusy("");
      await load();
    }
  }

  const operation = options?.operation;
  const blocked = Boolean(operation && ["reserved", "verifying", "unknown", "submitted"].includes(operation.state));
  const needsRecheck = Boolean(operation && ["reserved", "verifying", "unknown", "submitted"].includes(operation.state));

  return <section className="after-sales-record-answer" aria-label="索赔处理操作" aria-busy={loading || Boolean(busy)}>
    <div className="after-sales-record-scope">
      <strong>索赔处理</strong>
      {options && <span>{options.claim_status === "closed" ? "已关闭" : options.claim_status} · {options.stage || "阶段待核实"}</span>}
      <Button size="compact" variant="ghost" disabled={loading || Boolean(busy)} onClick={() => void load()}>
        {loading ? "读取中…" : "刷新操作权限"}
      </Button>
    </div>
    {error && <p role="alert" className="after-sales-error">{error}</p>}
    {notice && <p role="status" className="after-sales-data-note">{notice}</p>}
    {operation && <div className="after-sales-record-scope">
      <span>最近操作：{actionLabel(operation.action)}</span>
      <span>状态：{operation.state}</span>
      {operation.action === "partial_refund" && operation.amount && <span>金额：{operation.amount} {operation.currency_id}</span>}
      {operation.action === "partial_refund" && operation.percentage && <span>比例：{operation.percentage}%</span>}
      {needsRecheck && <Button size="compact" loading={busy === "recheck"} disabled={Boolean(busy)} onClick={() => void recheck()}>核验平台结果</Button>}
    </div>}
    {options && !blocked && <>
      {options.can_open_dispute && <Button size="compact" disabled={Boolean(busy)} loading={busy === "open_dispute"}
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
        <Button size="compact" disabled={!selectedPercentage || Boolean(busy)} loading={busy === "partial_refund"}
          onClick={() => void perform("partial_refund")}>部分退款</Button>
      </div>}
      {options.can_refund && <Button size="compact" disabled={Boolean(busy)} loading={busy === "refund"}
        onClick={() => void perform("refund")}>全额退款</Button>}
      {!options.can_open_dispute && !options.can_partial_refund && !options.can_refund &&
        <p className="after-sales-data-note">当前索赔状态没有可执行操作；以美客多最新权限为准。</p>}
    </>}
    {!options && !loading && !error && <p className="after-sales-data-note">索赔操作权限尚未读取。</p>}
  </section>;
}
