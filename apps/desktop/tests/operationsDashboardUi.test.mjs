import assert from "node:assert/strict";
import test from "node:test";
import {execFile} from "node:child_process";
import {promisify} from "node:util";
import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createServer} from "vite";
import {requireChrome} from "./chromeExecutable.mjs";

// Synthetic fixture only: exercises the real page and storeRequest with no
// marketplace, production, or account calls.
const fixture=String.raw`
import React from "react";
import {createRoot} from "react-dom/client";
import OperationsPage from "/src/OperationsPage.tsx";
import {retireFixtureSession} from "./auth";
const assert=(ok,msg)=>{if(!ok)throw Error(msg)};
const wait=async(check,msg)=>{for(let i=0;i<150;i++){if(check())return;await new Promise(r=>setTimeout(r,10));}throw Error(msg+" | "+document.body.innerText)};
const btn=text=>[...document.querySelectorAll("button")].find(b=>b.textContent.trim()===text);
const card=title=>[...document.querySelectorAll(".operations-kpi")].find(e=>e.firstElementChild.textContent===title)?.querySelector("strong")?.textContent;
const calls=[],navigated=[];
let infoGets=0,infoPosts=0;
const pending=Promise.withResolvers();
const stores=[{store_id:"fixture-a",nickname:"甲店",official_nickname:"官方甲店",connected:true,sites:["MLB","MLM"]}];
const metrics={order_count:3,sales_usd:"123.00",sales_orders:2,review_orders:1,quantity:6,quantity_orders:2,expected_profit_usd:"-5.00",profit_orders:1,manual_expected_orders:1,billing_expected_orders:0,profit_margin_percent:"-4.0",margin_orders:1,margin_sales_usd:"125.00",settlement_profit_usd:null,settlement_available:false,refunded_orders:1,cancelled_orders:0,other_orders:0};
const metric={pending:1,observed_scopes:1};
const product={id:"p",product_id:"MLB123",store_id:"fixture-a",site:"MLB",logistic_type:"remote",label:"合成商品 A",quantity:6,sales_usd:"123.00",expected_profit_usd:"-5.00",profit_orders:1};
const response=(days,amount)=>({stores,checked_at:"2026-12-25T04:00:00Z",last_order_sync_at:"2026-12-25T03:00:00Z",truncated:false,cache_only:true,scope_available:true,days,from_day:"2026-12-01",to_day:"2026-12-25",
  metrics:{...metrics,sales_usd:amount},trend:[{day:"2026-12-23",sales_usd:amount,expected_profit_usd:"-5.00",sales_orders:2,profit_orders:1},{day:"2026-12-24",sales_usd:null,expected_profit_usd:null,sales_orders:0,profit_orders:0}],
  store_ranking:[{id:"fixture-a",label:"甲店",sales_usd:amount,order_count:3,sales_orders:2}],site_ranking:[{id:"MLB",label:"巴西",sales_usd:amount,order_count:3,sales_orders:2}],
  product_sales:[product],product_profit:[product],product_ranking_truncated:false,
  messages:{scope_count:1,questions:metric,messages:{pending:null,observed_scopes:0},claims:{pending:0,observed_scopes:1}},
  work:{unpurchased:2,awaiting_dispatch:1,overdue_dispatch:0,logistics_exception:null}});
let fail=false;
const stamp="2026-12-25T04:00:00Z";
let observed={checked_at:stamp,restriction:{list_allow:null,sell_allow:null,site_status:"",checked_at:stamp,list_checked_at:null,sell_checked_at:null,site_status_checked_at:null},
  changes:[],errors:["restriction"]};
const information=()=>({items:[{store_id:"fixture-a",store_name:"甲店",authorization:"connected",operations_enabled:true,operation_mode_status:"verified",marketplaces_status:"verified",
  sync_issues:[{site_id:"MLB",logistic_type:"remote",state:"failed",updated_at:stamp}],sync_issues_truncated:false,snapshot:observed},
  {store_id:"fixture-b",store_name:"乙店",authorization:"reauth_required",operations_enabled:false,operation_mode_status:"failed",marketplaces_status:"unverified",sync_issues:[],sync_issues_truncated:false}]});
window.fetch=async(input,init)=>{
  const url=new URL(input);
  assert(init.headers.Authorization==="Bearer fixture","wrong owner");
  if(url.pathname==="/api/v1/stores/information"&&init.method==="GET") {infoGets++;return Response.json(information());}
  if(url.pathname==="/api/v1/stores/fixture-a/information/refresh"&&init.method==="POST") {
    infoPosts++;
    observed={...observed,notices:{items:[{id:"fixture-news",label:"已核实模拟公告",description:"合成公告详情",highlighted:true,from_date:stamp,category:"fixture",sub_category:""}],total:1,truncated:false,checked_at:stamp}};
    return Response.json(observed);
  }
  assert(init.method==="GET"&&url.pathname==="/api/v1/stores/operations-dashboard","unexpected request "+url.pathname+" "+init.method);
  calls.push({days:Number(url.searchParams.get("days")),store:url.searchParams.get("store_id"),site:url.searchParams.get("site"),signal:init.signal});
  const last=calls.at(-1);
  if(last.days===7)return pending.promise;
  if(fail)return Response.json({error:"fixture failure"},{status:503});
  return Response.json(response(last.days,last.days===90?"900.00":last.days===1?"0.00":"123.00"));
};
const root=createRoot(document.querySelector("main"));
const render=version=>root.render(React.createElement(OperationsPage,{availableVersion:version,onNavigate:value=>navigated.push(value)}));
render("9.9.9-fixture");
await wait(()=>card("销售额（USD）")==="$123.00"&&infoGets===1&&document.body.innerText.includes("乙店"),"dashboard and local information loaded");
assert(calls.length===1&&calls[0].days===30&&calls[0].store===""&&calls[0].site==="","default filters");
assert(card("实际结算利润（USD）")==="待核实"&&card("预计利润（USD）")==="−$5.00","settlement versus estimate");
assert(document.body.innerText.includes("人工预计 1 · 账单估算 0")&&document.body.innerText.includes("尚待核实：")&&document.body.innerText.includes("合成商品 A"),"data and unknown coverage");
const info=()=>document.querySelector('[aria-label="信息中心"]');
assert(info().innerText.includes("可用新版本：9.9.9-fixture"),"actual existing version prop displayed");
render(null);await wait(()=>!info().innerText.includes("可用新版本"),"no version signal means no update notice");
assert(infoGets===1&&infoPosts===0&&calls.length===1,"version change causes no request");
const connected=info().querySelector(".information-store");
connected.querySelector("summary").click();
await wait(()=>connected.innerText.includes("刊登限制待核实")&&connected.innerText.includes("尚未取得官方公告证据"),"unknown restriction and no fake notice");
assert(!connected.innerText.includes("平台暂停刊登")&&!connected.innerText.includes("平台限制销售"),"missing evidence never implies suspension");
const inactive=info().querySelectorAll(".information-store")[1];inactive.querySelector("summary").click();
await wait(()=>inactive.innerText.includes("需要重新授权"),"authorization shown separately");
assert(inactive.querySelector("button").disabled&&!inactive.innerText.includes("封店"),"disabled/revoked store cannot refresh or infer moderation");
assert(document.querySelector('svg[aria-label*="未知数据不连线"]'),"real trend rendered");
const chart=document.querySelector(".operations-chart-detail");chart.querySelector("summary").click();
assert(chart.innerText.includes("2026-12-24")&&chart.innerText.includes("—"),"unknown trend day preserved");
btn("预计利润").click();assert(calls.length===1&&infoGets===1&&infoPosts===0,"ranking interaction is local only");
btn("7 天").click();await wait(()=>calls.length===2,"7d request");
await wait(()=>card("销售额（USD）")==="—","hide previous filter figures");
btn("90 天").click();await wait(()=>card("销售额（USD）")==="$900.00","90d data");
assert(calls.length===3&&calls[1].signal.aborted,"stale filter aborted");
pending.resolve(Response.json(response(7,"777.00")));
await new Promise(r=>setTimeout(r,30));assert(card("销售额（USD）")==="$900.00","late result did not replace current");
const select=(label,value)=>{const el=document.querySelector('select[aria-label="'+label+'"]');el.value=value;el.dispatchEvent(new Event("change",{bubbles:true}));};
select("运营店铺","fixture-a");await wait(()=>calls.length===4&&calls[3].store==="fixture-a","store scope");
select("运营站点","MLB");await wait(()=>calls.length===5&&calls[4].site==="MLB","site scope");
await wait(()=>card("销售额（USD）")==="$900.00","scoped values");
btn("运营大屏").click();await wait(()=>document.querySelector("dialog[open]"),"full screen");
const dialog=()=>document.querySelector("dialog[open]");
assert(dialog().innerText.includes("$900.00")&&calls.length===5&&infoGets===1&&infoPosts===0,"same dashboard and information snapshot, no extra request");
const screenShop=dialog().querySelector(".information-store");
screenShop.querySelector("summary").click();
await wait(()=>screenShop.innerText.includes("刊登限制待核实"),"full screen shares info state");
screenShop.querySelector("button").click();
await wait(()=>infoPosts===1&&infoGets===2&&screenShop.innerText.includes("已核实模拟公告"),"explicit single-store refresh + one local readback");
dialog().dispatchEvent(new Event("cancel",{cancelable:true}));
await wait(()=>!dialog(),"escape closes full screen");
assert(calls.length===5&&infoGets===2&&infoPosts===1,"close is read-free, no automatic platform replay");
const normalShop=info().querySelector(".information-store");
if(!normalShop.open)normalShop.querySelector("summary").click();
await wait(()=>normalShop.innerText.includes("已核实模拟公告"),"normal view shares full-screen readback");
const work=[...document.querySelectorAll(".operations-todos button")].find(b=>b.textContent.includes("未采购"));
work.click();assert(navigated.at(-1)==="orders"&&work.title.includes("手动选择筛选"),"truthful module navigation");
btn("今日").click();await wait(()=>card("销售额（USD）")==="$0.00","verified zero");
assert(calls.length===6&&calls[5].days===1,"today filter");
fail=true;btn("刷新").click();await wait(()=>document.body.innerText.includes("显示上次成功读取的数据"),"refresh error visible");
assert(card("销售额（USD）")==="$0.00"&&calls.length===7,"same-scope safe fallback");
retireFixtureSession();await wait(()=>card("销售额（USD）")==="—"&&!info().innerText.includes("甲店"),"logout clears both scoped models");
assert(calls.length===7&&infoGets===2&&infoPosts===1,"no replay or background polling");
document.body.dataset.result="pass";
`;

