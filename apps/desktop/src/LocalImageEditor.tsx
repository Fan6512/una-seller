import { imageProcessing, subscribeImageProcessing } from "./localImageProcessing";
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import { Button, Field, NumberInput, Select } from "./ui";
import { Dialog } from "./uiInteractions";
import { decodeLocal, drawEdit, exportPng, invalidEdit, original, record, redo, sameEdit, undo, type Edit, type History } from "./localImageEdit";
import "./localImageEditor.css";

const controls = [
  ["x","左起点"],["y","上起点"],["cropW","裁剪宽"],["cropH","裁剪高"],["width","输出宽"],["height","输出高"],
] as const;
type Coordinates = typeof controls[number][0];
type Form = Omit<Edit, Coordinates> & Record<Coordinates,string>;
function editForm(e:Edit):Form {
  return {...e,x:String(e.x),y:String(e.y),cropW:String(e.cropW),cropH:String(e.cropH),width:String(e.width),height:String(e.height)};
}
function parseForm(f:Form):Edit {
  const number=(s:string)=>/^\d{1,4}$/.test(s)?Number(s):NaN;
  return {...f,x:number(f.x),y:number(f.y),cropW:number(f.cropW),cropH:number(f.cropH),width:number(f.width),height:number(f.height)};
}

export default function LocalImageEditor({onApply,onOpenChange}:{onApply?:(file:File)=>boolean|Promise<boolean>;onOpenChange?:(open:boolean)=>void}) {
  const trigger=useRef<HTMLButtonElement>(null);
  const [open,setOpen]=useState(false),[error,setError]=useState("");
  const close=()=>{setOpen(false);onOpenChange?.(false);};
  return <><Button ref={trigger} size="compact" variant="secondary" onClick={()=>{setError("");setOpen(true);onOpenChange?.(true);}}>本地图片编辑</Button>
    {error&&<span role="alert">{error}</span>}
    {open&&<Editor onApply={onApply} trigger={trigger} onClose={close} onUnavailable={()=>{close();setError("无法打开本地图片编辑器。");}}/>}</>;
}

function Editor({onApply,trigger,onClose,onUnavailable}:{onApply?:(file:File)=>boolean|Promise<boolean>;trigger:RefObject<HTMLButtonElement|null>;onClose:()=>void;onUnavailable:()=>void}) {
  const [source,setSource]=useState<ImageBitmap|null>(null),[loading,setLoading]=useState(false),[error,setError]=useState("");
  const [dirty,setDirty]=useState(false),[confirm,setConfirm]=useState(false);
  const applying=useRef(false),[saving,setSaving]=useState(false),[applyFault,setApplyFault]=useState("");
  const alive=useRef(true), active=useRef<ImageBitmap|null>(null), reading=useRef(false);
  const processing=useSyncExternalStore(subscribeImageProcessing,imageProcessing);
  useLayoutEffect(()=>{alive.current=true;return ()=>{alive.current=false;active.current?.close();active.current=null;};},[]);
  async function select(file?:File) {
    if(!file||reading.current||active.current||imageProcessing())return;
    reading.current=true;setLoading(true);setError("");
    try {
      const image=await decodeLocal(file);
      if(!alive.current){image.close();return;}
      active.current=image;setSource(image);
    } catch(e){if(alive.current)setError(e instanceof Error?e.message:"无法读取本地原图。");}
    finally{reading.current=false;if(alive.current)setLoading(false);}
  }
  async function apply(file:File){
    if(!onApply||confirm||applying.current)return;
    applying.current=true;setSaving(true);setApplyFault("");
    try{
      if(await onApply(file)){if(alive.current)onClose();}
      else if(alive.current)setApplyFault("未确认保存。本地副本已保留；请先核实商品状态，再决定是否重试。");
    }catch{if(alive.current)setApplyFault("保存结果待核实。本地副本已保留，请核实商品状态。");}
    finally{applying.current=false;if(alive.current)setSaving(false);}
  }
  return <Dialog open title="本地图片编辑" description="从本机原图生成 PNG 副本。本地处理，保留原图；透明底不会移除照片里的背景。"
    returnFocusRef={trigger} closeDisabled={saving} onRequestClose={()=>{if(applying.current)return;if(dirty)setConfirm(true);else onClose();}} onUnavailable={onUnavailable}
    onCloseFailure={()=>setError("窗口未关闭，请重试。")}>
    <section className="local-image-studio">
      {confirm&&<div className="local-image-confirm" role="group" aria-label="放弃编辑">
        <p>关闭后本次编辑不会保留。已下载的副本不受影响。</p>
        <Button size="compact" variant="secondary" autoFocus onClick={()=>setConfirm(false)}>继续编辑</Button>
        <Button size="compact" variant="destructive" onClick={onClose}>放弃并关闭</Button></div>}
      {!source?<Field label="选择本机 PNG / JPEG 原图" hint="最大 16 MiB，边长不超过 4096 像素，最多 1200 万像素。">
        {bind=><input {...bind} type="file" accept="image/png,image/jpeg" disabled={loading||processing} onChange={e=>{
          const f=e.currentTarget.files?.[0];e.currentTarget.value="";void select(f);
        }}/>}</Field>:<Studio onApply={onApply?apply:undefined} applying={applying} bitmap={source} disabled={confirm||saving} onDirty={setDirty}/>}
      {!source&&processing&&<p role="status">{loading?"正在读取本机文件…":"上一次图片处理尚未结束，请稍候。"}</p>}
      {saving&&<p role="status">正在确认或保存图片，请等待结果；已发出的保存不会因关闭窗口取消。</p>}
      {applyFault&&<p role="alert">{applyFault}</p>}
      {error&&<p role="alert">{error}</p>}
    </section>
  </Dialog>;
}

