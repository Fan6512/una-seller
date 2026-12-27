import { useEffect, useState } from "react";
import { publicationHistory, publicationRejectionReason } from "./ownProducts";
import { publicationRecordLabel } from "./publicationRecords";
import { PublicationMarketDetails } from "./PublicationMarketDetails";
import { Button, Input, Select } from "./ui";
import "./publicationHistory.css";

type Page = Awaited<ReturnType<typeof publicationHistory>>;

export default function PublicationHistory({open}:{open:(id:string,guard:()=>boolean)=>void}) {
  const [query,setQuery] = useState("");
  const [filter,setFilter] = useState({query:"",state:"",offset:0});
  const [page,setPage] = useState<Page>();
  const [error,setError] = useState(false);
  function search(state=filter.state, offset=0, text=query.trim()) {
    setPage(undefined);
    setError(false);
    setFilter({query:text,state,offset});
  }
  useEffect(()=>{
    const controller = new AbortController();
    publicationHistory(filter.query,filter.state,filter.offset,
      AbortSignal.any([controller.signal,AbortSignal.timeout(15000)]))
      .then(data=>{
        if (!Array.isArray(data?.records) || typeof data.more !== "boolean") throw Error();
        if (!controller.signal.aborted) setPage(data);
      })
      .catch(()=>{ if (!controller.signal.aborted) setError(true); });
    return ()=>controller.abort();
  },[filter]);

  const move = (delta:number)=>search(filter.state,filter.offset+delta,filter.query);
  return <section className="publication-history" aria-label="刊登记录">
    <h1 className="una-visually-hidden">刊登记录</h1>
    <form onSubmit={e=>{e.preventDefault();search();}}>
      <Input aria-label="搜索刊登记录" placeholder="商品标题、产品编号、店铺、站点、物流或请求 ID" maxLength={120}
        value={query} onChange={e=>setQuery(e.target.value)}/>
      <Select aria-label="提交状态" value={filter.state} onChange={e=>search(e.target.value,0,filter.query)}>
        <option value="">全部状态</option><option value="success">成功</option>
        <option value="submitting">提交中</option><option value="pending_verify">待核实</option>
        <option value="confirmed_not_created">确认未创建</option><option value="unknown">未知</option>
      </Select>
      <Button type="submit" size="compact">搜索</Button>
      <Button type="button" variant="ghost" size="compact" onClick={()=>{setQuery("");search("",0,"");}}>重置筛选</Button>
    </form>
    {error ? <p role="alert">刊登记录读取失败 <Button onClick={()=>move(0)}>重试读取</Button></p>
      : !page ? <p role="status">正在读取刊登记录…</p>
      : !page.records.length ? <p role="status">{filter.query || filter.state ? "没有匹配的刊登记录" : "本页暂无刊登记录"}</p>
      : <div className="history-scroll" tabIndex={0} role="region" aria-label="刊登明细">
        <table><thead><tr><th>店铺 / 站点</th><th>商品标题 / 产品编号 / 请求 ID</th><th>提交结果</th><th>提交时间</th></tr></thead>
          <tbody>{page.records.map(r=>{
            const reason = r.platform_http_status===429 && r.state!=="success" ? "平台限流（HTTP 429）" : publicationRejectionReason({...r,state:r.state==="success"?"success":undefined});
            const show = ()=>open(r.product_id,()=>true);
            return <tr key={r.request_id} onDoubleClick={show}>
              <td>{r.store_name}<small>{r.site_id} · {r.logistic_type}</small>
                {!r.scope_current && <small>当前映射未确认</small>}</td>
              <td><Button size="compact" variant="ghost" onClick={e=>{e.stopPropagation();show();}}
                onDoubleClick={e=>e.stopPropagation()}>{r.product_title}{r.product_number && " · "+r.product_number}</Button>
                {reason && <small className="published-alert">{reason}</small>}
                <small>版本 {r.product_revision} · {r.request_id}</small>
                <PublicationMarketDetails record={r}/></td>
              <td>{publicationRecordLabel(r)}
                {!reason && r.platform_http_status && <small>HTTP {r.platform_http_status}</small>}</td>
              <td>{new Date(r.submitted_at).toLocaleString()}</td>
            </tr>;
          })}</tbody></table></div>}
    {page && <footer><Button size="compact" disabled={!filter.offset} onClick={()=>move(-50)}>上一页</Button>
      第 {filter.offset/50+1} 页
      <Button size="compact" disabled={!page.more} onClick={()=>move(50)}>下一页</Button></footer>}
  </section>;
}