test("operations dashboard uses one scoped local GET, preserves unknowns and shares snapshot in screen mode",async t=>{
  const chrome=requireChrome();
  if(!chrome)return t.skip("NOT_RUN: Chrome 未找到");
  const server=await createServer({server:{host:"127.0.0.1",port:0,hmr:false},
    define:{"import.meta.env.VITE_API_BASE_URL":JSON.stringify("http://127.0.0.1")},
    plugins:[{name:"dashboard-fixture",enforce:"pre",
      resolveId(id){if(id==="./auth")return "\0dashboard-auth";if(id==="/dashboard.js")return "\0dashboard.js";},
      load(id){if(id==="\0dashboard.js")return fixture;if(id==="\0dashboard-auth")return `
        const session=new AbortController();
        export const authLifetime=()=>session.signal;
        export const retireFixtureSession=()=>session.abort();
        export const getAccessToken=async()=>"fixture";
        export const rejectSession=()=>{throw Error("unexpected rejection")};
      `;},
      configureServer(instance){instance.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/dashboard")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await instance.transformIndexHtml(req.url,'<!doctype html><html><body><main></main><script type="module" src="/dashboard.js"></script></body></html>'));
      });}
    }]});
  const profile=await mkdtemp(join(tmpdir(),"una-dashboard-"));
  try {
    await server.listen();
    const {stdout,stderr}=await promisify(execFile)(chrome,["--headless",...(process.platform==="linux"?["--no-sandbox"]:[]),"--disable-background-networking","--user-data-dir="+profile,"--enable-logging=stderr","--dump-dom","--virtual-time-budget=12000","http://127.0.0.1:"+server.httpServer.address().port+"/dashboard"],{timeout:30000});
    assert.ok(stdout.includes('data-result="pass"'),stdout.slice(stdout.indexOf("<body"),stdout.indexOf("<body")+1200)+stderr.slice(-1500));
  } finally {await server.close();await rm(profile,{recursive:true,force:true});}
});
