import { useEffect, useState } from "react";
import {
  getProductPricingSettings,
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
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    void getProductPricingSettings(controller.signal).then(result => {
      if (controller.signal.aborted) return;
      setSettings(result);
      setDraft(fromSettings(result));
    }).catch(reason => {
      if (!controller.signal.aborted) setError(reason instanceof Error ? reason.message : "商品定价设置读取失败");
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, []);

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
    if (!settings || saving) return;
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
      setNotice("账户级商品定价设置已保存。自动目标净回款计算将在打包费计费单位确认后接入。");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "商品定价设置保存失败");
    } finally {
      setSaving(false);
    }
  };

  return <section className="account-settings product-pricing-settings" aria-label="商品定价设置">
    <div className="page-heading">
      <div>
        <h1>商品定价</h1>
        <p>账户级打包费、阶梯利润率与汇率设置。自动计算接通后，只影响采集箱内的自动模式商品。</p>
      </div>
    </div>
    {error && <p className="account-message error" role="alert">{error}</p>}
    {notice && <p className="account-message" role="status">{notice}</p>}
    <section className="account-card" aria-label="账户级定价规则">
      <div className="product-pricing-card-heading">
        <div><h2>账户级定价规则</h2><p>不同用户独立保存；设置不会自动改写已转入产品箱或已刊登商品。</p></div>
        <span className="product-pricing-revision">版本 {settings?.revision ?? "—"}</span>
      </div>
      {loading ? <p className="account-help">正在读取商品定价设置…</p> : <>
        <div className="product-pricing-settings-grid">
          <label className="account-field">
            全局打包费（CNY）
            <input inputMode="decimal" value={draft.package_fee_cny}
              onChange={event => setDraft(current => ({ ...current, package_fee_cny: event.target.value }))}
              placeholder="没有打包费请填 0" disabled={saving} />
            <small>当前计费单位尚待确认；确认前只保存设置，不参与自动目标净回款计算。</small>
          </label>
          <label className="account-field">
            汇率方式
            <select value={draft.fx_mode} disabled={saving}
              onChange={event => setDraft(current => ({ ...current, fx_mode: event.target.value as Draft["fx_mode"] }))}>
              <option value="auto">自动获取当天汇率</option>
              <option value="manual">手动填写汇率</option>
            </select>
            <small>汇率单位：CNY / USD。</small>
          </label>
          {draft.fx_mode === "manual" && <label className="account-field">
            手动汇率（1 USD = ? CNY）
            <input inputMode="decimal" value={draft.manual_fx_rate}
              onChange={event => setDraft(current => ({ ...current, manual_fx_rate: event.target.value }))}
              placeholder="例如 6.85" disabled={saving} />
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
          <div><h3>阶梯利润率</h3><p>按纯采购价格匹配；下限包含、上限不包含。最后一档上限留空表示无上限。</p></div>
          <button type="button" onClick={addTier} disabled={saving}>＋ 添加档位</button>
        </div>
        {!draft.tiers.length ? <div className="product-pricing-empty">尚未设置利润率档位。添加第一档并从 ¥0 开始。</div>
          : <div className="product-pricing-tier-list">
            {draft.tiers.map((tier, index) => <div className="product-pricing-tier" key={index}>
              <label className="account-field">
                <span>第 {index + 1} 档 · 下限（CNY）</span>
                <input inputMode="decimal" value={tier.min_purchase_cny}
                  onChange={event => updateTier(index, { min_purchase_cny: event.target.value })} disabled={saving} />
              </label>
              <label className="account-field">
                <span>上限（CNY）</span>
                <input inputMode="decimal" value={tier.max_purchase_cny}
                  onChange={event => updateTier(index, { max_purchase_cny: event.target.value })} disabled={saving}
                  placeholder={index === draft.tiers.length - 1 ? "留空 = 无上限" : "必填"} />
              </label>
              <label className="account-field">
                <span>利润率（%）</span>
                <input inputMode="decimal" value={tier.profit_rate_percent}
                  onChange={event => updateTier(index, { profit_rate_percent: event.target.value })} disabled={saving}
                  placeholder="例如 25" />
              </label>
              <button type="button" className="product-pricing-remove-tier"
                onClick={() => removeTier(index)} disabled={saving}>删除</button>
            </div>)}
          </div>}
        <div className="product-pricing-actions">
          <span>档位数量不设固定上限；保存时校验连续、不重叠及利润率小于 100%。</span>
          <button type="button" className="product-pricing-save" onClick={() => void save()} disabled={saving || !settings}>
            {saving ? "正在保存…" : "保存商品定价设置"}
          </button>
        </div>
      </>}
    </section>
  </section>;
}