function Studio({onApply,applying,bitmap,disabled,onDirty}:{onApply?:(file:File)=>Promise<void>;applying:RefObject<boolean>;bitmap:ImageBitmap;disabled:boolean;onDirty:(value:boolean)=>void}) {
  const base=original(bitmap);
  const [h,setH]=useState<History>(()=>({past:[],current:base,future:[]}));
  const [form,setForm]=useState(()=>editForm(base));
  const [before,setBefore]=useState(false),[hold,setHold]=useState(false);
  const busy=useSyncExternalStore(subscribeImageProcessing,imageProcessing);
  const [fault,setFault]=useState(""),[paintFault,setPaintFault]=useState("");
  const [candidate,setCandidate]=useState<{blob:Blob;url:string;name:string}|null>(null);
  const encoded=useRef<string|null>(null), epoch=useRef(0), canvas=useRef<HTMLCanvasElement>(null);
  const draft=parseForm(form), pending=!sameEdit(draft,h.current), issue=invalidEdit(draft,bitmap);
  const changed=pending||!sameEdit(base,h.current);
  useLayoutEffect(()=>onDirty(changed),[onDirty,changed]);
  function release() {
    ++epoch.current;
    if(encoded.current){URL.revokeObjectURL(encoded.current);encoded.current=null;}
  }
  useLayoutEffect(()=>()=>release(),[]);
  function clearCandidate(){release();setCandidate(null);setFault("");}
  function update(next:History) {
    if(applying.current)return;
    clearCandidate();setBefore(false);setHold(false);setH(next);setForm(editForm(next.current));
  }
  function updateForm(next:Form){if(applying.current)return;clearCandidate();setForm(next);}
  const compare=before||hold;
  useLayoutEffect(()=>{
    if(!canvas.current)return;
    try { drawEdit(canvas.current,bitmap,compare?original(bitmap):h.current,true);setPaintFault(""); }
    catch{canvas.current.width=canvas.current.height=1;setPaintFault("预览不可用，不能导出。");}
  },[bitmap,h.current,compare]);
  useEffect(()=>{const up=()=>setHold(false);window.addEventListener("blur",up);window.addEventListener("keyup",up);
    return()=>{window.removeEventListener("blur",up);window.removeEventListener("keyup",up);};},[]);
  async function encode() {
    if(disabled||applying.current||compare||pending||issue||imageProcessing()||paintFault)return;
    const token=++epoch.current;setFault("");
    try {
      const blob=await exportPng(bitmap,h.current);
      if(epoch.current!==token)return;
      const url=URL.createObjectURL(blob);encoded.current=url;
      setCandidate({blob,url,name:"una-edited-"+Date.now()+".png"});
    } catch(e){if(epoch.current===token)setFault(e instanceof Error?e.message:"无法生成 PNG 副本。");}
  }
  return <fieldset disabled={disabled} className="local-image-session" onKeyDown={e=>{
    if(disabled||applying.current||e.nativeEvent.isComposing||e.altKey||e.target instanceof HTMLInputElement||e.target instanceof HTMLSelectElement)return;
    if(!e.ctrlKey&&!e.metaKey&&e.key.toLowerCase()==="m"){setHold(true);e.preventDefault();}
    if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==="z"&&!pending){e.preventDefault();e.stopPropagation();update(e.shiftKey?redo(h):undo(h));}
  }}>
    <legend className="una-visually-hidden">图片编辑会话</legend>
    <div className="local-image-toolbar">
      <Button variant="secondary" size="compact" disabled={pending||!h.past.length} onClick={()=>update(undo(h))}>撤销</Button>
      <Button variant="secondary" size="compact" disabled={pending||!h.future.length} onClick={()=>update(redo(h))}>重做</Button>
      <Button variant="secondary" size="compact" disabled={!changed} onClick={()=>update(record(h,base))}>恢复原图</Button>
      <Button variant="outline" size="compact" aria-pressed={compare} onClick={()=>{if(!applying.current)setBefore(!before);}}>查看原图</Button>
    </div>
    <div className="local-image-workspace">
      <figure><div className="local-image-canvas"><canvas ref={canvas} aria-label={compare?"原图预览":"编辑结果预览"}/></div>
        <figcaption>{compare?"原图":"编辑结果"} · {compare?bitmap.width:h.current.width} × {compare?bitmap.height:h.current.height} 像素</figcaption>
      </figure>
      <div className="local-image-tools">
        <h3>裁剪与输出</h3>
        <div className="local-image-grid">{controls.map(([k,label])=><Field key={k} label={label} unit="像素">
          {bind=><NumberInput {...bind} size="compact" step="1" min={k==="x"||k==="y"?0:1} max={4096} value={form[k]}
            onChange={e=>updateForm({...form,[k]:e.target.value})}/>}</Field>)}</div>
        <Field label="顺时针旋转">{bind=><Select {...bind} size="compact" value={form.angle} onChange={e=>{
          const angle=Number(e.target.value) as Edit["angle"],swap=angle%180!==form.angle%180;
          updateForm({...form,angle,width:swap?form.height:form.width,height:swap?form.width:form.height});
        }}>{[0,90,180,270].map(a=><option key={a} value={a}>{a}°</option>)}</Select>}</Field>
        <Field label="输出背景">{bind=><Select {...bind} size="compact" value={form.background}
          onChange={e=>updateForm({...form,background:e.target.value as Edit["background"]})}>
          <option value="transparent">保留透明</option><option value="white">白色填充</option>
        </Select>}</Field>
        <small>等比居中，不拉伸。宽高比不同的输出用所选背景补边。</small>
        {issue&&<p role="alert">{issue}</p>}
        <Button size="compact" variant="secondary" disabled={!pending||!!issue} onClick={()=>update(record(h,draft))}>应用到预览</Button>
      </div>
    </div>
    <div className="local-image-toolbar">
      {!candidate||compare?<Button size="compact" disabled={compare||pending||!!issue||!!paintFault||busy} loading={busy} onClick={()=>void encode()}>生成 PNG 副本</Button>:
        <a href={candidate.url} download={candidate.name} onClick={e=>{if(disabled)e.preventDefault();}}>下载 PNG 副本</a>}
        {candidate&&!compare&&!disabled&&!pending&&!paintFault&&!issue&&onApply&&<Button size="compact" disabled={busy} onClick={()=>void onApply(new File([candidate.blob],candidate.name,{type:"image/png"}))}>添加到商品</Button>}
      <small role="status">{busy?"正在处理本地图片；修改参数会作废旧结果。":compare?"当前查看原图；切回编辑结果后可导出。":pending?"参数尚未应用到预览。":candidate?"副本已生成，可下载到本机。":"仅导出本地副本，不替换图库图片。"}</small>
    </div>
    {(fault||paintFault)&&<p role="alert">{fault||paintFault}</p>}
  </fieldset>;
}
