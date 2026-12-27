import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import {ProductImage} from "../../src/ProductImage";
import {loadPublicThumbnail} from "../../src/productImageCache";
const switchSession=()=> (window as Window & {__switchImageSession:()=>void}).__switchImageSession();
const report=window.fetch.bind(window),root=createRoot(document.querySelector("main")!);
const expect=(ok:unknown,message:string)=>{if(!ok)throw Error(message);};
const wait=async(check:()=>unknown,message:string)=>{for(let i=0;i<200;i++){if(check())return;await new Promise(r=>setTimeout(r,20));}throw Error(message);};
const url=(n:string)=>"https://http2.mlstatic.com/D_NQ_NP_"+n+"-O.jpg";
const a=url("a"),b=url("b"),c=url("c"),d=url("d"),signed=a+"?token=fixture";
const imgs=()=>Array.from(document.querySelectorAll<HTMLImageElement>("main img"));
const ready=()=>imgs().length>0&&imgs().every(i=>i.src.startsWith("data:")&&i.complete&&i.naturalWidth>0);
let generation=0;
const render=(sources:string[],options:{eager?:boolean;offscreen?:boolean;retryable?:boolean;fallback?:string}={})=>flushSync(()=>root.render(
  <section key={generation}>{options.offscreen&&<div style={{height:3000}}/>}{sources.map((source,i)=><ProductImage key={i} alt={"测试"+i} src={source}
    fallbackSrc={options.fallback} eager={options.eager} retryable={options.retryable}/>)}</section>));
