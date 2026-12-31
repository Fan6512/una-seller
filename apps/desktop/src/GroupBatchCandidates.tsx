import { useConfirmation } from "./uiInteractions";
import { useState } from "react";
import type { GroupCopyBatchTarget, GroupCopyCandidates, ProductGroup } from "./collections";

type Row = { id: string; target: GroupCopyBatchTarget; label: string; before: string; after: string[]; adopted: boolean };

function rows(group: ProductGroup, candidates: GroupCopyCandidates): Row[] {
  const all: Row[] = [];
  for (const member of group.members) {
    const id = member.source_product_id;
    if (!id || member.lifecycle !== "active" || !Object.hasOwn(candidates.titles ?? {}, id)) continue;
    const title = candidates.titles?.[id];
    if (!title || !title.english || !title.spanish || !title.portuguese) continue;
    all.push({ id: "titles:" + id, target: { step: "titles", source_product_id: id },
      label: "成员三语标题", before: "原始来源标题：" + member.source_title,
      after: ["EN · " + title.english, "MX · " + title.spanish, "BR · " + title.portuguese], adopted: !!title.adopted });
  }
  const en = candidates.english;
  if (en?.description) {
    all.push({ id: "english", target: { step: "english" }, label: "组级英文详情",
      before: "组候选；原商品详情不参与修改。", after: [en.description, ...(en.missing_facts ?? []).map(x => "待核对：" + x)], adopted: !!en.adopted });
    const translation = candidates.translation;
    if (translation?.source_digest && translation.spanish && translation.portuguese) {
      all.push({ id: "translate", target: { step: "translate" }, label: "组级西语、葡语详情",
        before: "组候选；原商品详情不参与修改。", after: ["MX · " + translation.spanish, "BR · " + translation.portuguese,
          ...(translation.review_terms ?? []).map(x => "待核对：" + x)], adopted: !!translation.adopted });
    }
  }
  return all;
}

const confirmedAttributes = [
  ["material", "材质"], ["brand", "品牌"], ["model", "型号"], ["color", "颜色"], ["size", "尺寸"],
] as const;

export default function GroupBatchCandidates({ group, candidates, locked, onAdopt }: {
  group: ProductGroup; candidates: GroupCopyCandidates; locked: boolean;
  onAdopt: (targets: GroupCopyBatchTarget[]) => void;
}) {
  const ask = useConfirmation(group.id + group.input_digest);
  const [selected, setSelected] = useState<string[]>([]);
  const available = rows(group, candidates);
  const chosen = available.filter(row => !row.adopted && selected.includes(row.id));
  const attributes = confirmedAttributes.flatMap(([key, name]) => {
    const facts = group.procurement_confirmed_facts;
    const value = facts && Object.hasOwn(facts, key) ? facts[key] : null;
    return typeof value === "string" && value.trim() && Array.from(value).length <= 500 ? [{ name, value }] : [];
  });
  if (!available.length) return null;
  return <details className="product-group-procurement">
    <summary>批量核对与采纳组候选（{available.filter(row => !row.adopted).length} 项待采纳）</summary>
    <p className="product-group-note">仅选择已保存的文案候选。采纳标记保存在同款组，不覆盖商品草稿、不刊登、不调用 AI 服务。产品库批量更新需后续独立确认。</p>
    {available.map(row => <div className="product-group-members group-candidate" key={row.id}>
      <label><input type="checkbox" checked={row.adopted || selected.includes(row.id)} disabled={locked || row.adopted}
        onChange={event => setSelected(prev => event.target.checked ? [...prev, row.id] : prev.filter(id => id !== row.id))}/>
        {row.label} · {row.adopted ? "已采纳" : "未采纳"}</label>
      <label className="product-group-field">{row.before}
        <textarea readOnly rows={row.target.step === "titles" ? 3 : 7} value={row.after.join(row.target.step === "titles" ? "\n" : "\n\n")} aria-label={row.label + " 候选内容"}/>
      </label>
    </div>)}
    <p className="product-group-note">已确认属性（仅供核对，不自动填入类目属性）：</p>
    {attributes.length ? attributes.map(({name,value}) => <p className="product-group-note" key={name}>{name}：{value}</p>) :
      <p className="product-group-note">暂无可明确读取的已确认属性文本；不从原文或 AI 猜测。</p>}
    <button type="button" className="refresh-button" disabled={locked || chosen.length < 2 || chosen.length > 7} onClick={async () => {
      if (locked || chosen.length < 2 || chosen.length > 7 ||
          !await ask("确认在同款组采纳选中的 " + chosen.length + " 项已保存文案候选？不会修改商品或刊登。", "采纳所选文案")) return;
      onAdopt(chosen.map(row => row.target));
    }}>采纳选中组候选</button>
  </details>;
}
