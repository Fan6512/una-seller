import assert from "node:assert/strict";
import test from "node:test";
import {execFile,spawn} from "node:child_process";
import {once} from "node:events";
import {promisify} from "node:util";
import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createServer} from "vite";
const fixture=String.raw`
import "/tests/fixtures/answerConfirmation.mjs";
import React from "react";
import {flushSync} from "react-dom";
import {createRoot} from "react-dom/client";
import PublicationHistory from "/src/PublicationHistory.tsx";
import {ProductPublication} from "/src/OwnProductsPage.tsx";
import TitleModeSettingsPage from "/src/TitleModeSettingsPage.tsx";
import {bindTitlePreference,getSiteTitleMode,reloadTitlePreference} from "/src/titleModePreference.ts";
const assert=(ok,msg)=>{if(!ok)throw Error(msg)};
const wait=async(check,msg)=>{for(let i=0;i<100;i++){if(check())return;await new Promise(r=>setTimeout(r,10))}throw Error(msg)};
const button=text=>[...document.querySelectorAll("button")].find(b=>b.textContent===text);
const records=[{request_id:"older-br",store_id:"one",store_name:"Shop",site_id:"MLB",logistic_type:"remote",state:"confirmed_not_created",scope_current:true,submitted_at:"2026-11-21T00:00:00Z",platform_http_status:400,platform_error_code:"body.required_fields"}];
let historyCalls=[], failHistory=false;
let batchRetry,progressReads=0;
let uploads=0,posts=0,reads=0,pending=false,manualExercise=false;
let pictureTrial=false,pictureRemaining=3,pictureUnknown=false,pictureReads=0,settlePicture,manualApprovals=0;

const off={prefix:"",suffix:"",prefix_on:false,suffix_on:false};
const emptyRules={revision:0,rules:{title:off,en:off,pt:off,es:off,replace:false,find:"",with:"",title_only:false}};
window.answerConfirmation=()=>true;
window.fetch=async(url,opt={})=>{
 if(String(url).includes("/products/publication-batches/")){
   const batch_id=new URL(String(url),location.href).searchParams.get("batch_id");
   return Response.json({batch_id,status:opt.method==="POST"?"sealed":"not_registered",admitted_product_ids:[],jobs:[]});
 }
 if(String(url).includes("/products/publication-batches")){
   if(opt.method==="POST"){
     const body=JSON.parse(opt.body);
     if(body.items){
       posts++;
       assert(body.settings.site_ids.join()==="MLM"&&body.items.length===1,"unexpected enqueue targets");
       assert(body.settings.title_mode===(manualExercise?"localized":"platform_auto"),"publication did not use explicit or confirmed mode");
       return manualExercise?Response.json({error:"fixture validation"},{status:422}):Response.json({error:"result unknown"},{status:503});
     }
     batchRetry=body;
     return Response.json({batch_id:"bg-123"});
   }
   const first=++progressReads===1;
   return Response.json({jobs:["MLB","MLM","MLC"].map((site_id,i)=>({batch_id:"bg-123",product_id:"p",revision:3,generation:2,site_id,store_name:"Fixture",title:"BG",created_at:"2026-12-30T00:00:00Z",done:!first,state:first?"running":i===2?"pending_verify":i===1&&!batchRetry?"site_failed":"success",retry:!first&&i===1&&!batchRetry?0:null}))});
 }
 if(String(url).includes("/account/publication-rules?")&&opt.method==="GET")return Response.json(emptyRules);
 if(String(url).includes("/api/v1/products/publication-records?") && opt.method==="GET"){
  const params=new URL(url,location.href).searchParams;
  historyCalls.push(params);
  if(failHistory){failHistory=false;return Response.json({error:"unavailable"},{status:503})}
  const second=params.get("offset")==="50";
  return Response.json({records:params.get("q")?[]:records.map(r=>({...r,product_id:"p",product_title:second?"Next":"Sample",product_revision:2,...(second?{platform_http_status:429,state:"pending_verify"}:{})})),more:!second});
 }
 if(String(url).endsWith("/api/v1/products/p"))return Response.json(product);
 if(String(url).endsWith("/api/v1/products/p/publication/pictures")){
   const body=JSON.parse(opt.body);
   assert(opt.method==="POST"&&body.grant_id==="approved"&&body.expected_revision===product.revision&&body.confirm==="upload"&&Object.keys(body).length===3,"unsafe picture upload");
   uploads++;
   if(pictureTrial){
     return new Promise(resolve=>{
       settlePicture=(known)=>{
         assert(!opt.signal.aborted,"manual stop aborted the already-dispatched request");
         if(known){pictureRemaining--;resolve(Response.json({ready:false,more:true}));}
         else{pictureUnknown=true;resolve(Response.json({error:"picture outcome unknown"},{status:503}));}
       };
     });
   }
   return Response.json({ready:true});
 }
 if(!String(url).endsWith("/api/v1/products/p/publication"))throw Error("unexpected request "+url);
 if(opt.method==="POST")throw Error("unexpected direct create");
 if(pictureTrial){pictureReads++;return Response.json({targets:[],product_revision:1,draft_issues:[],picture_targets:[{store_id:"one",store_name:"Shop",site_id:"MLM",id:"approved",pending:pictureUnknown,remaining:pictureRemaining}]});}
 if(!uploads)return Response.json({targets:[],product_revision:1,draft_issues:["规格 2：缺少库存"],picture_targets:[{store_id:"one",store_name:"Shop",site_id:"MLM",id:"approved",pending:false}]});
 reads++;
 const target={store_id:"one",store_name:"Shop",site_id:"MLM",...(pending?{state:"pending_verify"}:{listing_type_id:"gold_pro"})};
 return Response.json({targets:[target],records:pending?[...records,{request_id:"unknown-mx",store_id:"one",store_name:"Shop",site_id:"MLM",logistic_type:"remote",state:"pending_verify",scope_current:true,submitted_at:"2026-11-22T00:00:00Z"}]:records});
};
import {OperationFeedbackContext} from "/src/operationFeedbackContext.ts";
const root=createRoot(document.querySelector("main")),product={id:"p",revision:1,listing_fields:{}};
(async()=>{
 // Actual settings component: preserve the locally chosen radio while a
 // promise is pending, do not publish that draft as confirmed, and fence an old account.
 let saved={mode:"localized",revision:2};
 let resolveWrite,rejectWrite;
 let dispose=bindTitlePreference({read:async()=>saved,write:()=>new Promise((resolve,reject)=>{resolveWrite=resolve;rejectWrite=reject})});
 flushSync(()=>root.render(React.createElement(TitleModeSettingsPage)));
 const radio=mode=>document.querySelector('input[name="site-title-mode"][value="'+mode+'"]');
 const radioClick=mode=>flushSync(()=>radio(mode).click());
 const clicked=text=>[...document.querySelectorAll("button")].find(b=>b.textContent.trim()===text);
 await wait(()=>clicked("保存云端设置")&&clicked("保存云端设置").disabled&&radio("localized").checked&&!radio("localized").matches(":disabled"),"settings did not load");
 radioClick("platform_auto");
 flushSync(()=>clicked("保存云端设置").click());
 await wait(()=>!!rejectWrite&&clicked("保存中…")&&radio("platform_auto").checked,"saving radio changed");
 assert(getSiteTitleMode()==="localized","unconfirmed radio became global default");
 rejectWrite(Error("lost reply"));
 await wait(()=>document.body.textContent.includes("保存未确认")&&radio("platform_auto").checked,"unknown write lost draft");
 assert(clicked("保存云端设置").disabled,"unknown setting allowed repeat write");
 flushSync(()=>clicked("重新读取").click());
 await wait(()=>radio("localized").checked&&!radio("localized").matches(":disabled"),"readback did not restore confirmed setting");
 radioClick("platform_auto");
 resolveWrite=undefined;
 flushSync(()=>clicked("保存云端设置").click());
 await wait(()=>!!resolveWrite&&radio("platform_auto").checked,"second save not dispatched");
 saved={mode:"platform_auto",revision:3};resolveWrite(saved);
 await wait(()=>getSiteTitleMode()==="platform_auto"&&!radio("platform_auto").matches(":disabled"),"confirmed setting did not propagate");
 radioClick("localized");
 resolveWrite=undefined;
 flushSync(()=>clicked("保存云端设置").click());
 await wait(()=>!!resolveWrite&&radio("localized").checked,"third save not pending");
 const staleWrite=resolveWrite,oldDispose=dispose;
 dispose=bindTitlePreference({read:async()=>({mode:"platform_auto",revision:1}),write:async()=>{throw Error("unexpected write")}});
 await wait(()=>radio("platform_auto").checked&&!radio("platform_auto").matches(":disabled"),"account replacement leaked old choice");
 oldDispose();staleWrite({mode:"localized",revision:4});
 await new Promise(r=>setTimeout(r,10));
 assert(radio("platform_auto").checked&&getSiteTitleMode()==="platform_auto","late account receipt overwrote new account");
 dispose();

 // Actual publication component: no implicit local fallback before the cloud
 // preference is available. A deliberate per-publication choice is permitted.
 let failRead;
 let cloudResolved=false;
 dispose=bindTitlePreference({read:()=>cloudResolved?Promise.resolve({mode:"platform_auto",revision:1}):new Promise((_,reject)=>{failRead=reject}),write:async()=>{throw Error("unexpected write")}});
 manualExercise=true;
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"manual",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 const pictureButton=()=>[...document.querySelectorAll("button")].find(b=>b.textContent.includes("上传已审批图片"));
 await wait(()=>pictureButton()&&!pictureButton().disabled,"picture grant missing");
 assert(document.body.textContent.includes("规格 2：缺少库存"),"preflight omitted per-SKU guidance");
 window.answerConfirmation=()=>false;
 flushSync(()=>pictureButton().click());
 await new Promise(r=>setTimeout(r,40));
 assert(uploads===0&&posts===0,"cancel uploaded");
 // Hold the real component's first POST while the user stops; the current
 // request must finish, the old grant must not be reused before a GET, and
 // the next image must not dispatch until another human confirmation.
 pictureTrial=true;
 // Force a grant read carrying the number of remaining images.
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"stop-pictures",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>pictureButton()&&!pictureButton().disabled,"multiple image grant missing");
 window.answerConfirmation=()=>{manualApprovals++;return true;};
 flushSync(()=>pictureButton().click());
 await wait(()=>settlePicture&&button("停止后续上传"),"stop action missing");
 assert(uploads===1&&manualApprovals===1,"first dispatch/approval");
 flushSync(()=>button("停止后续上传").click());
 assert(button("停止后续上传").disabled&&document.body.textContent.includes("不会撤销"),"stop semantics not explained");
 const beforePictureRead=pictureReads;
 const firstSettle=settlePicture;settlePicture=undefined;
 firstSettle(true);
 await wait(()=>pictureReads>beforePictureRead&&pictureButton()&&!pictureButton().disabled&&!button("停止后续上传"),"stop did not refresh the exact grant");
 assert(uploads===1&&pictureRemaining===2,"stopped sequence sent another image");
 // A direct failure of the next authorized image must leave remaining
 // images blocked, with no third POST and no replay on refresh.
 flushSync(()=>pictureButton().click());
 await wait(()=>settlePicture&&uploads===2,"explicit resume did not dispatch remaining image");
 const secondSettle=settlePicture;settlePicture=undefined;secondSettle(false);
 await wait(()=>[...document.querySelectorAll("button")].some(b=>b.textContent.includes("图片待核实")&&b.disabled)&&!button("停止后续上传"),"unknown second picture unlocked");
 if(!document.body.textContent.includes("核对编号：")||!document.body.textContent.includes("请勿重传"))throw Error("missing read-only support path");
 assert(uploads===2&&manualApprovals===2&&posts===0,"unknown result replayed or created a listing");
 pictureTrial=false;uploads=0;window.answerConfirmation=()=>true;
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"manual-new-fixture",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>pictureButton()&&!pictureButton().disabled,"fresh fixture grant missing");
 flushSync(()=>pictureButton().click());
 await wait(()=>uploads===1&&document.body.textContent.includes("图片已就绪")&&!pictureButton(),"upload not reflected");
 assert(posts===0,"upload created a listing");
 const strategy=()=>[...document.querySelectorAll("select")].find(x=>[...x.options].some(y=>y.value==="platform_auto"));
 await wait(()=>button("确认刊登")?.disabled&&strategy()?.value==="","initial cloud read guessed title policy");
 assert(posts===0&&document.body.textContent.includes("正在读取云端标题偏好"),"initial loading not explained");
 failRead(Error("preference unavailable"));
 await wait(()=>button("重新读取标题偏好")&&button("确认刊登").disabled,"failed read did not remain closed");
 flushSync(()=>{const el=strategy();Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,"localized");el.dispatchEvent(new Event("change",{bubbles:true}))});
 await wait(()=>button("确认刊登")&&!button("确认刊登").disabled,"explicit choice did not allow prepare");
 cloudResolved=true;await reloadTitlePreference();
 await wait(()=>getSiteTitleMode()==="platform_auto","cloud re-read not observed");
 await new Promise(r=>setTimeout(r,20));
 assert(strategy().value==="localized","cloud read overwrote explicit per-target mode");
 flushSync(()=>button("确认刊登").click());
 await wait(()=>posts===1&&document.body.textContent.includes("fixture validation"),"explicit manual mode not dispatched once");
 await wait(()=>button("封存未登记批次"),"unregistered recovery absent");
 flushSync(()=>button("封存未登记批次").click());
 await wait(()=>!button("封存未登记批次"),"seal not acknowledged");

 // Account replacement invalidates the old per-publication manual override.
 let newAccountRead;
 const previous=dispose;
 dispose=bindTitlePreference({read:()=>new Promise(resolve=>{newAccountRead=resolve}),write:async()=>{throw Error("unexpected write")}});
 previous();
 await wait(()=>strategy()?.value===""&&button("确认刊登")?.disabled,"manual title strategy crossed account switch");
 newAccountRead({mode:"platform_auto",revision:8});
 await wait(()=>strategy()?.value==="platform_auto","new account cloud policy not selected");
 // A fresh editor inherits the confirmed cloud mode, not the manual override.
 manualExercise=false;posts=0;reads=0;
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"first",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>button("确认刊登")&&!button("确认刊登").disabled,"new create target missing");
 assert(strategy().value==="platform_auto","fresh publication ignored confirmed cloud default");
 assert(document.body.textContent.includes("确认未创建")&&document.body.textContent.includes("MLB"),"older target history not shown");
 flushSync(()=>button("确认刊登").click());
 await wait(()=>button("确认刊登")?.disabled&&document.body.textContent.includes("请勿重发"),"lost outcome not held");
 assert(posts===1&&document.body.textContent.includes("待核实"),"historical rejection unlocked sibling");
 pending=true;
 dispose();
 bindTitlePreference({read:()=>new Promise(()=>{}),write:async()=>{throw Error("unexpected write")}});
 flushSync(()=>root.render(React.createElement(ProductPublication,{key:"reload",product,disabled:false})));
 flushSync(()=>button("准备刊登").click());
 await wait(()=>button("读取官方结果")&&!button("读取官方结果").disabled,"reload did not restore unknown readback");
 assert(document.body.textContent.includes("unknown-mx")&&document.body.textContent.includes("older-br")&&!button("确认刊登")&&posts===1,"reload lost independent record or reopened create");
 let opened="";
 flushSync(()=>root.render(React.createElement(PublicationHistory,{open:id=>{opened=id}})));
 await wait(()=>button("Sample"),"history missing");
 await wait(()=>document.body.textContent.includes("刊登中 3"),"no server progress");
 const before=historyCalls.length;
 await new Promise(resolve=>setTimeout(resolve,3200));
 assert(historyCalls.length>before&&button("只重试失败目标（1）"),"no automatic refresh");
 flushSync(()=>root.render(React.createElement(PublicationHistory,{key:"reopened",open:id=>{opened=id}})));
 await wait(()=>button("只重试失败目标（1）")&&button("Sample"),"no durable progress");
 document.querySelector("summary").click();
 button("只重试失败目标（1）").click();
 await wait(()=>document.body.textContent.includes("成功 2"),"no refreshed progress");
 assert(batchRetry.retry.length===1&&JSON.stringify(batchRetry.retry[0].sites)==='{"MLM":0}'&&batchRetry.retry[0].generation===2,"wrong targets");
 assert(document.body.textContent.includes("平台确认缺少请求必填字段"),"reason missing");
 button("Sample").click();
 assert(opened==="p" && !button("下一页").disabled,"history navigation");
 button("下一页").click();
 await wait(()=>button("Next"),"second page");
 assert(button("下一页").disabled && document.body.textContent.includes("平台限流") && !document.body.textContent.includes("必填字段"),"429");
 const field=document.querySelector('input[aria-label="搜索刊登记录"]');
 Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(field,"missing");
 field.dispatchEvent(new Event("input",{bubbles:true}));
 const status=document.querySelector('[aria-label="提交状态"] input[value="publishing"]');
 status.click();
 await wait(()=>button("Sample"),"state change");
 assert(historyCalls.at(-1).get("q")==="" && historyCalls.at(-1).get("state")==="publishing","draft query applied");
 button("搜索").click();
 await wait(()=>document.body.textContent.includes("没有匹配"),"filtered empty");
 failHistory=true;button("重置筛选").click();
 await wait(()=>button("重试读取"),"read error");
 button("重试读取").click();
 await wait(()=>button("Sample"),"retry");
 assert(historyCalls.at(-1).get("state")==="" && posts===1,"reset read only");
 // Both entry points require explicit final confirmation. Only a current, released failure
 // may preselect an exact approved remote target, regardless of other stores returned.
 const originalFetch=window.fetch;
 const failure={...records[0],product_id:"retry-fixture",product_title:"Retry item",parent_seller_id:"10",site_seller_id:"20",product_revision:2};
 const historyRows=[failure,...["pending_verify","unknown","success","submitting","confirmed_not_created"].map((state,i)=>({...failure,state,request_id:"hold"+i,scope_current:i!==4}))];
 const rejectedSite={...failure,request_id:"mex",guidance:"retry_destination_only",site_id:"MLM",state:"site_failed",site_errors:{U1:"item.invalid"},retry_version:2};
 for(const verification of ["limited","timeout","candidate"])historyRows.push({...failure,request_id:verification,state:"failed_locked",verification,platform_http_status:0,platform_error_code:""});
 historyRows.push(rejectedSite,{...failure,request_id:"held",state:"failed_locked",verification:"missing",platform_http_status:400,platform_error_code:"item.size_chart_resolution.domain_chart_mismatch"});
 historyRows.push({...failure,request_id:"blocked",batch_id:"batch-block",generation:0,state:"not_submitted",scope_current:false,site_id:"MLM",skip_reason:"MLM · CBT416197 · 美客多禁止刊登，请修改类目后重新刊登"});
 let siteCalls=0,queued,edited;
 let retryWrites=0,stale=true,accept=false;
 window.answerConfirmation=()=>accept;
 window.fetch=async(url,opt={})=>{
 if(String(url).includes("/products/publication-batches/")){
   const batch_id=new URL(String(url),location.href).searchParams.get("batch_id");
   return Response.json({batch_id,status:opt.method==="POST"?"sealed":"not_registered",admitted_product_ids:[],jobs:[]});
 }
 if(String(url).includes("/products/publication-batches")){
   if(opt.method==="POST"){
     queued=JSON.parse(opt.body);
     if(queued.items){
       retryWrites++;
       assert(queued.items.length===1&&queued.items[0].expected_revision===3&&queued.settings.store_id==="one"&&queued.settings.site_ids.join()==="MLB","incorrect retry target");
     }
     return Response.json({batch_id:queued.batch_id});
   }
   return Response.json({jobs:[]});
 }
 if(String(url).includes("/account/publication-rules?")&&opt.method==="GET")return Response.json(emptyRules);
   const path=new URL(String(url),location.href).pathname;
   if(path.endsWith("/publication-records"))return Response.json({records:historyRows,more:false});
   if(path.endsWith("/products/retry-fixture")){
     const item={...product,id:"retry-fixture",title:"Retry item",revision:3,description:"",notes:"",images:[],bullet_points:[],variants:[],source_title:"Sample",managed_copy_images:false};
     if(opt.method==="PUT"){
       edited=JSON.parse(opt.body);
       return Response.json({product:{...item,...edited,revision:4}});
     }
     return Response.json(item);
   }
   if(path.endsWith("/products/retry-fixture/publication")){
     if(opt.method==="POST"){
       const body=JSON.parse(opt.body);
       if(body.retry_request_id){
         siteCalls++;
         assert(body.retry_request_id==="mex"&&body.retry_version===2&&body.store_id==="one"&&body.site_id==="MLM"&&!body.expected_revision,"bad site retry");
         rejectedSite.state="pending_verify";rejectedSite.site_errors={};rejectedSite.pending_ups=["U1"];
         return Response.json({site_id:"MLM",request_id:"mex",state:"pending_verify"});
       }
       throw Error("unexpected direct create");
     }
     return Response.json({targets:[{store_id:"other",store_name:"Other",site_id:"MLM"},{store_id:"one",store_name:"Shop",site_id:"MLB"}],
       records:[{...failure,request_id:stale?"newer":failure.request_id}]});
   }
   throw Error("unexpected retry request");
 };
 flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:{}},React.createElement(PublicationHistory,{key:"retry",open:()=>{},editor:{onRegisterSave:()=>{},onDirtyChange:()=>{},onRequestLeave:fn=>fn()}}))));
 const retryBoxes=()=>[...document.querySelectorAll(".history-product input:enabled")];
 await wait(()=>retryBoxes().length===1,"unsafe retry selection");
 const blocked=document.querySelector('tr[data-state="not_submitted"]');
 assert(blocked?.textContent.includes("刊登失败")&&blocked.textContent.includes("MLM · CBT416197 · 美客多禁止刊登，请修改类目后重新刊登"),"missing prohibited category reason");
 assert(["平台查询限频","平台查询超时","查到同 SKU 商品"].every(text=>document.body.textContent.includes(text))&&document.querySelectorAll('tr[data-state="failed_locked"]').length===4&&button("重新提交核实"),"manual checks missing");
 assert(document.body.textContent.includes("尺码表与商品类目不匹配")&&document.body.textContent.includes("查询均无结果")&&document.querySelector('tr[data-state="failed_locked"] input').disabled,"missing verification evidence");
 assert(document.querySelectorAll('tr[data-state="site_failed"]').length===1&&button("仅补刊本站")&&document.body.textContent.includes("item.invalid"),"missing site failure");
 flushSync(()=>blocked.querySelector(".history-title").click());
 const submit=()=>button("重新刊登至 MLM");
 await wait(()=>submit(),"original product missing");
 assert(!document.querySelector(".history-editor .list-pane")&&!queued,"unexpected list or submission");
 const notes=[...document.querySelectorAll(".history-editor label")].find(el=>el.textContent.includes("内部整理备注")).querySelector("textarea");
 flushSync(()=>{
   Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,"value").set.call(notes,"corrected");
   notes.dispatchEvent(new Event("input",{bubbles:true}));
 });
 assert(submit().disabled,"dirty retry enabled");
 flushSync(()=>button("保存产品").click());
 await wait(()=>edited&&!submit().disabled,"save failed");
 assert(edited.expected_revision===3&&edited.notes==="corrected"&&!queued,"save changed target");
 flushSync(()=>submit().click());
 assert(!queued,"cancelled retry");
 accept=true;
 flushSync(()=>submit().click());
 await wait(()=>queued&&!submit()&&retryBoxes().length===1,"retry failed");
 assert(queued.batch_id==="batch-block"&&JSON.stringify(queued.retry)==='[{"product_id":"retry-fixture","generation":0,"revision":4,"sites":{"MLM":-1}}]',"wrong retry");
 accept=false;
 flushSync(()=>button("仅补刊本站").click());
 assert(!siteCalls&&!retryWrites,"cancelled site retry wrote");
 accept=true;
 flushSync(()=>button("仅补刊本站").click());
 await wait(()=>siteCalls===1&&retryBoxes().length===1&&!button("仅补刊本站")&&document.body.textContent.includes("U1 · 补刊待核实"),"unknown retry exposed another write");
 accept=false;
 const enter=()=>{flushSync(()=>retryBoxes()[0].click());flushSync(()=>button("重新上架（1）").click());};
 enter();
 await wait(()=>document.body.textContent.includes("原记录或店铺映射已变化"),"stale retry was accepted");
 assert(!button("确认上传")&&!retryWrites,"stale retry exposed submit");
 stale=false;
 flushSync(()=>document.querySelector("dialog[open] .una-dialog-header button").click());
 await wait(()=>retryBoxes().length===1&&!retryBoxes()[0].checked,"close must refresh");
 enter();
 await wait(()=>button("确认上传")&&button("保存店铺规则"),"approved retry target missing");
 assert(document.querySelectorAll(".up-targets button").length===1&&!retryWrites,"retry switched stores or auto-posted");
 flushSync(()=>document.querySelector('.up-queue input[value="platform_auto"]').click());
 flushSync(()=>button("确认上传").click());
 assert(!retryWrites,"cancelled retry dispatched");
 accept=true;
 flushSync(()=>button("确认上传").click());
 await wait(()=>retryWrites===1&&!button("确认上传"),"retry write missing or repeatable");
 flushSync(()=>button("查看刊登记录").click());
 await wait(()=>!document.querySelector("dialog[open]")&&retryBoxes().length===1,"return to history failed");
 window.fetch=originalFetch;
 await (await import("/tests/fixtures/productTrash.exercise.mjs")).exerciseProductTrash({root,wait,assert,button,flushSync,emptyRules});
 document.body.dataset.result="pass";
})().catch(e=>{document.body.dataset.result="fail";document.body.append(String(e.stack||e))});
`;
test("publication records and local uncertainty survive sibling rejection and reload",{timeout:45000},async()=>{
 const profile=await mkdtemp(join(tmpdir(),"una-publication-records-"));
 const server=await createServer({configFile:false,server:{host:"127.0.0.1",port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime","@yusufceng1z/ding-react"]},plugins:[{name:"publication-records-fixture",enforce:"pre",resolveId(id){if(id==="./auth")return "\0test-auth";if(id==="/publication-fixture.js")return "\0publication-fixture.js"},load(id){if(id==="\0publication-fixture.js")return fixture;if(id==="\0test-auth")return 'const signal=new AbortController().signal; export const authLifetime=()=>signal; export const getAccessToken=async()=>"fixture"; export const rejectSession=()=>{};'},configureServer(server){server.middlewares.use(async(req,res,next)=>{if(req.url!=="/publication-fixture")return next();res.setHeader("Content-Type","text/html; charset=utf-8");res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><body><main></main><script type="module" src="/publication-fixture.js"></script></body></html>'))})}}]});
 try{await server.listen();const {port}=server.httpServer.address();const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");const {stdout,stderr}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking",`--user-data-dir=${profile}`,"--dump-dom","--virtual-time-budget=10000",`http://127.0.0.1:${port}/publication-fixture`],{timeout:30000});assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-2000)+"\n"+stderr.slice(-2000));}finally{await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
});

