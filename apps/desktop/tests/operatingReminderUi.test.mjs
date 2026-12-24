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
import OperatingReminderSettings from "/src/OperatingReminderSettings.tsx";
const assert=(ok,msg)=>{if(!ok)throw Error(msg)};
const wait=async(check,msg)=>{for(let i=0;i<100;i++){if(check())return;await new Promise(r=>setTimeout(r,10))}throw Error(msg)};
const btn=text=>[...document.querySelectorAll("button")].find(b=>b.textContent===text);
const rule={enabled:false,hours:24};
let saved={enabled:false,stores:[],daily_minute:540,urgent:false,question:rule,message:rule,claim:rule,claim_deadline_hours:6,procurement:rule,dispatch:rule,available:false,key_configured:false,needs_rebind:false,last_state:""};
let puts=0,tests=0,robotTests=0; const channels={wechat:{enabled:true,configured:true},feishu:{enabled:false,configured:true},wecom:{enabled:false,configured:true}};
window.confirm=()=>true;
window.fetch=async(url,opt={})=>{
 const u=String(url);
 if(u.endsWith("/api/v1/stores"))return Response.json({items:[{id:"shop-1",nickname:"一号店",status:"connected",marketplaces_status:"verified",marketplaces:[]}]});
 if(u.endsWith("/api/v1/account/operating-reminders/test")){tests++;return Response.json({state:"unknown"});}
 const match=u.match(/\/operating-reminders\/channels\/(wechat|feishu|wecom)(\/test)?$/);
 if(match){const [,channel,test]=match; if(test){robotTests++;return Response.json({state:"unknown"})}if(opt.method==="PUT"){const b=JSON.parse(opt.body);channels[channel].enabled=b.enabled;}return Response.json({...channels[channel],available:saved.available,needs_rebind:false,last_state:""});}
 if(!u.endsWith("/api/v1/account/operating-reminders"))throw Error("unexpected request");
 if(opt.method==="PUT"){puts++;const body=JSON.parse(opt.body);assert(!("available" in body)&&!("key_configured" in body),"status fields submitted");saved={...saved,...body};delete saved.send_key;saved.key_configured=true;}
 return Response.json(saved);
};
const root=createRoot(document.querySelector("main"));
(async()=>{
 flushSync(()=>root.render(React.createElement(OperatingReminderSettings)));
 await wait(()=>btn("保存经营提醒"),"settings missing");
 assert(btn("测试推送").disabled,"disabled gateway allowed test");
 assert(document.body.textContent.includes("暂不发送")&&document.querySelector("input[type=time]").value==="09:00","limits/default missing");
 flushSync(()=>btn("保存经营提醒").click());
 await wait(()=>puts===1&&!btn("保存经营提醒").disabled,"save missing");
 assert(tests===0&&document.body.textContent.includes("未发送消息"),"save sent a test");
 saved.available=true;
 flushSync(()=>root.render(React.createElement(OperatingReminderSettings,{key:"reload"})));
 await wait(()=>btn("测试推送")&&!btn("测试推送").disabled,"configured test unavailable");
 flushSync(()=>btn("测试推送").click());
 await wait(()=>tests===1&&document.body.textContent.includes("勿重复测试"),"unknown not disclosed");
 assert(tests===1,"unknown automatically replayed");
 await wait(()=>btn("测试飞书群机器人")&&!btn("测试飞书群机器人").disabled,"feishu unavailable");
 assert(document.querySelector('section[aria-label="飞书群机器人"] input[type=password]').value==="","credential echoed");
 flushSync(()=>btn("测试飞书群机器人").click());
 await wait(()=>robotTests===1&&document.querySelector('section[aria-label="飞书群机器人"]').textContent.includes("勿重复测试"),"robot unknown not disclosed");
 assert(tests===1&&robotTests===1,"robot sent via other channel");

 await wait(()=>!btn("保存经营提醒").disabled,"first test not complete");
 window.deferToken=true;
 flushSync(()=>btn("保存经营提醒").click());
 await wait(()=>typeof window.releaseToken==="function","deferred token missing");
 window.switchAccount();
 window.releaseToken("other-owner");
 await wait(()=>!btn("保存经营提醒").disabled,"stale save not stopped");
 assert(puts===1,"old owner's save dispatched with new account token");
 window.deferToken=false;
 flushSync(()=>root.render(React.createElement(OperatingReminderSettings,{key:"newaccount"})));
 await wait(()=>btn("测试推送")&&!btn("测试推送").disabled,"new account load missing");
 window.deferToken=true;
 window.releaseToken=undefined;
 flushSync(()=>btn("测试推送").click());
 await wait(()=>typeof window.releaseToken==="function","deferred test token missing");
 window.switchAccount();window.releaseToken("other-owner");
 await wait(()=>!btn("测试推送").disabled,"stale test not stopped");
 assert(tests===1,"old owner's test dispatched after account switch");
 document.body.dataset.result="pass";
})().catch(e=>{document.body.dataset.result="fail";document.body.append(String(e.stack||e))});
`;
test("operating reminder settings preserve default off and never automatically test or replay",{timeout:45000},async()=>{
 const profile=await mkdtemp(join(tmpdir(),"una-operating-reminders-"));
 const server=await createServer({configFile:false,server:{host:"127.0.0.1",port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime","@yusufceng1z/ding-react"]},plugins:[{name:"reminder-fixture",enforce:"pre",resolveId(id){if(id==="./auth")return "\0test-auth";if(id==="/reminder-fixture.js")return "\0reminder-fixture.js"},load(id){if(id==="\0reminder-fixture.js")return fixture;if(id==="\0test-auth")return 'let controller=new AbortController(); window.switchAccount=()=>{controller.abort();controller=new AbortController()}; export const authLifetime=()=>controller.signal; export const getAccessToken=async()=>window.deferToken?new Promise(resolve=>window.releaseToken=resolve):"fixture"; export const rejectSession=()=>{};'},configureServer(server){server.middlewares.use(async(req,res,next)=>{if(req.url!=="/reminder-fixture")return next();res.setHeader("Content-Type","text/html; charset=utf-8");res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><body><main></main><script type="module" src="/reminder-fixture.js"></script></body></html>'))})}}]});
 try{await server.listen();const {port}=server.httpServer.address();const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");const {stdout,stderr}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking",`--user-data-dir=${profile}`,"--dump-dom","--virtual-time-budget=10000",`http://127.0.0.1:${port}/reminder-fixture`],{timeout:30000});assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-2000)+"\n"+stderr.slice(-2000));}finally{await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
});