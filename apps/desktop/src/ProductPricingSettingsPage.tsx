import { useEffect, useState } from "react";
import { Button, Input, Select } from "./ui";
import {
  getProductPricingSettings,
  ProductPricingConflictError,
  saveProductPricingSettings,
  type ProductPricingSettings,
  type ProductPricingTier,
} from "./productPricing";
import "./accountSettings.css";
import "./productPricing.css";

type TierDraft = {
  min_purchase_cny: string;
  max_purchase_cny: string;
  profit_rate_percent: string;
};
type Draft = {
  package_fee_cny: string;
  fx_mode: "auto" | "manual";
  manual_fx_rate: string;
  tiers: TierDraft[];
};

const blankDraft: Draft = {
  package_fee_cny: "0",
  fx_mode: "auto",
  manual_fx_rate: "",
  tiers: [],
};

function fromSettings(settings: ProductPricingSettings): Draft {
  return {
    package_fee_cny: settings.package_fee_cny,
    fx_mode: settings.fx_mode,
    manual_fx_rate: settings.manual_fx_rate ?? "",
    tiers: settings.tiers.map(tier => ({
      min_purchase_cny: tier.min_purchase_cny,
      max_purchase_cny: tier.max_purchase_cny ?? "",
      profit_rate_percent: tier.profit_rate_percent,
    })),
  };
}

