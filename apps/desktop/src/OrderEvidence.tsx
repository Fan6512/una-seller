import { useEffect, useRef, useState } from "react";
import { orderRead, type OrderScope } from "./orders";
import { purchasePath, type OrderPurchase } from "./orderPurchases";

type BuyerReport = {
  reference: string; cost: string; domestic: string; revision: string;
  net_cny?: string; refund_cny?: string; tracking?: string[]; review: boolean;
};

const labels: Record<string, string> = {
  match: "一致", different: "冲突", multiple: "多条，逐项核对",
  reported: "有记录", not_observed: "本次未查到", unknown: "待核实",
};

export default function OrderEvidence({ scope, saved, enabled }: {
  scope: OrderScope; saved: OrderPurchase; enabled: boolean;
}) {
  const request = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [buyer, setBuyer] = useState<BuyerReport>();
  useEffect(() => () => request.current?.abort(), []);

  async function read() {
    const current = new AbortController();
    request.current = current;
    setBusy(true);
    setError("");
    try {
      const result = await orderRead<BuyerReport>(purchasePath(scope, saved.order_id) + "&evidence=buyer", current.signal);
      if (current.signal.aborted) return;
      if (result.revision !== saved.updated_at) {
        setBuyer(undefined);
        setError("关联已变化，请重新打开采购详情。");
        return;
      }
      setBuyer(result);
    } catch {
      if (!current.signal.aborted) {
        setBuyer(undefined);
        setError("无法核对，请检查账号授权和采购关联。");
      }
    } finally {
      if (!current.signal.aborted) setBusy(false);
    }
  }

  return <section aria-label="采购核对">
    {saved.purchase_order_id && (enabled ? <>
      <button type="button" disabled={busy} onClick={() => void read()}>
        {busy ? "核对中…" : "核对已保存的 1688 买单"}
      </button>
      {!busy && buyer && <div role="status">
        <p>采购单 {labels[buyer.reference]} · 人工成本 {labels[buyer.cost]} · 国内运单 {labels[buyer.domestic]}</p>
        {buyer.net_cny && <p>1688 实付扣退款 ¥{buyer.net_cny}（已退 ¥{buyer.refund_cny}）</p>}
        {buyer.tracking?.map((id, i) => <p key={i}>包裹 {i + 1} · {id}</p>)}
        {buyer.review && <p>请人工核对拆单、退款及包裹归属。确认后可在上方修改并保存，核对不会改写成本。</p>}
      </div>}
    </> : <p>1688 授权读取未启用，采购信息由人工确认。</p>)}
    {error && <p role="alert">{error}</p>}
  </section>;
}