const calls:{url:string;init:RequestInit}[]=[];
let sourceBlob:Blob,mode:"success"|"private"|"redirect"|"error"|"delayed"|"oversized"|"oversized-stream"|"ambiguous"|"missing-age"|"missing-date"|"short-lived"="success";
const fixedWall=Date.parse("Sun, 27 Dec 2026 04:00:00 GMT");
let release:(()=>void)|undefined;
const response=(source:string,cacheControl="public, max-age=120")=>{
  const r=new Response(sourceBlob,{headers:{"Content-Type":sourceBlob.type,"Cache-Control":cacheControl,Age:"0",Date:new Date().toUTCString()}});
  Object.defineProperty(r,"url",{value:source});Object.defineProperty(r,"type",{value:"cors"});return r;
};
async function run(){
  const surface=document.createElement("canvas");surface.width=640;surface.height=320;
  const ctx=surface.getContext("2d")!;ctx.fillStyle="#ff0000";ctx.fillRect(0,0,640,320);
  sourceBlob=await new Promise<Blob>(resolve=>surface.toBlob(blob=>resolve(blob!),"image/jpeg"));
  window.fetch=(async (input,init={})=>{
    const source=String(input);calls.push({url:source,init});
    expect(/^https:\/\/http2\.mlstatic\.com\/D_/.test(source),"unexpected network target");
    expect(init.method==="GET"&&init.credentials==="omit"&&init.redirect==="error"&&init.mode==="cors"&&init.cache==="no-store"&&init.referrerPolicy==="no-referrer"&&!init.headers,"unsafe request options");
    if(mode==="error")throw Error("CORS denied (fixture)");
    if(mode==="private")return response(source,"private, max-age=120");
    if(mode==="missing-age"){const r=response(source);r.headers.delete("Age");return r;}
    if(mode==="missing-date"){const r=response(source);r.headers.delete("Date");return r;}
    if(mode==="short-lived"){const r=response(source,"public, max-age=1");r.headers.set("Date",new Date(fixedWall).toUTCString());return r;}
    if(mode==="ambiguous")return response(source,"public, max-age=120, max-age=0");
    if(mode==="oversized"){const r=response(source);r.headers.set("Content-Length","4194305");return r;}
    if(mode==="oversized-stream"){const r=new Response(new Uint8Array(4194305),{headers:{"Content-Type":"image/jpeg","Cache-Control":"public, max-age=120",Age:"0",Date:new Date().toUTCString()}});
      Object.defineProperty(r,"url",{value:source});Object.defineProperty(r,"type",{value:"cors"});return r;}
    if(mode==="redirect"){const r=response(source);Object.defineProperty(r,"redirected",{value:true});return r;}
    if(mode==="delayed")return await new Promise<Response>(resolve=>{release=()=>resolve(response(source));});
    return response(source);
  }) as typeof fetch;
  render([a],{offscreen:true});await new Promise(r=>setTimeout(r,160));expect(calls.length===0,"offscreen image dispatched");
  imgs()[0].scrollIntoView();await wait(ready,"visible thumbnail never loaded");
  expect(calls.length===1&&imgs()[0].naturalWidth===320&&imgs()[0].naturalHeight===160,"actual resize/geometry");
  const resized=document.createElement("canvas");resized.width=320;resized.height=160;
  resized.getContext("2d")!.drawImage(imgs()[0],0,0);
  const pixel=resized.getContext("2d")!.getImageData(100,80,1,1).data;expect(pixel[0]>220&&pixel[1]<30&&pixel[2]<30,"derived image is not original content");
  generation++;render([b,b]);window.scrollTo(0,0);await wait(ready,"duplicate visible thumbnails not ready");
  expect(calls.filter(r=>r.url===b).length===1&&imgs()[0].src===imgs()[1].src,"duplicate native fetch not coalesced");
  generation++;render([b]);await wait(ready,"cached remount not ready");expect(calls.filter(r=>r.url===b).length===1,"cache miss on remount");
  generation++;render([signed]);expect(imgs()[0]?.getAttribute("src")===signed&&calls.length===2,"signed source rewritten or fetched");
  generation++;render([a],{eager:true});expect(imgs()[0]?.getAttribute("src")===a&&calls.length===2,"HD preview used cached thumbnail");
  generation++;render([b]);await wait(ready,"thumbnail before logout not ready");
  flushSync(()=>switchSession());await wait(()=>!imgs().length,"old account retained a rendered picture");
  render([b]);expect(!imgs().length,"old component adopted new session");
  generation++;render([b]);await wait(ready,"new account did not load");expect(calls.filter(r=>r.url===b).length===2,"cache reused across accounts");
  mode="delayed";generation++;render([c]);await wait(()=>release,"delayed cache task not dispatched");
  const previous=calls.at(-1)!;flushSync(()=>switchSession());await wait(()=>!imgs().length,"old pending view remained");
  expect((previous.init.signal as AbortSignal).aborted,"old account fetch not cancelled");
  mode="success";generation++;render([d]);await wait(ready,"new account image unavailable");
  release!();await new Promise(r=>setTimeout(r,50));expect(imgs().length===1&&imgs()[0].src.startsWith("data:"),"old result corrupted new view");
  generation++;render([c]);await wait(ready,"new account source C unavailable");expect(calls.filter(r=>r.url===c).length===2,"late old result populated current cache");
  // Reject private/redirected responses in the real loader before image decoding.
  mode="private";expect(await loadPublicThumbnail(url("private"),new AbortController().signal)===null,"private response cached");
  mode="redirect";expect(await loadPublicThumbnail(url("redirect"),new AbortController().signal)===null,"redirect response cached");
  mode="oversized";expect(await loadPublicThumbnail(url("oversized"),new AbortController().signal)===null,"oversized response cached");
  mode="oversized-stream";expect(await loadPublicThumbnail(url("stream"),new AbortController().signal)===null,"unannounced oversized stream accepted");
  mode="ambiguous";expect(await loadPublicThumbnail(url("ambiguous"),new AbortController().signal)===null,"ambiguous cache policy accepted");
  mode="missing-age";expect(await loadPublicThumbnail(url("hiddenAge"),new AbortController().signal)===null,"CORS-hidden Age treated as zero");
  mode="missing-date";expect(await loadPublicThumbnail(url("hiddenDate"),new AbortController().signal)===null,"CORS-hidden Date treated as fresh");
  const decode=window.createImageBitmap;let mono=100,decodedLate:ImageBitmap|undefined;
  window.createImageBitmap=(async (src:ImageBitmapSource)=>{
    decodedLate=await decode(src);mono+=2000;return decodedLate;
  }) as typeof window.createImageBitmap;
  mode="short-lived";
  try{
    const stale=await loadPublicThumbnail(url("short"),new AbortController().signal,()=>mono,()=>fixedWall);
    expect(stale===null&&decodedLate?.width===0,"late actual decode became a fresh result or leaked its bitmap");
  }finally{window.createImageBitmap=decode;}
  mode="success";
  const jpeg=sourceBlob;ctx.clearRect(0,0,640,320);ctx.fillStyle="#ff0000";ctx.fillRect(0,0,320,320);
  sourceBlob=await new Promise<Blob>(resolve=>surface.toBlob(blob=>resolve(blob!),"image/png"));
  const transparent=await loadPublicThumbnail(url("transparent").replace(".jpg",".png"),new AbortController().signal);
  expect(!!transparent,"transparent PNG not cached");
  const decoded=await createImageBitmap(await (await report(transparent!.data)).blob());
  resized.width=decoded.width;resized.height=decoded.height;resized.getContext("2d")!.drawImage(decoded,0,0);decoded.close();
  expect(resized.width===320&&resized.height===160&&resized.getContext("2d")!.getImageData(250,80,1,1).data[3]===0,"transparent thumbnail loses alpha");
  sourceBlob=jpeg;
  mode="error";generation++;render([url("cors"),url("cors")],{retryable:true});
  await wait(()=>document.body.textContent?.includes("图片加载失败"),"CORS failure did not reach direct source/failure view");
  expect(calls.filter(r=>r.url===url("cors")).length===1,"duplicate CORS probe");
  const failedCalls=calls.length;
  const retry=Array.from(document.querySelectorAll("button")).find(x=>x.textContent==="重试");
  expect(!!retry,"manual retry unavailable");
  flushSync(()=>retry!.click());expect(calls.length===failedCalls,"manual retry reprobed CDN");
  generation++;render([url("cooldown")]);
  await wait(()=>imgs()[0]?.getAttribute("src")===url("cooldown")||document.body.textContent?.includes("图片加载失败"),"direct cooldown fallback unavailable");
  expect(calls.length===failedCalls,"failure storm not suppressed");
  // Session switched after failure must be able to start fresh and cache independently.
  flushSync(()=>switchSession());mode="success";generation++;render([a]);await wait(ready,"new session remained blocked by old cooldown");
  return {pass:true};
}
run().then(r=>report("/fixture-result",{method:"POST",body:JSON.stringify(r)})).catch(e=>report("/fixture-result",{method:"POST",body:JSON.stringify({error:String(e.stack||e)})}));
