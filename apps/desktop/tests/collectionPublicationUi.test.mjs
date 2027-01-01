import assert from "node:assert/strict";
import test from "node:test";
import {spawn} from "node:child_process";
import {once} from "node:events";

import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createServer} from "vite";
const fixture=String.raw`
import React from "react";
import {createRoot} from "react-dom/client";
const report=window.fetch.bind(window,"/handoff-fixture-result");
const done=body=>report({method:"POST",body});
window.addEventListener("error",e=>done(e.message+" "+e.error?.stack));
window.addEventListener("unhandledrejection",e=>done(String(e.reason)));
const calls=[];
window.fetch=async(url,opt={})=>{
 const path=new URL(url,location.href).pathname.replace("/api/v1/","");
 calls.push([opt.method??"GET",path,opt.body]);
 const source={id:"s",title:"采集样品",source_platform:"amazon",source_site:"US",collection_status:"complete",source_url:"",normalized_url:"",first_collected_at:"2026-12-31T01:00:00Z",last_collected_at:"2026-12-31T01:00:00Z",own_product_id:null,images:[],variants:[],collection_warnings:[],bullet_points:[]};
 const product={...source,id:"p",source_product_id:"s",title:"新的独立商品",revision:3,listing_fields:{},notes:"",description:"",source_url:"",source_title:source.title,product_number:1001,updated_at:source.last_collected_at,created_at:source.last_collected_at};
 const second={...source,id:"other",title:"待核实样品"};
 if(path==="collections")return Response.json({items:calls.some(c=>c[1]==="collections/s/approve")?[second]:[source,second]});
 if(path==="collections/other")return Response.json(second);
 if(path==="collections/other/working-draft")return Response.json({draft:null});
 if(path==="collections/other/approve")return Response.json({result:"already_approved",product:{...product,id:"wrong",title:"来源不符"}});
 if(path==="collections/s")return Response.json(source);
 if(path==="collections/s/working-draft")return Response.json({draft:null});
 if(path==="collections/s/approve")return Response.json({result:"created",product});
 if(path==="products")return Response.json({items:[product]});
 if(path==="products/p")return Response.json(product);
 if(path==="products/p/publication")return Response.json({targets:[],records:[],product_revision:3,draft_issues:["请补充样品库存"]});
 return Response.json({error:"unavailable"},{status:503});
};
const wait=async(check,msg)=>{for(let i=0;i<100;i++){if(check())return;await new Promise(r=>setTimeout(r,20))}throw Error(msg)};
const btn=text=>[...document.querySelectorAll("button")].find(b=>b.textContent.trim()===text||b.ariaLabel===text);
const click=async label=>{await wait(()=>btn(label)&&!btn(label).disabled,label);btn(label).click()};
(async()=>{
 const {default:App}=await import("/src/App.tsx");
 createRoot(document.body.appendChild(document.createElement("main"))).render(React.createElement(App));
 await click("工作台");
 await wait(()=>document.querySelector('[aria-label="选择 采集样品"]'),"checkbox");
 document.querySelector('[aria-label="选择 采集样品"]').click();
 const remaining=()=>document.querySelector('[aria-label="选择 待核实样品"]');
 remaining().click();
 await click("通过并移入产品箱");
 await wait(()=>document.body.innerText.includes("1 件未确认")&&remaining()?.checked,"unconfirmed source not retained");
 if(btn("编辑并准备刊登 · 来源不符"))throw Error("mismatched source exposed");
 await click("编辑并准备刊登 · 新的独立商品");
 await click("准备刊登");
 await wait(()=>document.body.innerText.includes("请补充样品库存"),"missing issue");
 const writes=calls.filter(([method,path])=>method==="POST"&&path.endsWith("/approve"));
 if(writes.map(c=>c[1]).join()!=="collections/s/approve,collections/other/approve"||
   writes.some(c=>JSON.parse(c[2]).expected_revision!==0))throw Error("unexpected approval or revision");
 const reads=calls.filter(([method,path])=>method==="GET"&&path.startsWith("products/"));
 if(!reads.some(c=>c[1]==="products/p")||!reads.some(c=>c[1]==="products/p/publication")||
   calls.some(([method,path])=>path.startsWith("products/wrong")||(method!=="GET"&&path.includes("publication"))))
   throw Error("wrong product or implicit publication");
 await done("pass");
})().catch(e=>done(String(e)+" "+document.body.innerText.slice(-1200)+" "+JSON.stringify(calls)));
`;

test("collection transfer opens only the confirmed product in the editor for publication", {timeout:45000},async()=>{
 const profile=await mkdtemp(join(tmpdir(),"una-handoff-reload-"));
 let finish;const outcome=new Promise(resolve=>{finish=resolve;});
 const server=await createServer({configFile:false,optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime","@yusufceng1z/ding-react"]},server:{host:"127.0.0.1",port:0},plugins:[{
   name:"handoff-reload-fixture",enforce:"pre",
   resolveId(id){if(id==="/handoff-fixture.js")return "\0handoff-fixture";if(id==="./auth")return "\0handoff-auth";},
   load(id){if(id==="\0handoff-fixture")return fixture;if(id==="\0handoff-auth")return 'const signal=new AbortController().signal;export const authLifetime=()=>signal;export const getAccessToken=async()=> "fixture";export const rejectSession=()=>{};export const restoreSession=async()=>({user:{id:"owner",email:"owner@example.invalid"}});export const signIn=rejectSession,signOut=rejectSession,changeAccountPassword=rejectSession,sendPasswordVerificationNonce=rejectSession;';},
   configureServer(server){server.middlewares.use(async(req,res,next)=>{
     if(req.url==="/handoff-fixture-result"&&req.method==="POST"){
       let body="";for await(const chunk of req)body=(body+chunk).slice(0,3000);
       res.end("ok");finish(body);return;
     }
     if(req.url!=="/handoff-test")return next();
     res.setHeader("Content-Type","text/html; charset=utf-8");
     res.end(await server.transformIndexHtml(req.url,'<html><body><script type="module" src="/handoff-fixture.js"></script></body></html>'));
   });}
 }]});
 let child,ended,timer;
 try{
   await server.listen();
   const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
   child=spawn(chrome,["--headless","--window-size=1440,900","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1","--no-sandbox","--disable-background-networking","--user-data-dir="+profile,"http://127.0.0.1:"+server.httpServer.address().port+"/handoff-test"],{stdio:"ignore",windowsHide:true});
   ended=once(child,"exit");
   const result=await Promise.race([outcome,ended.then(()=>{throw Error("browser exited before handoff proof")}),
     new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error("timed out waiting for handoff")),30000);})]);
   assert.equal(result,"pass");
 }finally{
   clearTimeout(timer);
   if(child&&child.exitCode===null&&child.signalCode===null){child.kill();await ended?.catch(()=>{});}
   await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:100});
 }
});
