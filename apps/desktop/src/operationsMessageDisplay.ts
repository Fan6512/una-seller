export type MessageMetric = { pending: number | null; observed_scopes: number; uncertain?: number };

export function messageCardDisplay(metric: MessageMetric | undefined, scopes: number, stale: boolean, description: string) {
  const partial = metric != null && metric.observed_scopes < scopes;
  const count = metric?.pending;
  const uncertain = metric?.uncertain ?? 0;
  const title = description + "；通知覆盖未完全核实，不代表平台全部待办" +
    (metric && scopes > 0 ? "；已观察 " + metric.observed_scopes + "/" + scopes + " 个授权范围" : "；暂无可用数据") +
    (uncertain > 0 ? "；" + uncertain + " 条索赔证据待核实（可能包含已计入待办的索赔）" : "") +
    (stale ? "；显示上次同步结果" : "");
  const note = [
    stale ? "上次同步" : "",
    partial ? (metric?.observed_scopes === 0 ? "尚无已同步范围" : "部分范围已同步") : "",
    uncertain > 0 ? "有索赔待核实" : "",
  ].filter(Boolean).join(" · ");
  return { count, title, note };
}