const reloadFixture=String.raw`
import {publicationReceipts} from "/src/publicationReceipts.ts";
import {canReleasePublicationReceipt} from "/src/OwnProductsPage.tsx";
const key=id=>JSON.stringify([id,"store"]);
const first="10d20493-e814-4eff-96aa-000000000001",second="10d20493-e814-4eff-96aa-000000000002";
const assert=(ok,label)=>{if(!ok)throw Error(label)};
(async()=>{
 const auth=new AbortController(),a=publicationReceipts("owner-A",auth.signal);
 const row={batch_id:first,store_id:"store",product_id:"P",site_id:"MLB",requested_site_ids:["MLB"],revision:3,state:"success",done:true};
 const registered={batch_id:first,status:"registered",store_id:"store",admitted_product_ids:["P"],jobs:[row]};
 const releases=(result,product="P",sites=["MLB","MLM"],revision=3)=>canReleasePublicationReceipt(result,first,"store",product,sites,revision);
 assert(releases(registered),"actual admitted subset did not resolve");
 assert(releases(registered,"not-admitted"),"atomic registered omitted product did not resolve");
 assert(!releases({...registered,store_id:"wrong"}),"wrong store released");
 assert(!releases({...registered,status:"not_registered"}),"unregistered released");
 assert(!releases({...registered,admitted_product_ids:["P","Q"]},"Q"),"admitted missing rows released");
 assert(!releases({...registered,jobs:[{...row,state:"pending_verify"}]}),"unknown outcome released");
 const full={...row,requested_site_ids:["MLB","MLM"]};
 assert(!releases({...registered,jobs:[full]}),"omitted declared admitted site unlocked");
 assert(!releases({...registered,jobs:[full,{...row,site_id:"MLM"}]}),"inconsistent declaration unlocked");
 assert(!releases({...registered,jobs:[{...row,requested_site_ids:undefined}]}),"absent declaration unlocked");
 assert(releases({...registered,jobs:[full,{...full,site_id:"MLM",requested_site_ids:["MLM","MLB"]}]}),"legitimate complete unordered scope rejected");
 assert(!releases({...registered,jobs:[{...row,requested_site_ids:["MLB","MLB"]}]}),"duplicate declaration unlocked");

 assert(!releases(registered,"P",["MLM"]),"wrong subset released");
 assert(!releases(registered,"P",["MLB"],4),"stale revision released");
 assert(!releases(registered,"P",[]),"invalid sites released");
 assert(releases({batch_id:first,status:"sealed",jobs:[],admitted_product_ids:[]},"P",[]),"sealed malformed marker not recoverable");
 assert(!releases({batch_id:second,status:"sealed",jobs:[],admitted_product_ids:[]}),"wrong seal released");

 if(!sessionStorage.getItem("phase")){
   const free=await a.reserve([key("P"),key("Q")],first,["MLB","MLM"]);
   assert(free.length===2,"write-ahead reservation");
   // A page is closed after the fake request is sent, before any reply.
   sessionStorage.setItem("posts","1");sessionStorage.setItem("phase","reload");location.reload();return;
 }
 assert(a.get(key("P")).id===first&&a.get(key("Q")).sites.join()==="MLB,MLM","hard reload lost original batch");
 assert(a.pendingStores("P").join()==="store","no-target recovery hidden");
 const damaged=JSON.stringify(["una.publication.receipt.v1","owner-A",key("damaged")]);
 localStorage.setItem(damaged,JSON.stringify({id:first.toUpperCase(),sites:"broken"}));
 assert(a.get(key("damaged")).id===first&&!a.get(key("damaged")).sites.length,"damaged marker ID lost");
 assert((await a.reserve([key("damaged")],second,["MLB"])).length===0,"malformed marker did not block");
 localStorage.setItem(damaged,'{garbage');
 assert(a.get(key("damaged")).id===""&&(await a.reserve([key("damaged")],second,["MLB"])).length===0,"truly corrupt marker not held");
 assert((await a.reserve([key("future")],first,["MLF123"])).length===1,"future site identifier rejected");

 assert((await a.reserve([key("P")],second,["MLC"])).length===0,"sibling site re-enqueued");
 const free=await a.reserve([key("Q"),key("R")],second,["MLC"]);
 assert(free.join()===key("R"),"did not isolate unaffected product");
 assert(sessionStorage.getItem("posts")==="1","automatic replay");
 const b=publicationReceipts("owner-B",auth.signal);
 assert(!b.get(key("P")),"owner switch leaked receipt");
 assert((await b.reserve([key("P")],second,["MLM"])).length===1,"another owner blocked");
 a.drop(key("P"),second);
 assert(a.get(key("P")).id===first,"stale callback released original");
 a.drop(key("P"),first);
 assert(!a.get(key("P"))&&b.get(key("P")).id===second,"cleanup crossed owners");
 const results=await Promise.all([a.reserve([key("S")],first,["MLB"]),a.reserve([key("S")],second,["MLM"])]);
 assert(results.filter(r=>r.length).length===1,"competing submissions both admissible");
 await fetch("/receipt-fixture-result",{method:"POST",body:"pass"});
})().catch(e=>fetch("/receipt-fixture-result",{method:"POST",body:String(e.message)}));
`;

