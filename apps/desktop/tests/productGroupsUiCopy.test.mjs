import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/ProductGroupsPage.tsx", import.meta.url), "utf8");

test("same-group editor hides internal revision counters", () => {
  assert.match(page, /有未保存修改/);
  assert.doesNotMatch(page, /事实版本 \{group\.facts_version\}|修订 \{group\.revision\}/);
});

test("same-group helper copy is concise and preserves the source lifecycle boundary", () => {
  assert.match(page, /保存原始资料与包装\/成本字段；缺失参数不自动推断/);
  assert.match(page, /仍在采集箱、未转库且未加入其他同款组的 Amazon 商品/);
  assert.match(page, /删除组会删除组内采购信息与快照，来源商品保留/);
});

import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { createServer } from "vite";
import { requireChrome } from "./chromeExecutable.mjs";

const groupCopyFixture = String.raw`
import "/tests/fixtures/answerConfirmation.mjs";
import React from "react";
import { createRoot } from "react-dom/client";
import ProductGroupsPage from "/src/ProductGroupsPage.tsx";
import { updateGroupCopy } from "/src/collections.ts";
import "/src/styles.css";
import "/src/workbench.css";

const group = {id:"group-a", name:"Sample", procurement_raw_text:"confirmed glass",
  procurement_confirmed_facts:{material:"glass",brand:"FixtureBrand",size:{unverified:"bad"}}, candidates:{}, input_digest:"input-a", revision:1, facts_version:1,
  members:[{id:"m1",source_title:"Source A",source_product_id:"a", lifecycle:"active"},
    {id:"m2",source_title:"Source B",source_product_id:"b", lifecycle:"active"},
    {id:"m3",source_title:"Transferred C",source_product_id:"c", lifecycle:"transferred"}],
  created_at:"2026-01-01T00:00:00Z", updated_at:"2026-01-01T00:00:00Z"};
const titles = name => ({english:"English " + name, spanish:"Spanish " + name, portuguese:"Portuguese " + name});
const english = {description:"A glass cup.",missing_facts:["Capacity unknown"]};
const translation = {spanish:"Vaso de vidrio.",portuguese:"Copo de vidro.",source_digest:"english-a"};
const calls = [];
const groupPages=[];
let pageFixture="exact";
const groupByIndex = index=>index===0?structuredClone(group):{...structuredClone(group),id:"page-"+index,name:"Fixture group "+index};
let failMember = true, conflict = true, authFailure = false, holdGeneration;
const confirms = [];
let confirmResult = true;
const auth = window.__groupAuth;
const getGroup = () => Response.json({group:structuredClone(group)});
window.answerConfirmation = message => { confirms.push(message); return confirmResult; };
window.fetch = async (input, init) => {
  const {pathname:path,searchParams}=new URL(input);
  if (init.method === "GET" && path === "/api/v1/product-groups") {
    if(!pageFixture)return Response.json({items:[structuredClone(group)]});
    const offset=Number(searchParams.get("offset")),size=Number(searchParams.get("page_size")),limit=Number(searchParams.get("limit"));
    if(size!==24||limit!==25||searchParams.get("include_total")!=="1")throw Error("invalid negotiated group page");
    groupPages.push({offset,mode:pageFixture});
    const count=pageFixture==="exact"?size:limit;
    return Response.json({items:Array.from({length:Math.max(0,Math.min(count,102-offset))},(_,i)=>groupByIndex(i+offset)),...(pageFixture==="exact"?{total:102}:{})});
  }
  if(pageFixture&&init.method==="GET"&&path.startsWith("/api/v1/product-groups/page-"))return Response.json({group:groupByIndex(Number(path.split("page-")[1]))});
  if (init.method === "GET" && path === "/api/v1/product-groups/group-a") { calls.push("read"); return getGroup(); }
  if (init.method !== "POST" || path !== "/api/v1/product-groups/group-a/ai-copy") throw Error("Unexpected request " + path);
  const body = JSON.parse(init.body);
  if (body.expected_revision !== group.revision) throw Error("Wrong expected revision");
  if (body.source_product_id === "c") throw Error("Transferred source");
  calls.push(body.operation + ":" + body.step + ":" + (body.source_product_id ?? ""));
  if (authFailure) { return Response.json({}, {status:401}); }
  if (body.step === "titles" && body.source_product_id === "b" && failMember) {
    failMember = false; return Response.json({}, {status:503});
  }
  if (body.operation === "save" && body.step === "english" && conflict) {
    conflict = false; group.revision++; return Response.json({}, {status:409});
  }
  if (holdGeneration && body.operation === "generate") {
    await holdGeneration.promise; holdGeneration = undefined;
  }
  if (group.candidates.ai03?.input_digest !== group.input_digest) {
    group.candidates.ai03 = {input_digest:group.input_digest, facts_version:group.facts_version, titles:{}};
  }
  const set = group.candidates.ai03;
  const slot = body.step === "translate" ? "translation" : body.step;
  if (body.operation === "adopt_batch") {
    if (body.step !== "batch" || body.value || body.source_product_id ||
        JSON.stringify(body.targets) !== JSON.stringify([{step:"titles",source_product_id:"b"},{step:"translate"}])) throw Error("unexpected batch payload "+JSON.stringify(body));
    set.titles.b.adopted=true;
    set.translation.adopted=true;
  } else if (body.step === "titles") {
    const id = body.source_product_id;
    if (body.operation === "generate") set.titles[id] = titles(id);
    if (body.operation === "adopt") set.titles[id].adopted = true;
    if (body.operation === "save") set.titles[id] = body.value;
  } else if (body.operation === "generate") set[slot] = structuredClone(body.step === "english" ? english : translation);
  else if (body.operation === "save") {
    set[slot] = body.value;
    if (body.step === "english") delete set.translation;
  }
  group.revision++;
  return getGroup();
};
const btn = label => [...document.querySelectorAll("button:not(:disabled)")].find(el => el.innerText.trim() === label);
const panel = () => document.querySelector('[aria-label="同款组 AI 文案"]');
const wait = async (check, label) => {
  for (let i=0; i<200 && !check(); i++) await new Promise(resolve=>setTimeout(resolve,10));
  if (!check()) throw Error(label+" | "+JSON.stringify(calls)+" | "+document.body.innerText);
};
const choose = async (index, value) => {
  const input = panel().querySelectorAll("select")[index];
  if (!input || input.disabled) throw Error("Could not choose "+value);
  input.value=value;
  input.dispatchEvent(new Event("change",{bubbles:true}));
  await wait(()=>panel().querySelectorAll("select")[index]?.value===value, "selection "+value);
};
const root = createRoot(document.querySelector("main"));
let registeredSave;
const header=document.createElement("div");
header.className="workbench-header";
header.style.width="850px";
header.innerHTML='<div class="workbench-tabs"><button>采集箱</button><button>同款组</button><button>产品箱</button></div><div class="workbench-header-actions"></div>';
document.querySelector("main").before(header);
const headerActions=header.querySelector(".workbench-header-actions");
const props = {onRegisterSave:save=>{registeredSave=save}, onRequestLeave:action=>action(),headerActions};
const changeText = (input,text) => {
  Object.getOwnPropertyDescriptor(input instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype,"value").set.call(input,text);
  input.dispatchEvent(new Event("input",{bubbles:true}));
};
const saveKey = (input,meta=false)=>input.dispatchEvent(new KeyboardEvent("keydown",{
  key:"s", ctrlKey:!meta, metaKey:meta, bubbles:true, cancelable:true
}));
const mount = () => root.render(React.createElement(ProductGroupsPage,props));
const textValue = value => [...(panel()?.querySelectorAll("input,textarea") ?? [])].some(el=>el.value===value);
async function run() {
  mount();
  await wait(()=>headerActions.querySelector(".workbench-view-controls"),"view controls not in shared header");
  const tabsRect=header.querySelector(".workbench-tabs").getBoundingClientRect();
  const controlsRect=headerActions.getBoundingClientRect();
  if(Math.abs((tabsRect.top+tabsRect.bottom)-(controlsRect.top+controlsRect.bottom))>4||controlsRect.left<tabsRect.right||document.querySelector("main .workbench-view-controls"))throw Error("same-group view control wrapped or duplicated");
  header.style.width="300px";
  if(header.scrollWidth>header.clientWidth+1)throw Error("narrow workbench toolbar overflow");
  header.style.width="850px";
  const pagination=()=>document.querySelector(".product-pagination");
  await wait(()=>pagination()?.textContent.includes("共 5 页")&&btn("下一页"),"exact 24-row page must enable next from total");
  btn("下一页").click();
  await wait(()=>groupPages.at(-1)?.offset===24&&pagination()?.textContent.includes("第 2 页 / 共 5 页")&&btn("末页"),"exact next group page");
  btn("末页").click();
  await wait(()=>groupPages.at(-1)?.offset===96&&pagination()?.textContent.includes("第 5 页 / 共 5 页")&&btn("首页"),"groups beyond 100 are reachable");
  pageFixture="legacy";
  btn("首页").click();
  await wait(()=>groupPages.at(-1)?.offset===0&&pagination()?.textContent.includes("总页数待核实")&&btn("下一页"),"legacy lookahead remains available");
  btn("下一页").click();
  await wait(()=>groupPages.at(-1)?.offset===24&&pagination()?.textContent.includes("第 2 页")&&btn("首页"),"legacy next available without fabricated total");
  root.render(null);
  await wait(()=>!pagination(),"close pagination fixture");
  pageFixture="";
  mount();
  await wait(()=>btn("生成三语标题"),"initial panel");
  if ([...panel().querySelectorAll("select")[1].options].some(x=>x.value==="c")) throw Error("Transferred source selectable");
  confirmResult=false;
  btn("批量补齐标题（2）").click();
  await wait(()=>confirms.length && !document.querySelector("dialog[open]"),"batch dialog dismissed");
  if(calls.some(c=>c.startsWith("generate:")) || !confirms.at(-1).includes("AI 额度")) throw Error("batch confirmation");
  confirmResult=true;
  btn("批量补齐标题（2）").click();
  await wait(()=>btn("重新读取云端候选"),"batch partial failure");
  if(calls.filter(c=>c.startsWith("generate:")).join(",")!=="generate:titles:a,generate:titles:b" || !group.candidates.ai03.titles.a || group.candidates.ai03.titles.b) throw Error("batch isolation");
  btn("重新读取云端候选").click();
  await wait(()=>textValue("English a") && btn("采纳当前候选"),"title a");
  btn("采纳当前候选").click();
  await wait(()=>panel().innerText.includes("已采纳 · 可手动复制") && group.candidates.ai03.titles.a.adopted,"adoption");
  btn("编辑候选").click();
  await wait(()=>panel().querySelectorAll("input:not([readonly])").length===3,"title editing");
  const regional = panel().querySelectorAll("input:not([readonly])")[1];
  const beforeInvalid = calls.length;
  changeText(regional,"x".repeat(61));
  await wait(()=>panel().innerText.includes("61 / 60") && regional.getAttribute("aria-invalid")==="true","regional length limit");
  if (btn("保存候选编辑")) throw Error("overlimit save offered");
  saveKey(regional);
  if (await registeredSave()) throw Error("invalid leave save allowed");
  await new Promise(resolve=>setTimeout(resolve,30));
  if (calls.length!==beforeInvalid || !textValue("x".repeat(61))) throw Error("invalid Ctrl+S submitted or lost edit");
  const accented = "e\u0301".repeat(60);
  changeText(regional,accented);
  await wait(()=>panel().innerText.includes("60 / 60") && btn("保存候选编辑") && regional.getAttribute("aria-invalid")==="false","NFC count");
  saveKey(regional);
  await wait(()=>group.candidates.ai03.titles.a.spanish===accented && btn("采纳当前候选"),"Ctrl+S saved candidate");
  btn("采纳当前候选").click();
  await wait(()=>group.candidates.ai03.titles.a.adopted && btn("复制当前文案"),"readopt edited title");
  await choose(1,"b");
  failMember=true;
  btn("生成三语标题").click();
  await wait(()=>btn("重新读取云端候选"),"failed generation");
  btn("重新读取云端候选").click();
  await wait(()=>btn("生成三语标题"),"readback after failure");
  if (calls.filter(x=>x==="generate:titles:b").length!==2) throw Error("POST replayed");
  btn("生成三语标题").click();
  await wait(()=>textValue("English b"),"explicit retry");
  await choose(0,"english");
  await wait(()=>btn("生成英文详情"),"english step");
  btn("生成英文详情").click();
  await wait(()=>textValue(english.description),"english generation");
  await choose(0,"translate");
  await wait(()=>btn("生成西语及葡语详情"),"translation step");
  btn("生成西语及葡语详情").click();
  await wait(()=>textValue(translation.spanish),"translation generation");
  const batchPreview = [...panel().querySelectorAll("details")].find(d=>d.querySelector("summary")?.innerText.includes("批量核对与采纳组候选"));
  if (!batchPreview) throw Error("batch preview missing");
  batchPreview.open=true;
  await wait(()=>batchPreview.innerText.includes("材质：glass"),"confirmed fact preview");
  if (batchPreview.innerText.includes("unverified") || batchPreview.innerText.includes("Transferred C")) throw Error("unverified facts or inactive source displayed");
  const chosen = [...batchPreview.querySelectorAll('input[type="checkbox"]:not(:disabled)')];
  if (chosen.length!==3) throw Error("wrong eligible targets");
  chosen[0].click();
  if (btn("采纳选中组候选")) throw Error("single target may enter batch");
  chosen[2].click();
  await wait(()=>btn("采纳选中组候选"),"batch ready");
  const beforeBatch=calls.length;
  confirmResult=false;
  btn("采纳选中组候选").click();
  if(calls.length!==beforeBatch) throw Error("unconfirmed batch request");
  confirmResult=true;
  btn("采纳选中组候选").click();
  await wait(()=>group.candidates.ai03.titles.b.adopted && group.candidates.ai03.translation.adopted,"batch adoption readback");
  if(calls.length!==beforeBatch+1 || calls.at(-1)!=="adopt_batch:batch:" || group.candidates.ai03.english.adopted) throw Error("batch adopted unselected rows or issued extra calls");
  await choose(0,"english");
  await wait(()=>textValue(english.description) && btn("编辑候选"), "english visible");
  btn("编辑候选").click();
  await wait(()=>[...panel().querySelectorAll("textarea")].some(x=>!x.readOnly),"edit");
  const editor = [...panel().querySelectorAll("textarea")].find(x=>!x.readOnly);
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,"value").set.call(editor,"A glass drinking cup.");
  editor.dispatchEvent(new Event("input",{bubbles:true}));
  await wait(()=>btn("保存候选编辑"),"edit dirty");
  btn("保存候选编辑").click();
  await wait(()=>btn("重新读取云端候选"),"revision conflict");
  if (!textValue("A glass drinking cup.")) throw Error("conflict discarded edit");
  btn("重新读取云端候选").click();
  await wait(()=>btn("保存候选编辑"),"edit retained after readback");
  if (!textValue("A glass drinking cup.")) throw Error("readback discarded edit");
  saveKey([...panel().querySelectorAll("textarea")].find(x=>!x.readOnly),true);
  await wait(()=>group.candidates.ai03.english.description==="A glass drinking cup." && !group.candidates.ai03.translation && btn("编辑候选"),"save clears translation");
  await choose(0,"translate");
  await wait(()=>btn("生成西语及葡语详情") && !textValue(translation.spanish),"translation invalidation");
  authFailure = true;
  btn("生成西语及葡语详情").click();
  await wait(()=>btn("重新读取云端候选") && panel().innerText.includes("登录状态已刷新"),"401 refreshed without replay");
  if (calls.filter(x=>x==="generate:translate:").length!==2 || auth.refreshes!==1 || auth.rejects!==0) throw Error("401 replay or incorrect refresh");
  root.render(null);
  await wait(()=>!panel(),"close");
  mount();
  await wait(()=>textValue("English a") && panel().innerText.includes("已采纳 · 可手动复制"),"reopen persisted title");
  if (!group.candidates.ai03.titles.b) throw Error("partial success lost");

  authFailure = false;
  group.input_digest="input-b"; group.facts_version++; group.revision++;
  btn("刷新").click();
  await wait(()=>btn("复制参考文案") && panel().innerText.includes("过期参考候选"),"stale candidate visible");
  if (!textValue("English a") || btn("编辑候选") || btn("采纳当前候选") ||
      [...panel().querySelectorAll("input,textarea")].some(el=>!el.readOnly)) throw Error("stale not reference-only");
  confirmResult=false;
  const beforeRegenerate=calls.length;
  btn("重新生成三语标题").click();
  await new Promise(resolve=>setTimeout(resolve,0));
  if (calls.length!==beforeRegenerate || !confirms.at(-1).includes("替换过期候选")) throw Error("stale replacement unconfirmed");
  confirmResult=true;
  holdGeneration=Promise.withResolvers();
  const delayed=holdGeneration;
  btn("重新生成三语标题").click();
  await wait(()=>btn("停止等待"),"local cancellation offered");
  await wait(()=>calls.length>beforeRegenerate,"write delivered before cancellation");
  btn("停止等待").click();
  await wait(()=>btn("重新读取云端候选") && panel().innerText.includes("云端请求可能仍在处理"),"cancelled unknown");
  if (btn("重新生成三语标题")) throw Error("replay allowed before readback");
  delayed.resolve();
  await wait(()=>group.candidates.ai03.input_digest==="input-b","late cloud result persisted");
  if (!panel().innerText.includes("过期参考候选")) throw Error("late result bypassed cancelled wait");
  btn("重新读取云端候选").click();
  await wait(()=>btn("编辑候选") && !panel().innerText.includes("过期参考候选") && panel().innerText.includes("原请求仍可能完成"),"cancel readback");

  authFailure=true;
  const request = () => updateGroupCopy(group.id,{operation:"generate",step:"english",expected_revision:group.revision},new AbortController().signal);
  let message="";
  const beforeAuthCall=calls.length;
  const activeLifetime=auth.controller.signal;
  for (const mode of ["transport", "server"]) {
    auth.mode=mode;
    try { await request(); } catch(error) { message=error.message; }
    if (activeLifetime.aborted || auth.rejects!==0 || !message.includes("暂时无法刷新登录")) {
      throw Error("transient refresh lost session or failed to explain: "+mode);
    }
  }
  if (auth.refreshes!==3 || calls.length!==beforeAuthCall+2) throw Error("transient refresh replayed POST");
  auth.mode="revoked";
  try { await request(); } catch(error) { message=error.message; }
  if (auth.refreshes!==4 || auth.rejects!==1 || calls.length!==beforeAuthCall+3 || !activeLifetime.aborted) {
    throw Error("confirmed session expiry did not log out safely");
  }
  auth.mode="wait";
  auth.barrier=Promise.withResolvers();
  const oldLifetime=auth.controller.signal;
  const pending=request().catch(error=>error);
  await wait(()=>auth.refreshes===5,"refresh pending");
  auth.controller.abort(); auth.controller=new AbortController();
  auth.barrier.resolve();
  await pending;
  if (!oldLifetime.aborted || auth.rejects!==1 || auth.controller.signal.aborted || calls.length!==beforeAuthCall+4) throw Error("old refresh affected new session or replayed "+JSON.stringify({old:oldLifetime.aborted,rejects:auth.rejects,current:auth.controller.signal.aborted,actual:calls.length,expected:beforeAuthCall+4,refreshes:auth.refreshes,calls}));
}
run().then(()=>document.body.dataset.result="group-copy").catch(error=>{document.body.innerText=error.stack});
`;

