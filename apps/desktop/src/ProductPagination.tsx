import { useEffect, useState } from "react";

import { lastProductPageOffset } from "./productPaginationRules";
export { lastProductPageOffset, validProductTotal } from "./productPaginationRules";
export function ProductPagination({ offset, pageSize, total, hasMore, disabled, onChange, refreshing = false }: {
  offset: number; pageSize: number; total: number | null; hasMore: boolean; disabled: boolean;
  onChange: (offset: number) => void; refreshing?: boolean;
}) {
  const current = Math.floor(offset / pageSize) + 1;
  const pageCount = total === null ? null : Math.ceil(total / pageSize);
  const last = total === null ? null : lastProductPageOffset(total,pageSize)/pageSize+1;
  const [jump,setJump]=useState(String(current));
  useEffect(()=>setJump(String(current)),[current]);
  const value=Number(jump);
  const valid=last !== null && Number.isSafeInteger(value) && value>=1 && value<=last;
  return <div className="list-footer product-pagination">
    <span aria-live="polite">{pageCount === 0 ? "共 0 页" : "第 "+current+" 页 / "+(pageCount===null?"总页数待核实":"共 "+pageCount+" 页")}
      {total!==null && <> · {total} 项{refreshing?"（上次核实）":""}</>}</span>
    <div className="page-actions">
      <button type="button" disabled={disabled||offset===0} onClick={()=>onChange(0)}>首页</button>
      <button type="button" disabled={disabled||offset===0} onClick={()=>onChange(Math.max(0,offset-pageSize))}>上一页</button>
      <button type="button" disabled={disabled||!hasMore||offset+pageSize>100000} onClick={()=>onChange(offset+pageSize)}>下一页</button>
      {last!==null && last>1 && <><button type="button" disabled={disabled||current===last} onClick={()=>onChange((last-1)*pageSize)}>末页</button>
      <label>跳至 <input aria-label="跳至页码" type="number" min={1} max={last} step={1} value={jump} disabled={disabled}
        onChange={e=>setJump(e.target.value)} onKeyDown={e=>{if(e.key==="Enter"&&!disabled&&valid) {e.preventDefault();onChange((value-1)*pageSize);}}}/></label>
      <button type="button" disabled={disabled||!valid||value===current} onClick={()=>onChange((value-1)*pageSize)}>跳转</button></>}
    </div>
    {pageCount!==null&&last!==null&&pageCount>last&&<small>超出可浏览范围，请缩小筛选条件。</small>}
  </div>;
}
