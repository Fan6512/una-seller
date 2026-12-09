import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/ProductPricingSettingsPage.tsx", import.meta.url), "utf8");
const workbench = readFileSync(new URL("../src/ListingFieldsEditor.tsx", import.meta.url), "utf8");

test("pricing settings describe the active per-package pricing engine", () => {
  assert.match(page, /默认单包裹费（CNY）/);
  assert.match(page, /按采购价匹配/);
  assert.match(page, /已转入产品箱的商品保留原有价格快照/);
  assert.doesNotMatch(page, /计费单位尚待确认/);
  assert.doesNotMatch(page, /自动目标净回款计算将在打包费计费单位确认后接入/);
});

test("pricing settings do not expose internal revision or redundant tier-limit copy", () => {
  assert.doesNotMatch(page, /product-pricing-revision|版本 \{settings\?\.revision/);
  assert.doesNotMatch(page, /档位数量不设固定上限/);
  assert.match(page, /保存设置/);
});

test("pricing basis does not expose internal settings or algorithm versions", () => {
  assert.match(workbench, /查看定价依据/);
  assert.match(workbench, /计算时间 \{value\.pricing\.basis\.calculated_at\}/);
  assert.doesNotMatch(workbench, /设置版本|算法版本|settings_revision|algorithm_version/);
});

test("pricing settings reuse shared controls without converting decimal strings", () => {
  assert.match(page, /import \{ Button, Input, Select \} from "\.\/ui"/);
  assert.equal((page.match(/<Input inputMode="decimal"/g) || []).length, 5);
  assert.match(page, /<Select value=\{draft\.fx_mode\}/);
  assert.match(page, /loading=\{saving\}/);
  assert.match(page, /revision: settings\.revision/);
  assert.match(page, /max_purchase_cny: tier\.max_purchase_cny\.trim\(\) \|\| null/);
  assert.doesNotMatch(page, /<input\b|<select\b|<button\b/);
});

test("pricing settings do not expose an editable default draft after a failed read", () => {
  assert.match(page, /loading \? .* : !settings \?/);
  assert.match(page, /setReadAttempt\(attempt => attempt \+ 1\)/);
  assert.match(page, /\}, \[readAttempt\]\);/);
  assert.match(page, /return \(\) => controller\.abort\(\)/);
});

import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer } from "vite";

const pricingApiFixture = String.raw`
export const evidence = {reads:0, writes:[], signals:[]};
const initial = {revision:7,package_fee_cny:"2.50",fx_mode:"auto",manual_fx_rate:"",
  tiers:[{min_purchase_cny:"0",max_purchase_cny:null,profit_rate_percent:"25.00"}],
  fx:{mode:"auto",available:true,rate:"6.85"}};
let resolveWrite;
export async function getProductPricingSettings(signal) {
  evidence.signals.push(signal);
  if (++evidence.reads === 1) throw Error("fixture initial read failed");
  return initial;
}
export function saveProductPricingSettings(input) {
  evidence.writes.push(input);
  return new Promise(resolve => {resolveWrite = () => resolve({...input,revision:8,fx:{mode:input.fx_mode,available:true,rate:input.manual_fx_rate}});});
}
export function finishWrite(){resolveWrite();}
`;
const pricingPageFixture = String.raw`
import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import ProductPricingSettingsPage from "/src/ProductPricingSettingsPage.tsx";
import {evidence,finishWrite} from "pricing-api-fixture";
const root=createRoot(document.querySelector("main"));
const check=(ok,message)=>{if(!ok)throw Error(message);};
const wait=()=>new Promise(resolve=>setTimeout(resolve,20));
const until=async(fn,message)=>{for(let i=0;i<100;i++){const value=fn();if(value)return value;await wait();}throw Error(message);};
const button=text=>[...document.querySelectorAll("button")].find(n=>n.textContent.trim()===text);
const click=node=>flushSync(()=>node.click());
const input=(node,value)=>flushSync(()=>{
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(node,value);
  node.dispatchEvent(new Event("input",{bubbles:true}));
});
try {
  flushSync(()=>root.render(React.createElement(ProductPricingSettingsPage)));
  await until(()=>button("重新读取"),"failed read recovery missing");
  check(!document.querySelector("input,select")&&!button("保存设置")&&evidence.reads===1,"failed read exposed editable defaults");
  check(document.querySelector('[role="alert"]').textContent.includes("fixture initial read failed"),"missing read error");
  click(button("重新读取"));
  await until(()=>button("保存设置"),"retry did not restore real settings");
  check(evidence.reads===2&&evidence.signals[0].aborted&&!document.querySelector('[role="alert"]'),"retry did not cancel old read or clear error");
  const select=document.querySelector("select");
  flushSync(()=>{select.value="manual";select.dispatchEvent(new Event("change",{bubbles:true}));});
  const fields=[...document.querySelectorAll("input")];
  check(fields.length===5&&fields[0].value==="2.50","loaded decimal values lost");
  input(fields[0],"02.500");
  input(fields[1],"6.8500");
  input(fields[4],"25.125");
  click(button("保存设置"));
  await until(()=>button("保存中…"),"busy state missing");
  check(button("保存中…").disabled&&button("保存中…").getAttribute("aria-busy")==="true","save button busy semantics");
  check([...document.querySelectorAll("input,select")].every(n=>n.disabled)&&button("＋ 添加档位").disabled&&button("删除").disabled,"mutations enabled during save");
  click(button("保存中…"));
  check(evidence.writes.length===1,"duplicate save");
  const sent=evidence.writes[0];
  check(sent.revision===7&&sent.package_fee_cny==="02.500"&&sent.manual_fx_rate==="6.8500"&&sent.fx_mode==="manual"&&sent.tiers[0].profit_rate_percent==="25.125"&&sent.tiers[0].max_purchase_cny===null,"CAS/decimal/null payload altered: "+JSON.stringify(sent));
  finishWrite();
  await until(()=>button("保存设置")&&!button("保存设置").disabled,"save did not recover");
  check(document.querySelector('[role="status"]').textContent.includes("已保存"),"save notice missing");
  click(button("保存设置"));
  check(evidence.writes[1].revision===8,"server revision not adopted");
  finishWrite();
  await until(()=>button("保存设置"),"second save did not recover");
  flushSync(()=>root.unmount());
  check(evidence.signals[1].aborted,"unmount did not cancel read");
  document.body.dataset.result="pass";
} catch(error){document.body.dataset.result="fail";document.body.append(error.message);}
`;

test("pricing settings browser behavior: failed read, retry, busy save and exact CAS decimal payload", {timeout:45_000}, async()=>{
  const profile=await mkdtemp(join(tmpdir(),"una-pricing-settings-"));
  const server=await createServer({
    server:{port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[{name:"pricing-page-fixture",enforce:"pre",
      resolveId(id){if(id==="/pricing-page-fixture.js")return "\0pricing-page";if(id==="pricing-api-fixture"||id==="./productPricing")return "\0pricing-api";},
      load(id){if(id==="\0pricing-page")return pricingPageFixture;if(id==="\0pricing-api")return pricingApiFixture;},
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/pricing-page-fixture")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/pricing-page-fixture.js"></script></body></html>'));
      });}}]
  });
  try{
    await server.listen();
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    const {stdout}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking","--user-data-dir="+profile,"--dump-dom","--virtual-time-budget=10000","http://127.0.0.1:"+server.httpServer.address().port+"/pricing-page-fixture"],{timeout:30_000});
    assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-1800));
  }finally{await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
});
