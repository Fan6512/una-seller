import { imageProcessing } from "../../src/localImageProcessing";
import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import ListingGalleryWall from "../../src/ListingGalleryWall";
import {decodeLocal,exportPng,original} from "../../src/localImageEdit";
import "../../src/styles.css";

const report=window.fetch.bind(window);
const assert=(ok:unknown,m:string)=>{if(!ok)throw Error(m);};
const wait=async(f:()=>unknown,m:string)=>{for(let i=0;i<250;i++){if(f())return;await new Promise(r=>setTimeout(r,20));}throw Error(m);};
const root=createRoot(document.querySelector("main")!);
const button=(label:string)=>Array.from(document.querySelectorAll<HTMLButtonElement>("button")).find(b=>b.textContent===label&&b.getClientRects().length)!;
const click=(s:string)=>{const b=button(s);assert(b&&!b.disabled,"button unavailable: "+s);flushSync(()=>b.click());};
const input=()=>document.querySelector<HTMLInputElement>('dialog[open] input[type=file]')!;
const choose=(f:File)=>{const d=new DataTransfer();d.items.add(f);input().files=d.files;flushSync(()=>input().dispatchEvent(new Event("change",{bubbles:true})));};
const getField=(name:string)=>{const l=[...document.querySelectorAll("dialog[open] label")].find(n=>n.textContent?.startsWith(name));assert(l,"missing "+name);return document.getElementById(l!.htmlFor) as HTMLInputElement|HTMLSelectElement;};
function field(n:string,v:string){const el=getField(n);flushSync(()=>{
  const proto=el instanceof HTMLInputElement?HTMLInputElement.prototype:HTMLSelectElement.prototype;
  Object.getOwnPropertyDescriptor(proto,"value")!.set!.call(el,v);
  el.dispatchEvent(new Event(el instanceof HTMLInputElement?"input":"change",{bubbles:true}));
});}
const preview=()=>document.querySelector<HTMLCanvasElement>("dialog[open] canvas")!;
const rgba=(c:HTMLCanvasElement,x:number,y:number)=>[...c.getContext("2d")!.getImageData(x,y,1,1).data].join(",");
const blob=(c:HTMLCanvasElement,t="image/png")=>new Promise<Blob>(r=>c.toBlob(b=>r(b!),t));
async function run(){
  let applied:File|undefined;let writes=0;
  // Module imports are complete. A product read, upload or implicit network path is not allowed.
  window.fetch=(async()=>{writes++;throw Error("unexpected network");}) as typeof fetch;
  flushSync(()=>root.render(<ListingGalleryWall onApply={file=>{applied=file;return false;}} images={[]} onChange={()=>writes++} active disabled={false}/>));
  const launcher=button("本地图片编辑");launcher.focus();click("本地图片编辑");
  choose(new File(["<svg/>"],"fake.png",{type:"image/png"}));
  await wait(()=>document.querySelector("dialog[open] [role=alert]"),"invalid source was not rejected");
  const src=document.createElement("canvas");src.width=3;src.height=2;
  const ctx=src.getContext("2d")!;ctx.fillStyle="#f00";ctx.fillRect(1,0,1,1);ctx.fillStyle="#0f0";ctx.fillRect(2,0,1,1);
  const file=new File([await blob(src)],"original.png",{type:"image/png"}), immutable=new Uint8Array(await file.arrayBuffer());
  const jpeg=await blob(src,"image/jpeg");
  const jpg=await decodeLocal(new File([jpeg],"photo.jpg"));assert(jpg.width===3&&jpg.height===2,"JPEG geometry");jpg.close();
  let rejected=false;
  try{await decodeLocal(new File([jpeg,jpeg],"joined.jpg"));}catch{rejected=true;}
  assert(rejected&&!imageProcessing(),"concatenated JPEG must not reach decoder or retain lock");
  choose(file);await wait(()=>preview(),"image not mounted");
  assert(rgba(preview(),0,0)==="0,0,0,0","transparent source");
  field("裁剪宽","5000");assert(button("生成 PNG 副本").disabled&&button("应用到预览").disabled,"invalid crop/export");
  field("裁剪宽","2");field("裁剪高","1");field("左起点","1");field("输出宽","2");field("输出高","1");field("顺时针旋转","90");
  click("应用到预览");assert(preview().width===1&&preview().height===2&&rgba(preview(),0,0)==="255,0,0,255"&&rgba(preview(),0,1)==="0,255,0,255","crop/rotation wrong");
  click("撤销");assert(preview().width===3,"undo");click("重做");assert(preview().width===1,"redo");
  click("查看原图");assert(button("生成 PNG 副本").disabled,"original view must not silently export an edit");assert(preview().width===3&&rgba(preview(),0,0)==="0,0,0,0","source no longer original");click("查看原图");
  const tools=button("撤销");tools.focus();flushSync(()=>tools.dispatchEvent(new KeyboardEvent("keydown",{bubbles:true,key:"m"})));assert(preview().width===3,"hold original");
  flushSync(()=>window.dispatchEvent(new KeyboardEvent("keyup",{key:"m"})));assert(preview().width===1,"release original");
  click("恢复原图");field("输出宽","5");field("输出高","2");field("输出背景","white");click("应用到预览");
  assert(preview().width===5&&rgba(preview(),0,0)==="255,255,255,255"&&rgba(preview(),1,0)==="255,255,255,255","white padding or compositing");
  field("输出背景","transparent");click("应用到预览");
  click("生成 PNG 副本");await wait(()=>document.querySelector("a[download]"),"candidate not generated");
  const a=document.querySelector<HTMLAnchorElement>("a[download]")!;
  const png=await (await report(a.href)).blob(), decoded=await createImageBitmap(png), check=document.createElement("canvas");
  check.width=decoded.width;check.height=decoded.height;check.getContext("2d")!.drawImage(decoded,0,0);decoded.close();
  assert(check.width===5&&check.height===2&&rgba(check,0,0)==="0,0,0,0"&&rgba(check,2,0)==="255,0,0,255","roundtrip dimensions/alpha/color");
  click("添加到商品");
  assert(applied?.type==="image/png"&&applied.size===png.size&&applied.name===a.download,"wrong gallery file");
  assert(document.querySelector("dialog[open]"),"cancel discarded edit");
  // The callback may resolve synchronously, but its awaited confirmation still
  // owns the edit lock until settlement. Never mutate on the same event stack.
  await wait(()=>!getField("输出宽").matches(":disabled")&&!button("关闭").disabled,"rejected gallery attachment did not release edit lock");
  assert(document.querySelector("a[download]")===a,"cancel replaced or discarded local candidate");
  a.click();const name=a.download;assert(/^una-edited-\d+\.png$/.test(name),"name");
  field("输出宽","6");assert(!document.querySelector("a[download]"),"stale export retained");
  const d=document.querySelector("dialog[open]")!;
  flushSync(()=>d.dispatchEvent(new Event("cancel",{cancelable:true})));assert(button("继续编辑"),"keyboard cancel must protect dirty edits");
  click("继续编辑");click("关闭");click("放弃并关闭");assert(!document.querySelector("dialog[open]")&&document.activeElement===launcher,"cancel/focus restore");
  // Delayed native decode, then close/reopen. Resource ownership survives UI epochs.
  const nativeDecode=window.createImageBitmap;
  let decodeCalls=0,releaseDecode:(()=>void)|undefined,oldBitmap:ImageBitmap|undefined;
  window.createImageBitmap=(async (src:ImageBitmapSource)=>{
    decodeCalls++;oldBitmap=await nativeDecode(src);
    return new Promise<ImageBitmap>(resolve=>{releaseDecode=()=>resolve(oldBitmap!);});
  }) as typeof window.createImageBitmap;
  click("本地图片编辑");choose(file);
  await wait(()=>releaseDecode,"deferred decoder never started");
  click("关闭");click("本地图片编辑");
  assert(input().disabled&&imageProcessing(),"reopened dialog admitted an in-flight decode");
  choose(file);
  let locked=false;try{await decodeLocal(file);}catch{locked=true;}
  assert(locked&&decodeCalls===1,"decode single-flight violated");
  releaseDecode!();await wait(()=>!input().disabled&&oldBitmap!.width===0,"stale decoded bitmap was retained or lock not released");
  assert(!preview(),"stale decoder populated new session");
  window.createImageBitmap=nativeDecode;
  choose(file);await wait(()=>preview(),"fresh image could not load after stale decode");
  const nativeEncode=HTMLCanvasElement.prototype.toBlob;
  let encodeCalls=0, releaseEncode:(()=>void)|undefined;
  HTMLCanvasElement.prototype.toBlob=function(callback,type,quality) {
    encodeCalls++;nativeEncode.call(this,b=>{releaseEncode=()=>{releaseEncode=undefined;callback(b);};},type,quality);
  };
  click("生成 PNG 副本");await wait(()=>releaseEncode,"deferred encoder never started");
  field("输出宽","4");click("应用到预览");
  assert(button("生成 PNG 副本").disabled&&imageProcessing(),"changed params unlocked encoder early");
  locked=false;try{await exportPng(oldBitmap!,original({width:3,height:2}));}catch(e){locked=String(e).includes("尚未结束");}
  assert(locked&&encodeCalls===1,"encode single-flight violated");
  releaseEncode!();await wait(()=>!button("生成 PNG 副本").disabled,"encode lock not released after invalidation");
  assert(!document.querySelector("a[download]"),"old encoded result survived parameter change");
  click("生成 PNG 副本");await wait(()=>releaseEncode,"second encoder did not start");
  click("关闭");click("放弃并关闭");click("本地图片编辑");
  assert(input().disabled&&imageProcessing(),"reopened dialog admitted encoding overlap");
  choose(file);assert(encodeCalls===2,"reopened UI started unexpected encoder");
  releaseEncode!();await wait(()=>!input().disabled,"encode lock not released after close");
  assert(!preview()&&!document.querySelector("a[download]"),"stale encoded result populated new session");
  choose(file);await wait(()=>preview(),"decode locked after encode complete");
  HTMLCanvasElement.prototype.toBlob=function(callback){callback(null);};
  click("生成 PNG 副本");
  await wait(()=>!button("生成 PNG 副本").disabled&&document.querySelector("dialog[open] [role=alert]"),"failed encoding retained the slot");
  assert(!imageProcessing()&&!document.querySelector("a[download]"),"failed encoder exposed output");
  HTMLCanvasElement.prototype.toBlob=nativeEncode;
  click("生成 PNG 副本");await wait(()=>document.querySelector("a[download]"),"fresh encoding unavailable");
  click("关闭");
  const after=new Uint8Array(await file.arrayBuffer());assert(immutable.every((v,i)=>v===after[i])&&immutable.length===after.length,"source mutated");
  assert(writes===0,"network or gallery mutation");
  return {name,bytes:png.size};
}
run().then(result=>report("/fixture-result",{method:"POST",body:JSON.stringify(result)})).catch(e=>report("/fixture-result",{method:"POST",body:JSON.stringify({error:String(e.stack||e)})}));
