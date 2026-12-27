import assert from "node:assert/strict";
import { test } from "node:test";
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { compileFunction } from "node:vm";
import ts from "typescript";
import * as model from "../src/copyTaskModel.ts";

const require=createRequire(import.meta.url);
function load(file,deps){
  const source=readFileSync(new URL("../src/"+file,import.meta.url),"utf8");
  const code=ts.transpileModule(source,{compilerOptions:{jsx:ts.JsxEmit.ReactJSX,module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
  const exports={};compileFunction(code,["require","exports"])(key=>deps[key]??require(key),exports);return exports;
}
const selection={store_id:"store",site_id:"MLB",logistic_type:"remote",item_id:"MLB123"};
function elements(x){
  if(Array.isArray(x))return x.flatMap(elements);
  if(!x||typeof x!=="object"||!x.props)return [];
  return [x,...elements(x.props.children)];
}
function fixture(lookupStatus=404){
  const calls=[];const hooks=[];let pos=0;let entry;let latest;
  const react={
    useSyncExternalStore:(_fn,get)=>get(),
    useState(initial){const idx=pos++;if(!(idx in hooks))hooks[idx]=initial;return [hooks[idx],v=>hooks[idx]=v];},
    useRef(initial){const idx=pos++;return hooks[idx]??=( {current:initial} );}
  };
  class StoreRequestError extends Error{}
  const stores={StoreRequestError,
    storeRequest:async(path,method)=>{calls.push({path,method});if(path.includes("readiness"))return {state:"unready"};throw Object.assign(new StoreRequestError("未观测到测试回执"),{status:lookupStatus});},
    startCopyTask:async(req)=>{calls.push({method:"POST",req});if(calls.filter(c=>c.method==="POST").length===1)throw new TypeError("network");
      return {id:"task1",state:"queued",updated_at:"2026-01-02",product_id:null};},
    getCopyTask:async(id)=>{calls.push({method:"GET",id});return {id,state:"completed",product_id:null};}
  };
  const receipt=load("copyReceipt.ts",{"./stores":stores,"./copyTaskModel":model});
  const signal=new AbortController().signal;
  const action=load("CopyToOwnProductAction.tsx",{"react":react,"./stores":stores,"./copyReceipt":receipt,"./copyTaskModel":model,
    "./auth":{authLifetime:()=>signal},"./uiInteractions":{Dialog:"dialog"}}).default;
  const taskStore={getSnapshot:()=>({statuses:{},staleTaskIds:[]}),subscribe:()=>{},getEntry:()=>entry,getEntries:()=>entry?[entry]:[],
    begin(){assert.equal(entry,undefined);entry={...selection,request_id:"same-uuid"};return {entry,created:true,persisted:true};},
    requestStatus:async(id,fn)=>{assert.equal(id,"same-uuid");const result=await fn();
      entry={...entry,task_id:result.id,state:result.state,last_status:result};return {result,persisted:true};}
  };
  function render(){pos=0;latest=action({taskStore,selection,sourceTitle:"Example",storeLabel:"Store",onOpenProduct(){}});}
  function button(label){render();return elements(latest).find(el=>el.type==="button"&&el.props.children===label);}
  async function click(label){const el=button(label);assert.ok(el,"missing "+label);assert.ok(!el.props.disabled);el.props.onClick();await new Promise(r=>setImmediate(r));}
  return {calls,button,click,entry:()=>entry};
}

test("single-copy recovery: observation and worker health never enqueue; only a second explicit confirmation reuses the pending UUID",async()=>{
 const f=fixture();await f.click("复制到产品库");await f.click("确认复制");
 assert.equal(f.entry().request_id,"same-uuid");assert.equal(f.calls.length,1);
 assert.equal(f.button("继续提交原请求…"),undefined);
 await f.click("核实原请求（只读）");await f.click("查看复制服务状态");
 assert.deepEqual(f.calls.map(c=>c.method),["POST","GET","GET"]);
 const receipt=new URL(f.calls[1].path,"http://fixture.invalid");assert.equal(receipt.pathname,"/api/v1/stores/copy-request-receipt");
 assert.deepEqual(Object.fromEntries(receipt.searchParams),{request_id:"same-uuid",...selection});
 assert.equal(f.entry().task_id,undefined);await f.click("继续提交原请求…");
 assert.equal(f.calls.length,3);await f.click("取消");assert.equal(f.calls.length,3);
 await f.click("继续提交原请求…");await f.click("确认继续提交");
 assert.equal(f.calls.length,4);assert.deepEqual(f.calls[0].req,f.calls[3].req);
 assert.equal(f.entry().task_id,"task1");assert.equal(f.button("继续提交原请求…"),undefined);
});

test("an unverified 503 lookup does not offer a write or abandon the original key",async()=>{
 const f=fixture(503);await f.click("复制到产品库");await f.click("确认复制");await f.click("核实原请求（只读）");
 assert.equal(f.button("继续提交原请求…"),undefined);assert.equal(f.entry().request_id,"same-uuid");
 assert.deepEqual(f.calls.map(c=>c.method),["POST","GET"]);
});