export default function ProductPricingSettingsPage() {
  const [settings, setSettings] = useState<ProductPricingSettings | null>(null);
  const [draft, setDraft] = useState<Draft>(blankDraft);
  const [loading, setLoading] = useState(true);
  const [readAttempt, setReadAttempt] = useState(0);
  const [saving, setSaving] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    setConflict(false);
    void getProductPricingSettings(controller.signal).then(result => {
      if (controller.signal.aborted) return;
      setSettings(result);
      setDraft(fromSettings(result));
    }).catch(reason => {
      if (!controller.signal.aborted) {
        setConflict(reason instanceof ProductPricingConflictError);
        setError(reason instanceof Error ? reason.message : "商品定价设置读取失败");
      }
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [readAttempt]);

  const reloadSettings = () => {
    setLoading(true);
    setSettings(null);
    setConflict(false);
    setError("");
    setNotice("");
    setReadAttempt(attempt => attempt + 1);
  };

  const updateTier = (index: number, patch: Partial<TierDraft>) => {
    setDraft(current => ({
      ...current,
      tiers: current.tiers.map((tier, i) => i === index ? { ...tier, ...patch } : tier),
    }));
  };

  const addTier = () => {
    setError("");
    setNotice("");
    const last = draft.tiers[draft.tiers.length - 1];
    if (last && !last.max_purchase_cny.trim()) {
      setError("请先填写当前最后一档的上限，再增加下一档。");
      return;
    }
    setDraft(current => ({
      ...current,
      tiers: [...current.tiers, {
        min_purchase_cny: last ? last.max_purchase_cny : "0",
        max_purchase_cny: "",
        profit_rate_percent: "",
      }],
    }));
  };

  const removeTier = (index: number) => {
    setDraft(current => {
      const tiers = [...current.tiers];
      const removed = tiers[index];
      if (!removed) return current;
      if (tiers.length > 1) {
        if (index === 0) {
          tiers[1] = { ...tiers[1], min_purchase_cny: "0" };
        } else if (index === tiers.length - 1) {
          tiers[index - 1] = { ...tiers[index - 1], max_purchase_cny: "" };
        } else {
          tiers[index - 1] = { ...tiers[index - 1], max_purchase_cny: removed.max_purchase_cny };
        }
      }
      tiers.splice(index, 1);
      return { ...current, tiers };
    });
    setError("");
    setNotice("");
  };

  const save = async () => {
    if (!settings || saving || conflict) return;
    setSaving(true);
    setError("");
    setNotice("");
    try {
      const result = await saveProductPricingSettings({
        revision: settings.revision,
        package_fee_cny: draft.package_fee_cny.trim(),
        fx_mode: draft.fx_mode,
        manual_fx_rate: draft.manual_fx_rate.trim(),
        tiers: draft.tiers.map(tier => ({
          min_purchase_cny: tier.min_purchase_cny.trim(),
          max_purchase_cny: tier.max_purchase_cny.trim() || null,
          profit_rate_percent: tier.profit_rate_percent.trim(),
        } satisfies ProductPricingTier)),
      });
      setSettings(result);
      setDraft(fromSettings(result));
      setNotice("已保存。仅影响采集箱中的自动模式商品。");
    } catch (reason) {
      setConflict(reason instanceof ProductPricingConflictError);
      setError(reason instanceof Error ? reason.message : "商品定价设置保存失败");
    } finally {
      setSaving(false);
    }
  };

  return <section className="account-settings product-pricing-settings" aria-label="商品定价设置">
    <div className="page-heading">
      <div>
        <h1>商品定价</h1>
        <p>设置默认单包裹费、阶梯利润率和汇率；仅影响采集箱中的自动模式商品。</p>
      </div>
    </div>
    {error && <div className={"account-message error" + (conflict ? " product-pricing-conflict" : "")} role="alert">
      <span>{error}</span>
      {conflict && <Button variant="outline" onClick={reloadSettings} disabled={saving}>重新读取并覆盖未保存修改</Button>}
    </div>}
    {notice && <p className="account-message" role="status">{notice}</p>}
    <section className="account-card" aria-label="账户级定价规则">
      <div className="product-pricing-card-heading">
        <div><h2>账户级定价规则</h2><p>已转入产品箱的商品保留原有价格快照。</p></div>
      </div>
      {loading ? <p className="account-help" role="status">正在读取商品定价设置…</p> : !settings ?
        <div className="product-pricing-empty"><Button variant="outline" onClick={reloadSettings}>重新读取</Button></div> : <>
        <div className="product-pricing-settings-grid">
          <label className="account-field">
            默认单包裹费（CNY）
            <Input inputMode="decimal" value={draft.package_fee_cny}
              onChange={event => setDraft(current => ({ ...current, package_fee_cny: event.target.value }))}
              placeholder="没有打包费请填 0" disabled={saving || conflict} />
          </label>
          <label className="account-field">
            汇率方式
            <Select value={draft.fx_mode} disabled={saving || conflict}
              onChange={event => setDraft(current => ({ ...current, fx_mode: event.target.value as Draft["fx_mode"] }))}>
              <option value="auto">自动获取当天汇率</option>
              <option value="manual">手动填写汇率</option>
            </Select>
            <small>汇率单位：CNY / USD。</small>
          </label>
          {draft.fx_mode === "manual" && <label className="account-field">
            手动汇率（1 USD = ? CNY）
            <Input inputMode="decimal" value={draft.manual_fx_rate}
              onChange={event => setDraft(current => ({ ...current, manual_fx_rate: event.target.value }))}
              placeholder="例如 6.85" disabled={saving || conflict} />
          </label>}
          <div className="product-pricing-current-fx">
            <span>当前生效汇率</span>
            {draft.fx_mode === "manual"
              ? <strong>{draft.manual_fx_rate.trim() || "待填写"} <small>CNY / USD · 手动</small></strong>
              : settings?.fx.mode === "auto" && settings.fx.available
                ? <strong>{settings.fx.rate} <small>CNY / USD · {settings.fx.source} · {settings.fx.observation_day || settings.fx.accounting_day}</small></strong>
                : settings?.fx.mode === "manual"
                  ? <strong className="product-pricing-fx-missing">切换为自动后，保存时读取当天汇率</strong>
                  : <strong className="product-pricing-fx-missing">当天自动汇率尚未获取</strong>}
          </div>
        </div>
        <div className="product-pricing-tier-heading">
          <div><h3>阶梯利润率</h3><p>按采购价匹配；下限包含、上限不包含，最后一档可不设上限。</p></div>
          <Button variant="outline" onClick={addTier} disabled={saving || conflict}>＋ 添加档位</Button>
        </div>
        {!draft.tiers.length ? <div className="product-pricing-empty">尚未设置利润率档位。添加第一档并从 ¥0 开始。</div>
          : <div className="product-pricing-tier-list">
            {draft.tiers.map((tier, index) => <div className="product-pricing-tier" key={index}>
              <label className="account-field">
                <span>第 {index + 1} 档 · 下限（CNY）</span>
                <Input inputMode="decimal" value={tier.min_purchase_cny}
                  onChange={event => updateTier(index, { min_purchase_cny: event.target.value })} disabled={saving || conflict} />
              </label>
              <label className="account-field">
                <span>上限（CNY）</span>
                <Input inputMode="decimal" value={tier.max_purchase_cny}
                  onChange={event => updateTier(index, { max_purchase_cny: event.target.value })} disabled={saving || conflict}
                  placeholder={index === draft.tiers.length - 1 ? "留空 = 无上限" : "必填"} />
              </label>
              <label className="account-field">
                <span>利润率（%）</span>
                <Input inputMode="decimal" value={tier.profit_rate_percent}
                  onChange={event => updateTier(index, { profit_rate_percent: event.target.value })} disabled={saving || conflict}
                  placeholder="例如 25" />
              </label>
              <Button variant="destructive" className="product-pricing-remove-tier" aria-label={`删除第 ${index + 1} 档`}
                onClick={() => removeTier(index)} disabled={saving || conflict}>删除</Button>
            </div>)}
          </div>}
        <div className="product-pricing-actions">
          <Button variant="primary" className="product-pricing-save" onClick={() => void save()} disabled={!settings || conflict} loading={saving}>
            {saving ? "保存中…" : "保存设置"}
          </Button>
        </div>
      </>}
    </section>
  </section>;
}
