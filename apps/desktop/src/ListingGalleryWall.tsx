import LocalBackgroundEditor from "./LocalBackgroundEditor";
import LocalImageEditor from "./LocalImageEditor";
import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import type { CollectionImage } from "./collections";
import { applyGalleryLink, galleryLinkError, moveGalleryImage, removeDuplicateGalleryLinks, removeGalleryImage, galleryTileKeys, galleryEdgeSpeed } from "./editorUx";
import { Button, Field, Input } from "./ui";
import { Dialog, IconButton } from "./uiInteractions";

const HOLD_MS=280, PREVIEW_MS=1000;
type Gesture={pointer:number;from:number;target:number|null;x:number;y:number;held:boolean;
  snapshot:CollectionImage[];anchor:HTMLButtonElement;timer:number|null;frame:number|null;lastFrame:number|null;clientX:number;clientY:number;remainder:number;direction:number;stopTracking:(()=>void)|null};
type Modal={kind:"add"|"preview"|"edit";index:number|null;snapshot:CollectionImage[]};
type Hover={url:string;index:number;anchor:HTMLButtonElement;x:number;y:number;size:number};
type ManagedGallery={keys:string[];renderPicture:(index:number,label:string,size:200|600|"original")=>ReactNode;onReorder:(from:number,to:number)=>void;onRemove:(index:number)=>void;renderActions?:(index:number)=>ReactNode};

// Scroll only the nearest real vertical scrolling ancestor (or document).
// Intersect its usable client area with clipping ancestors and the viewport.
function scrollArea(wall:HTMLElement){
  const root=document.scrollingElement;
  if(!(root instanceof HTMLElement))return null;
  let node=wall.parentElement,scroller:HTMLElement=root;
  for(;node&&node!==root;node=node.parentElement){
    const style=getComputedStyle(node);
    if(/^(auto|scroll|overlay)$/.test(style.overflowY)&&node.scrollHeight>node.clientHeight+1){scroller=node;break;}
  }
  const rect=scroller.getBoundingClientRect();
  let top=scroller===root?0:Math.max(0,rect.top+scroller.clientTop);
  let bottom=scroller===root?window.innerHeight:Math.min(window.innerHeight,rect.top+scroller.clientTop+scroller.clientHeight);
  let left=scroller===root?0:Math.max(0,rect.left+scroller.clientLeft);
  let right=scroller===root?window.innerWidth:Math.min(window.innerWidth,rect.left+scroller.clientLeft+scroller.clientWidth);
  for(node=scroller.parentElement;node&&node!==root;node=node.parentElement){
    const style=getComputedStyle(node),box=node.getBoundingClientRect();
    if(style.overflowY!=="visible"){top=Math.max(top,box.top+node.clientTop);bottom=Math.min(bottom,box.top+node.clientTop+node.clientHeight);}
    if(style.overflowX!=="visible"){left=Math.max(left,box.left+node.clientLeft);right=Math.min(right,box.left+node.clientLeft+node.clientWidth);}
  }
  return {scroller,top,bottom,left,right};
}

function GalleryPicture({url,label,large=false}:{url:string;label:string;large?:boolean}) {
  const [failed,setFailed]=useState(false);
  return !failed&&/^https:\/\//i.test(url)?<img src={url} alt={label} draggable={false}
    loading={large?"eager":"lazy"} referrerPolicy="no-referrer" onError={()=>setFailed(true)}/>:
    <span className="image-fallback">{failed?"图片加载失败":"待填图片"}</span>;
}