test("AI-03 group page preserves edit/key guards, read-only references, cancellation and auth refresh without replay", async (t) => {
  const chrome = requireChrome();
  if (!chrome) return t.skip("NOT_RUN: Chrome 未找到");
  const server = await createServer({
    server:{host:"127.0.0.1",port:0,hmr:false},
    define:{"import.meta.env.VITE_API_BASE_URL":JSON.stringify("http://127.0.0.1")},
    plugins:[{
      name:"group-copy-fixture",enforce:"pre",
      resolveId(id){if(id==="./auth")return "\0mock-auth"; if(id==="/group-copy.js")return "\0group-copy.js";},
      load(id){
        if(id==="\0group-copy.js")return groupCopyFixture;
        if(id==="\0mock-auth")return `const auth=window.__groupAuth={controller:new AbortController(),refreshes:0,rejects:0,mode:"success"};
          export const authLifetime=()=>auth.controller.signal;
          export async function getAccessToken(force){if(force){auth.refreshes++;
            if(auth.mode==="transport")throw Error("无法连接登录服务，请检查网络后重试");
            if(auth.mode==="server")throw Error("登录服务暂时不可用，请稍后重试");
            if(auth.mode==="revoked"){rejectSession();throw Error("登录已过期，请重新登录");}
            if(auth.mode==="wait")await auth.barrier.promise;}return "fixture";}
          export function rejectSession(){auth.rejects++;auth.controller.abort();auth.controller=new AbortController();}`;
      },
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/group-copy")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.setHeader("Content-Security-Policy","default-src 'self' 'unsafe-inline' data:; connect-src 'self'");
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/group-copy.js"></script></body></html>'));
      });}
    }],
  });
  const profile=await mkdtemp(join(tmpdir(),"una-group-copy-"));
  try{
    await server.listen();
    const {stdout,stderr}=await promisify(execFile)(chrome,["--headless",...(process.platform==="linux"?["--no-sandbox"]:[]),
      "--disable-background-networking","--user-data-dir="+profile,"--enable-logging=stderr","--dump-dom",
      "--virtual-time-budget=15000","http://127.0.0.1:"+server.httpServer.address().port+"/group-copy"],{timeout:30000});
    assert.ok(stdout.includes('data-result="group-copy"'),stdout.slice(stdout.indexOf("<body"),stdout.indexOf("<body")+1400)+stderr.slice(-1500));
  }finally{await server.close(); await rm(profile,{recursive:true,force:true,maxRetries:5});}
});
