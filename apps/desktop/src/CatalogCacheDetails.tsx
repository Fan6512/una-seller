import { catalogCacheLabel, type CatalogCacheRow } from "./catalogCache";

export function CatalogCacheDetails({ site, logistic, row }: { site: string; logistic: string; row: CatalogCacheRow }) {
  return <details className="published-block">
    <summary>查看 Catalog 跟卖资格（本地记录）</summary>
    <p>{catalogCacheLabel(site, logistic, row)}</p>
    <p className="published-hint">竞争状态和建议买家价：未查询。当前版本尚未验证此接口的跨境账号权限，不发送平台请求、不改价。</p>
  </details>;
}
