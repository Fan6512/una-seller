import { useId, useLayoutEffect, useRef, useState } from "react";
import { authLifetime } from "./auth";
import { getOwnProduct, getOwnProductPage, type OwnProductSummary } from "./ownProducts";
import { compareSheets, limits, makeSheets, ownerMarker, type Change, type Mode } from "./productWorkbookModel";
import { Button } from "./ui";
import { Dialog } from "./uiInteractions";
import "./productWorkbook.css";

export function ProductWorkbookAction({accountId,disabled}:{accountId:string;disabled:boolean}) {
  const [open,setOpen]=useState(false),[error,setError]=useState("");
  const trigger=useRef<HTMLButtonElement>(null);
  return <><Button ref={trigger} variant="outline" size="compact" disabled={disabled}
    title={disabled?"请先保存或放弃产品箱中的未保存编辑":undefined} onClick={()=>{setError("");setOpen(true);}}>Excel 工作簿</Button>
    {open&&<Dialog open title="产品库 Excel 工作簿" description="从选定商品导出可编辑表格，或在本机比较改动。预览不会修改商品、原图或刊登。"
      onRequestClose={()=>setOpen(false)} returnFocusRef={trigger} onUnavailable={()=>{setOpen(false);setError("当前客户端不能打开工作簿窗口。");}} onCloseFailure={()=>setError("无法关闭，请重试。")}>
      <WorkbookPanel accountId={accountId} close={()=>setOpen(false)}/></Dialog>}{error&&<span role="alert">{error}</span>}</>;
}
function WorkbookPanel({accountId,close}:{accountId:string;close:()=>void}){
  const [query,setQuery]=useState(""),[items,setItems]=useState<OwnProductSummary[]>([]),[selected,setSelected]=useState<OwnProductSummary[]>([]);
  const [mode,setMode]=useState<Mode>("products"),[busy,setBusy]=useState(false),[status,setStatus]=useState(""),[error,setError]=useState("");
  const [changes,setChanges]=useState<Change[]|null>(null),[url,setUrl]=useState(""),[file,setFile]=useState<File|null>(null);
  const controller=useRef<AbortController|null>(null),download=useRef(""),lifetime=useRef(authLifetime()),input=useRef<HTMLInputElement>(null);
  const inputId=useId();
  function clearResult(){setChanges(null);setStatus("");setError("");if(download.current){URL.revokeObjectURL(download.current);download.current="";}setUrl("");}
  useLayoutEffect(()=>{
    const session=lifetime.current;
    const clear=()=>{controller.current?.abort();if(download.current){URL.revokeObjectURL(download.current);download.current="";}};
    const end=()=>{clear();close();};
    if(session.aborted)end();session.addEventListener("abort",end,{once:true});
    return ()=>{session.removeEventListener("abort",end);clear();};
  },[]); // component remounts for each dialog/account; abort at logout even before the next render
  async function run(work:(signal:AbortSignal)=>Promise<void>){
    if(controller.current||lifetime.current.aborted)return;
    clearResult();const op=new AbortController();controller.current=op;setBusy(true);
    try{await work(op.signal);}catch(e){if(!op.signal.aborted)setError(e instanceof Error?e.message:"无法完成本次操作。");}
    finally{if(controller.current===op){controller.current=null;if(!op.signal.aborted)setBusy(false);}}
  }
  const search=()=>void run(async signal=>{
    setItems([]); const page=await getOwnProductPage(query,0,signal);signal.throwIfAborted();setItems(page.items);
    setStatus(page.hasMore?"只列出前 24 项，请缩小搜索范围。":page.items.length?"勾选本次参与比较的商品。":"未找到商品。");
  });
  async function current(signal:AbortSignal){
    const rows=[];
    for(const selectedItem of selected){
      signal.throwIfAborted(); const p=await getOwnProduct(selectedItem.id,signal);
      if(p.id!==selectedItem.id||p.revision<1)throw Error("商品身份发生变化，请重新选择。");
      rows.push(p);
    }
    signal.throwIfAborted();return rows;
  }
  const exportExcel=()=>void run(async signal=>{
    const {writeWorkbook}=await import("./productWorkbookFile"); const scope=await ownerMarker(accountId);
    const rows=await current(signal); const blob=await writeWorkbook(makeSheets(scope,rows,mode));
    signal.throwIfAborted();download.current=URL.createObjectURL(blob);setUrl(download.current);setStatus("工作簿已生成，请点击保存。");
  });
  const preview=()=>void run(async signal=>{
    if(!file||file.size>limits.file||!/\.xlsx$/i.test(file.name))throw Error("请选择不超过 3 MiB 的 .xlsx 文件。");
    const {readWorkbook}=await import("./productWorkbookFile");let sheets;
    try{sheets=await readWorkbook(file,signal);}catch(e){signal.throwIfAborted();throw Error("工作簿未通过核对。"+(e instanceof Error&&/[\u4e00-\u9fff]/.test(e.message)?e.message:"请使用未加密的标准 .xlsx 模板。"));}
    const scope=await ownerMarker(accountId);const rows=await current(signal);
    const result=compareSheets(scope,rows,sheets);signal.throwIfAborted();setChanges(result);
  });
  return <div className="product-excel-panel">
    <form onSubmit={e=>{e.preventDefault();search();}}><label>查找产品箱商品 <input value={query} disabled={busy} maxLength={200} onChange={e=>{setQuery(e.target.value);setItems([]);}} placeholder="输入商品关键词"/></label>
      <Button variant="outline" type="submit" disabled={busy}>查找</Button></form>
    <fieldset disabled={busy}><legend>参与本次比较（已选 {selected.length} / 24）</legend>
      {Array.from(new Map([...selected,...items].map(p=>[p.id,p])).values()).map(p=><label key={p.id} className="product-excel-item">
        <input type="checkbox" checked={selected.some(s=>s.id===p.id)} disabled={selected.length>=24&&!selected.some(s=>s.id===p.id)}
          onChange={e=>{clearResult();setSelected(e.target.checked?[...selected,p]:selected.filter(s=>s.id!==p.id));}}/>{p.title}</label>)}
      {!items.length&&!selected.length&&<span>先查找，再勾选要导出或核对的商品。</span>}
    </fieldset>
    <section aria-label="导出"><label>导出内容 <select disabled={busy} value={mode} onChange={e=>{setMode(e.target.value as Mode);clearResult();}}>
      <option value="products">商品及 SKU</option><option value="sku">仅 SKU</option></select></label>
      <Button variant="outline" onClick={exportExcel} disabled={busy||!selected.length}>生成 Excel</Button>
      {url&&<a download={mode==="sku"?"UNA-SKU.xlsx":"UNA-产品库.xlsx"} href={url}>保存 .xlsx</a>}</section>
    <section aria-label="差异预览"><label htmlFor={inputId}>已编辑的 .xlsx（最多 3 MiB）</label>
      <input id={inputId} ref={input} type="file" accept=".xlsx" disabled={busy} onChange={e=>{clearResult();setFile(e.target.files?.[0]??null);}}/>
      <Button disabled={busy||!file||!selected.length} onClick={preview}>比较已保存版本</Button></section>
    <p>文件不上传。比较前只读刷新勾选商品；留白不清空原值，删除表格行不删除商品。未保存的编辑不参与比较。</p>
    {error&&<p role="alert">{error}</p>}<span role="status">{busy?"正在处理…":status}</span>
    {changes&&<section aria-label="差异结果"><p role="status">{changes.length?"发现 "+changes.length+" 处差异，未写入。":"没有差异，未写入。"}</p>
      {changes.length>0&&<div className="product-excel-diff"><table><thead><tr><th>商品 / SKU</th><th>字段</th><th>已保存值</th><th>表格值</th></tr></thead><tbody>
        {changes.map((c,i)=><tr key={i}><td>{selected.find(p=>p.id===c.product)?.title}<small>{c.variant||c.product}</small></td><td>{c.field}</td><td>{c.before||"（空）"}</td><td>{c.after}</td></tr>)}</tbody></table></div>}</section>}
    <Button variant="outline" onClick={close}>关闭</Button>
  </div>;
}