test("publication recovery survives an actual page reload and isolates account, product and batch", {timeout:45000},async()=>{
 const profile=await mkdtemp(join(tmpdir(),"una-receipt-reload-"));
 let finish;const outcome=new Promise(resolve=>{finish=resolve;});
 const server=await createServer({configFile:false,server:{host:"127.0.0.1",port:0},plugins:[{
   name:"receipt-reload-fixture",enforce:"pre",
   resolveId(id){if(id==="/receipt-fixture.js")return "\0receipt-fixture";if(id==="./auth")return "\0receipt-auth";},
   load(id){if(id==="\0receipt-fixture")return reloadFixture;if(id==="\0receipt-auth")return 'const signal=new AbortController().signal;export const authLifetime=()=>signal;export const getAccessToken=async()=> "fixture";export const rejectSession=()=>{};';},
   configureServer(server){server.middlewares.use(async(req,res,next)=>{
     if(req.url==="/receipt-fixture-result"&&req.method==="POST"){
       let body="";for await(const chunk of req)body=(body+chunk).slice(0,512);
       res.end("ok");finish(body);return;
     }
     if(req.url!=="/receipt-test")return next();
     res.setHeader("Content-Type","text/html; charset=utf-8");
     res.end(await server.transformIndexHtml(req.url,'<html><body><script type="module" src="/receipt-fixture.js"></script></body></html>'));
   });}
 }]});
 let child,ended,timer;
 try{
   await server.listen();
   const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
   child=spawn(chrome,["--headless","--no-sandbox","--disable-background-networking","--user-data-dir="+profile,"http://127.0.0.1:"+server.httpServer.address().port+"/receipt-test"],{stdio:"ignore",windowsHide:true});
   ended=once(child,"exit");
   const result=await Promise.race([outcome,ended.then(()=>{throw Error("browser exited before reload proof")}),
     new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error("timed out waiting for second page")),30000);})]);
   assert.equal(result,"pass");
 }finally{
   clearTimeout(timer);
   if(child&&child.exitCode===null&&child.signalCode===null){child.kill();await ended?.catch(()=>{});}
   await server.close();await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:100});
 }
});
