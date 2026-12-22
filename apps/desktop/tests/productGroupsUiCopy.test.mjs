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
import React from "react";
import { createRoot } from "react-dom/client";
import ProductGroupsPage from "/src/ProductGroupsPage.tsx";

const group = {id:"group-a", name:"Sample", procurement_raw_text:"confirmed glass",
  procurement_confirmed_facts:{}, candidates:{}, input_digest:"input-a", revision:1, facts_version:1,
  members:[{id:"m1",source_title:"Source A",source_product_id:"a", lifecycle:"active"},
    {id:"m2",source_title:"Source B",source_product_id:"b", lifecycle:"active"},
    {id:"m3",source_title:"Transferred C",source_product_id:"c", lifecycle:"transferred"}],
  created_at:"2026-01-01T00:00:00Z", updated_at:"2026-01-01T00:00:00Z"};
const titles = name => ({english:"English " + name, spanish:"Spanish " + name, portuguese:"Portuguese " + name});
const english = {description:"A glass cup.",missing_facts:["Capacity unknown"]};
const translation = {spanish:"Vaso de vidrio.",portuguese:"Copo de vidro.",source_digest:"english-a"};
const calls = [];
let failMember = true, conflict = true, authFailure = false;
const getGroup = () => Response.json({group:structuredClone(group)});
window.confirm = () => true;
window.fetch = async (input, init) => {
  const path = new URL(input).pathname;
  if (init.method === "GET" && path === "/api/v1/product-groups") return Response.json({items:[structuredClone(group)]});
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
  const set = group.candidates.ai03 ??= {input_digest:group.input_digest, facts_version:group.facts_version, titles:{}};
  const slot = body.step === "translate" ? "translation" : body.step;
  if (body.step === "titles") {
    const id = body.source_product_id;
    if (body.operation === "generate") set.titles[id] = titles(id);
    if (body.operation === "adopt") set.titles[id].adopted = true;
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
const props = {onRegisterSave:()=>{}, onRequestLeave:action=>action()};
const mount = () => root.render(React.createElement(ProductGroupsPage,props));
const textValue = value => [...(panel()?.querySelectorAll("input,textarea") ?? [])].some(el=>el.value===value);
async function run() {
  mount();
  await wait(()=>btn("生成三语标题"),"initial panel");
  if ([...panel().querySelectorAll("select")[1].options].some(x=>x.value==="c")) throw Error("Transferred source selectable");
  btn("生成三语标题").click();
  await wait(()=>textValue("English a") && btn("采纳当前候选"),"title a");
  btn("采纳当前候选").click();
  await wait(()=>panel().innerText.includes("已采纳 · 可手动复制") && group.candidates.ai03.titles.a.adopted,"adoption");
  await choose(1,"b");
  btn("生成三语标题").click();
  await wait(()=>btn("重新读取云端候选"),"failed generation");
  btn("重新读取云端候选").click();
  await wait(()=>btn("生成三语标题"),"readback after failure");
  if (calls.filter(x=>x==="generate:titles:b").length!==1) throw Error("POST replayed");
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
  btn("保存候选编辑").click();
  await wait(()=>group.candidates.ai03.english.description==="A glass drinking cup." && !group.candidates.ai03.translation && btn("编辑候选"),"save clears translation");
  await choose(0,"translate");
  await wait(()=>btn("生成西语及葡语详情") && !textValue(translation.spanish),"translation invalidation");
  authFailure = true;
  btn("生成西语及葡语详情").click();
  await wait(()=>panel().querySelector('[role="alert"]'),"auth failure");
  if (calls.filter(x=>x==="generate:translate:").length!==2) throw Error("401 replay");
  root.render(null);
  await wait(()=>!panel(),"close");
  mount();
  await wait(()=>textValue("English a") && panel().innerText.includes("已采纳 · 可手动复制"),"reopen persisted title");
  if (!group.candidates.ai03.titles.b) throw Error("partial success lost");
}
run().then(()=>document.body.dataset.result="group-copy").catch(error=>{document.body.innerText=error.stack});
`;

test("AI-03 group page persists explicit steps, retains conflict edits and does not replay POST", async (t) => {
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
        if(id==="\0mock-auth")return "const lifetime=new AbortController().signal; export const authLifetime=()=>lifetime; export const getAccessToken=async()=>\"fixture\"; export const rejectSession=()=>{throw Error(\"unexpected rejection\")};";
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
