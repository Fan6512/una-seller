import assert from "node:assert/strict";
import test from "node:test";
import {execFile} from "node:child_process";
import {promisify} from "node:util";
import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createServer} from "vite";
const fixture=String.raw`
import React from "react";
import {flushSync} from "react-dom";
import {createRoot} from "react-dom/client";
import {ProductPublication} from "/src/OwnProductsPage.tsx";
const assert=(ok,msg)=>{if(!ok)throw Error(msg)};
const wait=async(check,msg)=>{for(let i=0;i<100;i++){if(check())return;await new Promise(r=>setTimeout(r,10))}throw Error(msg)};
const button=text=>[...document.querySelectorAll("button")].find(b=>b.textContent===text);
const records=[{request_id:"older-br",store_id:"one",store_name:"Shop",site_id:"MLB",logistic_type:"remote",state:"confirmed_not_created",scope_current:true,submitted_at:"2026-11-21T00:00:00Z",platform_http_status:400,platform_error_code:"body.required_fields"}];
let posts=0,reads=0,pending=false;
window.confirm=()=>true;
window.fetch=async(url,opt={})=>{
 if(!String(url).endsWith("/api/v1/products/p/publication"))throw Error("unexpected request "+url);
 if(opt.method==="POST"){posts++;const body=JSON.parse(opt.body);assert(body.site_id==="MLM"&&!body.verify,"unexpected create");return Response.json({error:"result unknown"},{status:503})}
 reads++;
 const target={store_id:"one",store_name:"Shop",site_id:"MLM",...(pending?{state:"pending_verify"}:{listing_type_id:"gold_pro"})};
 return Response.json({targets:[target],records:pending?[...records,{request_id:"unknown-mx",store_id:"one",store_name:"Shop",site_id:"MLM",logistic_type:"remote",state:"pending_verify",scope_current:true,submitted_at:"2026-11-22T00:00:00Z"}]:records});
};
const root=createRoot(document.querySelector("main")),product={id:"p",revision:1,listing_fields:{}};
(async()=>{
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"first",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>button("确认刊登")&&!button("确认刊登").disabled,"new create target missing");
 assert(document.body.textContent.includes("确认未创建")&&document.body.textContent.includes("MLB"),"older target history not shown");
 flushSync(()=>button("确认刊登").click());
 await wait(()=>reads>=2&&button("确认刊登")?.disabled,"lost outcome not held");
 assert(posts===1&&document.body.textContent.includes("待核实"),"historical rejection unlocked sibling");
 pending=true;
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"reload",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>button("读取官方结果")&&!button("读取官方结果").disabled,"reload did not restore unknown readback");
 assert(document.body.textContent.includes("unknown-mx")&&document.body.textContent.includes("older-br")&&!button("确认刊登")&&posts===1,"reload lost independent record or reopened create");
 document.body.dataset.result="pass";
})().catch(e=>{document.body.dataset.result="fail";document.body.append(String(e.stack||e))});
`;
test("publication records and local uncertainty survive sibling rejection and reload",{timeout:45000},async()=>{
 const profile=await mkdtemp(join(tmpdir(),"una-publication-records-"));
 const server=await createServer({configFile:false,server:{host:"127.0.0.1",port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime","@yusufceng1z/ding-react"]},plugins:[{name:"publication-records-fixture",enforce:"pre",resolveId(id){if(id==="./auth")return "\0test-auth";if(id==="/publication-fixture.js")return "\0publication-fixture.js"},load(id){if(id==="\0publication-fixture.js")return fixture;if(id==="\0test-auth")return 'const signal=new AbortController().signal; export const authLifetime=()=>signal; export const getAccessToken=async()=>"fixture"; export const rejectSession=()=>{};'},configureServer(server){server.middlewares.use(async(req,res,next)=>{if(req.url!=="/publication-fixture")return next();res.setHeader("Content-Type","text/html; charset=utf-8");res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><body><main></main><script type="module" src="/publication-fixture.js"></script></body></html>'))})}}]});
 try{await server.listen();const {port}=server.httpServer.address();const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");const {stdout,stderr}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking",`--user-data-dir=${profile}`,"--dump-dom","--virtual-time-budget=10000",`http://127.0.0.1:${port}/publication-fixture`],{timeout:30000});assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-2000)+"\n"+stderr.slice(-2000));}finally{await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
});