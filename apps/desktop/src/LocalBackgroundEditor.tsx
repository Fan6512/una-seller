import { imageProcessing, subscribeImageProcessing } from "./localImageProcessing";
import { useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { Button, Field, NumberInput, Select } from "./ui";
import { Dialog } from "./uiInteractions";
import { analyzeBackground, decodeBackground, encodeBackground, limits, renderBackgroundPreview,
  sampleCorner, type Background, type Corner, type Pixels, type Selection } from "./localBackground";
import "./localBackgroundEditor.css";

export default function LocalBackgroundEditor({onApply,onOpenChange}:{onApply?:(file:File)=>boolean|Promise<boolean>;onOpenChange?:(open:boolean)=>void}){
  const trigger=useRef<HTMLButtonElement>(null);
  const [open,setOpen]=useState(false),[fault,setFault]=useState("");
  const close=()=>{setOpen(false);onOpenChange?.(false);};
  return <><Button ref={trigger} variant="secondary" size="compact" onClick={()=>{setFault("");setOpen(true);onOpenChange?.(true);}}>本地背景去除</Button>
    {fault&&<small role="alert">{fault}</small>}
    {open&&<BackgroundSession onApply={onApply} trigger={trigger} close={close} unavailable={()=>{close();setFault("无法打开本地背景处理窗口。");}}/>}</>;
}

function BackgroundSession({onApply,trigger,close,unavailable}:{onApply?:(file:File)=>boolean|Promise<boolean>;trigger:RefObject<HTMLButtonElement|null>;close:()=>void;unavailable:()=>void}){
  const busy=useSyncExternalStore(subscribeImageProcessing,imageProcessing);
  const reading=useRef(false),epoch=useRef(0),url=useRef<string|null>(null),originalCanvas=useRef<HTMLCanvasElement>(null),resultCanvas=useRef<HTMLCanvasElement>(null);
  const [source,setSource]=useState<Pixels|null>(null),[corner,setCorner]=useState<Corner>("tl"),[tolerance,setTolerance]=useState("12");
  const [background,setBackground]=useState<Background>("transparent"),[selection,setSelection]=useState<Selection|null>(null);
  const [download,setDownload]=useState<{blob:Blob;url:string;name:string}|null>(null),[error,setError]=useState(""),[showConfirm,setShowConfirm]=useState(false);
  const [paintError,setPaintError]=useState("");
  const applying=useRef(false),[saving,setSaving]=useState(false),alive=useRef(true);
  function invalidate(){
    ++epoch.current;
    if(url.current){URL.revokeObjectURL(url.current);url.current=null;}
  }
  useLayoutEffect(()=>{alive.current=true;return()=>{alive.current=false;invalidate();};},[]);
  function change(){invalidate();setSelection(null);setDownload(null);setError("");}
  function requestClose(){if(applying.current)return;if(source||reading.current)setShowConfirm(true);else close();}
  const threshold=/^\d{1,2}$/.test(tolerance)?Number(tolerance):NaN;
  const validThreshold=Number.isInteger(threshold)&&threshold>=0&&threshold<=limits.tolerance;
  let sample:[number,number,number]|null=null;
  if(source)try{sample=sampleCorner(source,corner);}catch{/* explicit message below */}
  async function choose(file?:File){
    if(!file||imageProcessing()||source||showConfirm||applying.current)return;
    change();const token=epoch.current;reading.current=true;
    try{const decoded=await decodeBackground(file,()=>epoch.current===token);if(epoch.current===token)setSource(decoded);}
    catch(e){if(epoch.current===token)setError(e instanceof Error?e.message:"无法读取原图。");}
    finally{reading.current=false;}
  }
  async function analyze(){
    if(!source||imageProcessing()||!sample||!validThreshold||showConfirm||applying.current)return;
    change();const token=epoch.current;
    try{const result=await analyzeBackground(source,corner,threshold,()=>epoch.current===token);if(epoch.current===token)setSelection(result);}
    catch(e){if(epoch.current===token)setError(e instanceof Error?e.message:"无法分析背景。");}
  }
  async function generate(){
    if(!source||!selection||!selection.removed||!selection.remaining||imageProcessing()||showConfirm||paintError||download||applying.current)return;
    const token=epoch.current;setError("");
    try{
      const blob=await encodeBackground(source,selection,background,()=>epoch.current===token);
      if(epoch.current!==token)return;
      const next=URL.createObjectURL(blob);url.current=next;
      setDownload({blob,url:next,name:"una-background-"+Date.now()+".png"});
    }catch(e){if(epoch.current===token)setError(e instanceof Error?e.message:"无法生成 PNG 副本。");}
  }
  useLayoutEffect(()=>{
    if(!source)return;
    try{
      if(originalCanvas.current)renderBackgroundPreview(originalCanvas.current,source);
      if(resultCanvas.current&&selection)renderBackgroundPreview(resultCanvas.current,source,selection,background);
      setPaintError("");
    }catch{setPaintError("预览不可用，不能导出。");}
  },[source,selection,background]);
  async function apply(){
    if(!onApply||!download||showConfirm||applying.current)return;
    applying.current=true;setSaving(true);setError("");
    try{
      if(await onApply(new File([download.blob],download.name,{type:"image/png"}))){if(alive.current)close();}
      else if(alive.current)setError("未确认保存。本地副本已保留；请先核实商品状态，再决定是否重试。");
    }catch{if(alive.current)setError("保存结果待核实。本地副本已保留，请核实商品状态。");}
    finally{applying.current=false;if(alive.current)setSaving(false);}
  }
  return <Dialog open title="本地背景去除（纯色）" description="仅处理与选定角落颜色相似、连到图片边缘的区域。不是 AI 抠图；复杂背景、阴影、与背景同色的主体可能处理不准。"
    returnFocusRef={trigger} closeDisabled={saving} onRequestClose={requestClose} onUnavailable={unavailable} onCloseFailure={()=>setError("窗口未关闭，请重试。")}>
    <section className="background-editor">
      {showConfirm&&<div className="background-confirm" role="group" aria-label="放弃本次处理">
        <p>关闭后不保留本次处理。已下载副本不受影响。</p>
        <Button size="compact" variant="secondary" autoFocus onClick={()=>setShowConfirm(false)}>继续处理</Button>
        <Button size="compact" variant="destructive" onClick={close}>放弃并关闭</Button>
      </div>}
      <fieldset disabled={showConfirm||saving} className="background-session">
        <legend className="una-visually-hidden">本地背景处理</legend>
        {!source?<Field label="选择本机 PNG / JPEG 原图" hint="本地处理，保留原文件。最大 16 MiB、2048 × 2048 像素。">
          {bind=><input {...bind} type="file" accept="image/png,image/jpeg" disabled={busy} onChange={e=>{
            const file=e.currentTarget.files?.[0];e.currentTarget.value="";void choose(file);
          }}/>}</Field>:<>
          <div className="background-previews">
            <figure><div className="background-preview"><canvas ref={originalCanvas} aria-label="原图预览"/></div><figcaption>原图 · {source.width} × {source.height}</figcaption></figure>
            <figure><div className="background-preview">{selection?<canvas ref={resultCanvas} aria-label="背景去除预览"/>:<span>设置颜色并分析后查看结果</span>}</div>
              <figcaption>结果预览 · {background==="white"?"白底":"透明底"}</figcaption></figure>
          </div>
          <div className="background-fields">
            <Field label="背景取色角落" hint={sample?"参考 RGB："+sample.join("，"):"角落不是不透明背景，请换一个。"}>
              {bind=><Select {...bind} size="compact" value={corner} onChange={e=>{if(applying.current)return;change();setCorner(e.target.value as Corner);}}>
                <option value="tl">左上</option><option value="tr">右上</option><option value="bl">左下</option><option value="br">右下</option>
              </Select>}</Field>
            <Field label="颜色容差" hint="0 为完全同色；提高会扩大去除区域。" error={!validThreshold?"请输入 0–64 整数。":undefined}>
              {bind=><NumberInput {...bind} size="compact" min={0} max={64} step={1} value={tolerance} onChange={e=>{if(applying.current)return;change();setTolerance(e.target.value);}}/>}</Field>
            <Field label="输出背景">{bind=><Select {...bind} size="compact" value={background}
              onChange={e=>{if(applying.current)return;invalidate();setDownload(null);setError("");setBackground(e.target.value as Background);}}>
              <option value="transparent">透明背景</option><option value="white">白色背景</option>
            </Select>}</Field>
          </div>
          <div className="background-actions">
            <Button size="compact" variant="secondary" disabled={busy||!sample||!validThreshold} onClick={()=>void analyze()}>分析背景</Button>
            {!download?<Button size="compact" disabled={busy||!selection?.removed||!selection?.remaining||!!paintError} onClick={()=>void generate()}>生成 PNG 副本</Button>
              :<a href={download.url} download={download.name} onClick={e=>{if(showConfirm||applying.current)e.preventDefault();}}>下载 PNG 副本</a>}
        {download&&!showConfirm&&!saving&&!paintError&&onApply&&<Button size="compact" disabled={busy} onClick={()=>void apply()}>添加到商品</Button>}
          </div>
          {selection&&<p role="status">{!selection.remaining?"未保留可见主体，请减小容差或换角落。":
            !selection.removed?"没有可去除的不透明纯色区域。": "拟去除 "+selection.removed+" 个不透明像素。请对照原图确认没有误删商品，再导出。"} </p>}
          {download&&<p role="status">副本已生成，可下载到本机。</p>}
          <small>四邻接，仅去除颜色匹配的不透明像素；原有半透明边缘及内部不连通颜色保持。白底会将透明区域合成为白色。</small>
        </>}
      </fieldset>
      {saving&&<p role="status">正在确认或保存图片，请等待结果；已发出的保存不会因关闭窗口取消。</p>}
      {busy&&<p role="status">本机图片处理中；关闭或修改参数会废弃旧结果，正在运行的操作结束后才能开始下一项。</p>}
      {(error||paintError)&&<p role="alert">{error||paintError}</p>}
    </section>
  </Dialog>;
}