export default function ListingGalleryWall({images,onChange,disabled,active,extraAction,extraPanel,managed,onApply,scope,onEditorOpenChange}:{
  images:CollectionImage[];onChange:(next:CollectionImage[])=>void;disabled:boolean;active:boolean;
  onApply?:(file:File)=>boolean|Promise<boolean>;scope?:string;onEditorOpenChange?:(open:boolean)=>void;extraAction?:ReactNode;extraPanel?:ReactNode;managed?:ManagedGallery;
}) {
  const wall=useRef<HTMLDivElement>(null);
  const gesture=useRef<Gesture|null>(null);
  const suppressClick=useRef(false);
  const hoverTimer=useRef<number|null>(null);
  const [drag,setDrag]=useState<{from:number;target:number|null}|null>(null);
  const [hover,setHover]=useState<Hover|null>(null);
  const [modal,setModal]=useState<Modal|null>(null);
  const [open,setOpen]=useState(false);
  const [link,setLink]=useState("");
  const [message,setMessage]=useState("");
  const [position,setPosition]=useState(0);
  const inputRef=useRef<HTMLInputElement>(null);
  const positionRef=useRef<HTMLSelectElement>(null);
  const [announcement,setAnnouncement]=useState("");
  const previousScope=useRef(scope);
  const keys=managed?.keys??galleryTileKeys(images);
  const duplicates=managed?0:images.length-removeDuplicateGalleryLinks(images).length;

  function stopHover(){
    if(hoverTimer.current!==null)window.clearTimeout(hoverTimer.current);
    hoverTimer.current=null;setHover(null);
  }
  function disposeGesture(){
    const current=gesture.current;gesture.current=null;
    current?.stopTracking?.();
    if(current)current.stopTracking=null;
    if(current?.timer!=null)window.clearTimeout(current.timer);
    if(current?.frame!=null)window.cancelAnimationFrame(current.frame);
    if(current){
      try{if(current.anchor.hasPointerCapture(current.pointer))current.anchor.releasePointerCapture(current.pointer);}catch{/* already released */}
    }
  }
  function clearGesture(){disposeGesture();setDrag(null);}
  function targetAt(x:number,y:number):number|null{
    const tile=document.elementFromPoint(x,y)?.closest<HTMLElement>("[data-gallery-index]");
    if(!tile||!wall.current?.contains(tile))return null;
    const n=Number(tile.dataset.galleryIndex);
    return Number.isInteger(n)&&n>=0&&n<images.length?n:null;
  }
  function updateTarget(g:Gesture){
    const target=targetAt(g.clientX,g.clientY);
    if(target!==g.target){g.target=target;setDrag({from:g.from,target});}
  }
  function scrollFrame(g:Gesture,now:number){
    g.frame=null;
    if(gesture.current!==g||!g.held)return;
    if(!wall.current?.getClientRects().length||!g.anchor.isConnected||!g.anchor.getClientRects().length){
      suppressClick.current=true;clearGesture();return;
    }
    const area=scrollArea(wall.current);
    const dt=g.lastFrame===null?0:Math.max(0,Math.min(50,now-g.lastFrame));g.lastFrame=now;
    const speed=area&&g.clientX>=area.left&&g.clientX<=area.right?galleryEdgeSpeed(g.clientY,area.top,area.bottom):0;
    if(Math.sign(speed)!==g.direction){g.direction=Math.sign(speed);g.remainder=0;}
    if(area&&speed&&dt){
      g.remainder+=speed*dt/1000;
      const step=Math.trunc(g.remainder);g.remainder-=step;
      if(step)area.scroller.scrollTop+=step;
    }
    // Geometry may have changed with the scroll even without a pointermove.
    updateTarget(g);
    if(gesture.current===g)g.frame=window.requestAnimationFrame(time=>scrollFrame(g,time));
  }
  function reorder(from:number,to:number){
    const next=moveGalleryImage(images,from,to);
    if(next===images)return;
    if(managed){managed.onReorder(from,to);return;}
    onChange(next);
    setAnnouncement("图片已移至第 "+(to+1)+" 张"+(to===0?"，主图":""));
  }
  useLayoutEffect(()=>{
    if(gesture.current)suppressClick.current=true;
    clearGesture();stopHover();
    if(!active)setOpen(false);
  },[images,disabled,active]);
  // Reset gallery preview/reorder state on target changes without destroying an open local editor.
  useLayoutEffect(()=>{if(previousScope.current===scope)return;previousScope.current=scope;clearGesture();stopHover();setOpen(false);setMessage("");setAnnouncement("");},[scope]);
  useEffect(()=>()=>{disposeGesture();
    if(hoverTimer.current!==null)window.clearTimeout(hoverTimer.current);},[]);
  useLayoutEffect(()=>{
    if(open&&modal?.kind==="edit")inputRef.current?.focus();
  },[open,modal?.kind]);
  useEffect(()=>{
    if(!hover)return;
    const stop=()=>stopHover();
    const key=(e:KeyboardEvent)=>{if(e.key==="Escape")stop();};
    window.addEventListener("scroll",stop,true);window.addEventListener("resize",stop);
    window.addEventListener("keydown",key);window.addEventListener("blur",stop);
    const observer=typeof ResizeObserver==="function"?new ResizeObserver(()=>{
      if(!hover.anchor.isConnected||!hover.anchor.getClientRects().length)stop();
    }):null;
    observer?.observe(hover.anchor);
    return ()=>{observer?.disconnect();window.removeEventListener("scroll",stop,true);window.removeEventListener("resize",stop);
      window.removeEventListener("keydown",key);window.removeEventListener("blur",stop);};
  },[hover]);
  useEffect(()=>{
    if(!active)return;
    const cancel=()=>{if(gesture.current)suppressClick.current=true;clearGesture();stopHover();};
    const key=(e:KeyboardEvent)=>{if(e.key==="Escape"&&gesture.current){e.preventDefault();cancel();}};
    const scroll=()=>stopHover();
    window.addEventListener("blur",cancel);window.addEventListener("keydown",key);
    window.addEventListener("scroll",scroll,true);window.addEventListener("resize",cancel);
    return ()=>{window.removeEventListener("blur",cancel);window.removeEventListener("keydown",key);
      window.removeEventListener("scroll",scroll,true);window.removeEventListener("resize",cancel);};
  },[active]);

  function scheduleHover(event:PointerEvent<HTMLButtonElement>,url:string,index:number){
    if(event.pointerType!=="mouse"||gesture.current||open||!active||(!managed&&!/^https:\/\//i.test(url)))return;
    stopHover();const anchor=event.currentTarget;
    const px=event.clientX,py=event.clientY;
    hoverTimer.current=window.setTimeout(()=>{
      hoverTimer.current=null;
      if(!anchor.isConnected||!anchor.getClientRects().length||gesture.current||
        !anchor.contains(document.elementFromPoint(px,py)))return;
      const rect=anchor.getBoundingClientRect();
      const size=Math.min(360,window.innerWidth-24,window.innerHeight-24);
      if(size<100)return;
      const x=Math.max(12,Math.min(window.innerWidth-size-12,rect.right+8+size<=window.innerWidth?rect.right+8:rect.left-size-8));
      const y=Math.max(12,Math.min(window.innerHeight-size-12,rect.top));
      setHover({url,index,anchor,x,y,size});
    },PREVIEW_MS);
  }
  function down(event:PointerEvent<HTMLButtonElement>,index:number){
    if(!event.isPrimary||event.button!==0)return;
    suppressClick.current=false;stopHover();
    // Touch keeps native vertical pan/pinch; use the position dialog to reorder.
    if(event.pointerType==="touch"||disabled||!active||images.length<2||gesture.current)return;
    setAnnouncement("");
    const anchor=event.currentTarget;
    const g:Gesture={pointer:event.pointerId,from:index,target:index,x:event.clientX,y:event.clientY,held:false,snapshot:images,anchor,timer:null,frame:null,lastFrame:null,clientX:event.clientX,clientY:event.clientY,remainder:0,direction:0,stopTracking:null};
    try{anchor.setPointerCapture(event.pointerId);}catch{return;}
    gesture.current=g;
    // Pointer capture is best-effort: Chromium may release it while a held
    // mouse/pen pointer remains active. Track the active pointer at window
    // capture phase so scrolling/reordering can continue outside the source tile.
    const onMove=(nativeEvent:globalThis.PointerEvent)=>move(nativeEvent);
    const onUp=(nativeEvent:globalThis.PointerEvent)=>up(nativeEvent);
    const onCancel=(nativeEvent:globalThis.PointerEvent)=>cancelPointer(nativeEvent);
    window.addEventListener("pointermove",onMove,true);
    window.addEventListener("pointerup",onUp,true);
    window.addEventListener("pointercancel",onCancel,true);
    g.stopTracking=()=>{
      window.removeEventListener("pointermove",onMove,true);
      window.removeEventListener("pointerup",onUp,true);
      window.removeEventListener("pointercancel",onCancel,true);
    };
    g.timer=window.setTimeout(()=>{
      if(gesture.current!==g)return;
      g.timer=null;
      if(!anchor.getClientRects().length){clearGesture();return;}
      g.held=true;suppressClick.current=true;setDrag({from:index,target:index});
    },HOLD_MS);
  }
  function move(event:globalThis.PointerEvent){
    const g=gesture.current;if(!g||g.pointer!==event.pointerId)return;
    if(!g.held){
      if(Math.hypot(event.clientX-g.x,event.clientY-g.y)>8){suppressClick.current=true;clearGesture();}
      return;
    }
    event.preventDefault();
    g.clientX=event.clientX;g.clientY=event.clientY;updateTarget(g);
    // A stationary long press does not scroll; begin only after movement.
    if(g.frame===null&&Math.hypot(g.clientX-g.x,g.clientY-g.y)>2)
      g.frame=window.requestAnimationFrame(time=>scrollFrame(g,time));
  }
  function up(event:globalThis.PointerEvent){
    const g=gesture.current;if(!g||g.pointer!==event.pointerId)return;
    if(g.held){
      suppressClick.current=true;
      // Resolve actual release coordinates, not a stale hover target.
      const target=targetAt(event.clientX,event.clientY);
      if(!disabled&&active&&g.snapshot===images&&g.anchor.getClientRects().length>0&&target!==null&&Number.isInteger(target)&&target!==g.from){
        reorder(g.from,target);
      }
    }
    clearGesture();
  }
  function cancelPointer(event:globalThis.PointerEvent){
    if(gesture.current?.pointer===event.pointerId){suppressClick.current=true;clearGesture();}
  }
  function lostPointerCapture(event:PointerEvent<HTMLButtonElement>){
    const current=gesture.current;
    // Losing capture is not the same as pointer cancellation. If the physical
    // pointer is still down and the source remains mounted, window-level
    // tracking safely continues the gesture until pointerup/cancel/blur.
    if(current?.pointer===event.pointerId&&(!current.anchor.isConnected||event.buttons===0)){
      suppressClick.current=true;clearGesture();
    }
  }
  function show(kind:Modal["kind"],index:number|null){
    stopHover();clearGesture();setMessage("");setAnnouncement("");setPosition(index??0);setLink(index===null?"":images[index]?.url??"");
    setModal({kind,index,snapshot:images});setOpen(true);
  }
  const validModal=modal?.snapshot===images;
  const error=modal&&modal.kind!=="preview"?(!validModal?"图片已变化，请关闭后重试":galleryLinkError(images,link,modal.index)):"";
  function commitLink(){
    if(managed||!modal||disabled||!active||!validModal||error||modal.kind==="preview")return;
    const next=applyGalleryLink(images,link,modal.index);
    if(next!==images)onChange(next);
    setOpen(false);
  }
  function commitPosition(){
    if(!modal||modal.index===null||disabled||!active||!validModal)return;
    reorder(modal.index,position);
    setOpen(false);
  }
  return <>
    <div className="listing-gallery-toolbar">
      <strong>{images.length} 张图片</strong>
      {extraAction}
      {active&&<LocalImageEditor onApply={onApply} onOpenChange={onEditorOpenChange}/>}
      {active&&managed&&<LocalBackgroundEditor onApply={onApply} onOpenChange={onEditorOpenChange}/>}
      {duplicates>0&&<Button variant="secondary" size="compact" disabled={disabled} onClick={()=>onChange(removeDuplicateGalleryLinks(images))}>清理重复链接（{duplicates}）</Button>}
      {!managed&&<Button size="compact" disabled={disabled||images.length>=60} onClick={()=>show("add",null)}>+ 链接上传</Button>}
    </div>
    {extraPanel}
    <div ref={wall} className="listing-gallery-wall">
      {images.map((im,i)=><article className="listing-gallery-tile" key={keys[i]} data-gallery-index={i}
        data-drag-source={drag?.from===i||undefined} data-drop-target={drag?.target===i&&drag.from!==i||undefined}>
        <button type="button" className="listing-gallery-thumb"
          aria-label={"预览第 "+(i+1)+" 张商品图片"+(i===0?"（主图）":"")}
          onPointerEnter={e=>scheduleHover(e,im.url,i)} onPointerLeave={stopHover}
          onPointerDown={e=>down(e,i)} onLostPointerCapture={lostPointerCapture}
          onClick={e=>{if(e.detail!==0&&suppressClick.current){suppressClick.current=false;return;}show("preview",i);}}>
          {managed?managed.renderPicture(i,"商品图片 "+(i+1),200):<GalleryPicture key={im.url} url={im.url} label={"商品图片 "+(i+1)}/>}
        </button>
        <IconButton className="listing-gallery-delete" icon="close" label={"删除第 "+(i+1)+" 张图片"}
          size="compact" disabled={disabled} onClick={()=>{stopHover();if(managed)managed.onRemove(i);else onChange(removeGalleryImage(images,i));}}/>
        {managed?.renderActions?.(i)}
      </article>)}
    </div>
    <span className="una-visually-hidden" role="status" aria-live="polite" aria-atomic="true">{announcement}</span>
    {images.length===0&&<p className="listing-fields-note">暂无图片</p>}
    {message&&!open&&<p role="alert" className="listing-fields-note">{message}</p>}
    {hover&&active&&!drag&&!open&&createPortal(<div className="listing-gallery-hover" aria-hidden="true"
      style={{left:hover.x,top:hover.y,width:hover.size,height:hover.size}}>
      {managed?managed.renderPicture(hover.index,"",600):<GalleryPicture key={hover.url} url={hover.url} label="" large/>}
    </div>,document.body)}
    <Dialog open={open} title={modal?.kind==="add"?"链接上传":modal?.kind==="edit"?"修改图片链接":"图片预览"}
      onRequestClose={()=>setOpen(false)} initialFocusRef={modal?.kind==="add"?inputRef:modal?.kind==="preview"&&!disabled&&validModal?positionRef:undefined}
      onUnavailable={()=>{setOpen(false);setMessage("当前无法打开图片弹窗");}}
      onCloseFailure={()=>{setOpen(true);setMessage("弹窗未关闭，请重试");}}>
      {message&&open&&<p role="alert" className="listing-fields-note">{message}</p>}
      {modal&&modal.kind==="preview"&&modal.index!==null&&<div className="listing-gallery-dialog">
        <div className="listing-gallery-dialog-image">{managed?validModal&&managed.renderPicture(modal.index,"商品图片大图","original"):<GalleryPicture key={modal.snapshot[modal.index]?.url}
          url={modal.snapshot[modal.index]?.url??""} label="商品图片大图" large/>}</div>
        {!disabled&&validModal&&<div className="listing-gallery-dialog-actions">
          <Field label="展示位置">{binding=><select {...binding} ref={positionRef} value={position} onChange={e=>setPosition(Number(e.target.value))}>
            {images.map((_,i)=><option key={i} value={i}>{i+1}{i===0?"（主图）":""}</option>)}
          </select>}</Field>
          <Button size="compact" disabled={position===modal.index} onClick={commitPosition}>应用顺序</Button>
          {!managed&&<Button variant="secondary" size="compact" onClick={()=>setModal({...modal,kind:"edit"})}>修改链接</Button>}
        </div>}
        {!validModal&&<p role="status">图片已变化，请关闭后重新选择。</p>}
      </div>}
      {!managed&&modal&&modal.kind!=="preview"&&<div className="listing-gallery-link-form">
        <Field label="图片 HTTPS URL" error={link?error:undefined}>{binding=><Input {...binding} ref={inputRef}
          value={link} disabled={disabled||!validModal} maxLength={2000} placeholder="https://..." onChange={e=>setLink(e.target.value)}/>}</Field>
        <div className="listing-gallery-dialog-actions">
          <Button variant="secondary" onClick={()=>setOpen(false)}>取消</Button>
          <Button disabled={disabled||!active||!!error} onClick={commitLink}>{modal.kind==="add"?"添加链接":"确认修改"}</Button>
        </div>
      </div>}
    </Dialog>
  </>;
}
