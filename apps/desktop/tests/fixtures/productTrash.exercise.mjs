import "/tests/fixtures/answerConfirmation.mjs";
import React from "react";
import OwnProductsPage,{publicationCopyPreview} from "/src/OwnProductsPage.tsx";
import { OperationFeedbackContext } from "/src/operationFeedbackContext.ts";
import { createFeedback } from "/src/operationFeedback.ts";

// Same actual React/Vite/Chrome fixture as publication history. Never fetch a real API.
export async function exerciseProductTrash({root,wait,assert,button,flushSync,emptyRules}) {
  const es={...emptyRules.rules.es,prefix_on:true,prefix:"ES"};
  const pt={...emptyRules.rules.pt,suffix_on:true,suffix:"PT"};
  const pr={...emptyRules.rules,es,pt,replace:true,title_only:true,find:"foo",with:"🟢"};
  const fieldSet={titles:{en:"foo",es:"foo vino",pt:"foo chá"},descriptions:{en:"foo",es:"foo",pt:"foo"}};
  const multi=publicationCopyPreview(fieldSet,pr,"localized",["MLB","MLM","MLC"]);
  assert(multi.length===3&&multi.find(x=>x.lang==="en").titleCount===1&&multi.find(x=>x.lang==="pt").description==="foo\nPT"&&multi.find(x=>x.lang==="es").description==="ES\nfoo","rules by language, separator, and Unicode units");
  const solo=publicationCopyPreview(fieldSet,{...pr,title_only:false},"platform_auto",["MLB","MLM"]);
  assert(solo.length===1&&solo[0].description==="🟢"&&solo[0].descriptionCount===1,"platform auto leaked localized copy");
  const overflow=publicationCopyPreview({...fieldSet,descriptions:{en:"ok",pt:"🟢".repeat(19998)}},pr,"localized",["MLB"]);
  assert(overflow.some(x=>x.lang==="pt"&&x.descriptionCount===20001),"localized description limit ignores affixes");
  const saved=new Map();
  window.addEventListener("error",e=>document.body.append(" fixture window error: "+(e.error?.stack??e.message)));
  let archived=false,revision=1;
  const writes=[];
  let delayDetail=false,completeDetail,detailSignal;
  let deferNavigation=false,pendingNavigation;
  const pageWrites=[],chartRequests=[],additions=[];let firstBatch="",releaseFixture="";
  let completeMove,completePublish,publishRequests=0;let listReads=0;let delayMove=true;
  const id="ef6581c7-4616-4330-8610-667df9802035";
  const row=()=>({id,product_number:"9007199254740993",archived,revision,title:"Cleaner 200ml",source_title:"Cleaner",
    source_platform:"example",source_site:"MLB",source_url:"",notes:"preserve",description:"",bullet_points:[],price:null,currency:null,main_image_url:null,images:[],variants:[],listing_fields:{seller_sku:"SKU",titles:{en:"Cleaner 200ml",es:"",pt:""}},
    created_at:"2026-01-01T00:00:00Z",updated_at:"2026-01-01T00:00:00Z"});
  window.fetch=async(url,options={})=>{
    const u=new URL(url,location.href);
    if(u.pathname.includes("/publication-batches/")){
      const batch_id=u.searchParams.get("batch_id");
      if(batch_id===firstBatch){
        if(releaseFixture==="access")return Response.json({code:"PUBLICATION_RECEIPT_ACCESS_UNAVAILABLE",error:"fixture private role"},{status:503});
        if(releaseFixture==="schema")return Response.json({code:"PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE",error:"fixture private table"},{status:503});
        if(releaseFixture==="not_admitted"){
          const other="different-product";
          return Response.json({batch_id,status:"registered",store_id:"fixture",admitted_product_ids:[other],jobs:["MLB","MLM"].map(site_id=>({batch_id,store_id:"fixture",product_id:other,revision,site_id,requested_site_ids:["MLB","MLM"],generation:0,done:false,state:"queued",retry:null}))});
        }
      }
      return Response.json({batch_id,status:"not_registered",admitted_product_ids:[],jobs:[]});
    }
    if(u.pathname.endsWith("/publication-batches")&&options.method==="POST"){
      const {batch_id,settings,items}=JSON.parse(options.body);
      assert(items.length===1&&items[0].product_id===id&&items[0].expected_revision===revision,"single item not queued");
      const reply=()=>Response.json({batch_id});
      if(!document.querySelector(".up-page")){
        publishRequests++;return new Promise(resolve=>{completePublish=()=>resolve(reply())});
      }
      if(settings.store_id==="extra"){
        assert(settings.site_ids.join()==="MLM"&&!settings.warranty,"sent already published site or warranty");
        additions.push(settings.site_ids[0]);
      }else{
        assert(settings.rules_revision===1&&settings.stock_override===0&&settings.brand_override==="TestBrand"&&!settings.rules,"wrong temporary overrides");
        assert(settings.warranty?.type==="seller"&&settings.warranty.days===90,"warranty not queued");
        assert(items[0].chart?.id==="67"&&items[0].chart.rows.single==="67:1","manual chart missing");
        firstBatch=batch_id;pageWrites.push([settings.store_id,...settings.site_ids]);
      }
      return reply();
    }
    if(u.pathname.endsWith("/size-charts")){
      const data=JSON.parse(options.body);
      chartRequests.push(data);
      if(data.create?.name==="Unknown")return Response.json({error:"unknown"},{status:503});
      assert(data.store_id==="fixture"&&data.brand_override==="TestBrand"&&data.sites.join()==="MLB","chart scope");
      return Response.json({domain:"PANTS",headers:[],limit:5,created:data.create?"89":undefined,
        fields:[{id:"SIZE",tags:["main_attribute_candidate"],value_type:"string"},{id:"FILTRABLE_SIZE",tags:["multivalued"],value_type:"list",values:[{id:"10",name:"S"},{id:"11",name:"M"},{id:"12",name:"L"}]}],
        charts:[{id:"67",names:{CBT:"Pants"},type:"SPECIFIC",main_attribute_id:"SIZE",measure_type:"BODY_MEASURE",
          attributes:[],rows:[{id:"67:1",sites:["MLB","MLM"],attributes:[{id:"SIZE",values:[{name:"M"}]},{id:"FILTRABLE_SIZE",values:[{id:"10",name:"S"},{name:"M"}]}]}]}]});
    }
    if(u.pathname==="/api/v1/account/publication-rules"){
      const shop=u.searchParams.get("store_id");
      if(options.method==="PUT"){
        const data=JSON.parse(options.body);
        assert(shop==="fixture"&&data.revision===0&&data.rules.title.prefix==="Fresh"&&!options.body.includes("TestBrand"),"incorrect persistent settings");
        saved.set(shop,{...data,revision:1});
      }
      return Response.json(saved.get(shop)??emptyRules);
    }
    if(u.pathname==="/api/v1/products" && options.method==="GET"){
      listReads++;const visible=(u.searchParams.get("view")==="trash")===archived;
      return Response.json({items:visible?[row()]:[],total:visible?1:0});
    }
    if(u.pathname==="/api/v1/products/"+id && options.method==="GET"){
      if(delayDetail)return new Promise(resolve=>{detailSignal=options.signal;completeDetail=()=>resolve(Response.json(row()));});
      return Response.json(row());
    }
    if(u.pathname==="/api/v1/products/lifecycle" && options.method==="POST"){
      const b=JSON.parse(options.body);
      assert(b.products.length===1&&b.products[0].id===id&&b.products[0].expected_revision===revision,"wrong product or revision");
      writes.push(b.action);
      if(delayMove)return new Promise(resolve=>{completeMove=(ok)=>{
        delayMove=false;if(!ok){resolve(Response.json({error:"fixture unknown"},{status:503}));return;}
        archived=b.action==="archive";revision++;resolve(Response.json({changed:1}));
      }});
      archived=b.action==="archive";revision++;return Response.json({changed:1});
    }
    if(u.pathname==="/api/v1/products/"+id+"/publication"){
      if(options.method==="GET")return Response.json({targets:[
        {store_id:"fixture",store_name:"Test",site_id:"MLB",listing_type_id:"gold_pro"},
        {store_id:"fixture",store_name:"Test",site_id:"MLM",listing_type_id:"gold_pro"},
        {store_id:"extra",store_name:"Extra",site_id:"MLB",state:"success"},
        {store_id:"extra",store_name:"Extra",site_id:"MLM",listing_type_id:"gold_pro"},
        {store_id:"second",store_name:"Other",site_id:"MLB",listing_type_id:"gold_pro",state:"pending_verify"},
        {store_id:"second",store_name:"Other",site_id:"MLC",listing_type_id:"gold_pro",state:"pending_verify"}
      ],records:[]});
      const body=JSON.parse(options.body);
      assert(body.verify&&body.store_id==="second"&&body.site_id==="MLC"&&!body.site_ids,"direct create sent or wrong readback destination");
      return Response.json({site_id:"MLC",state:"success",variants:[],pending:[]});
    }
    throw Error("unexpected product test request: "+u.pathname);
  };
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:createFeedback(()=>{})},React.createElement(OwnProductsPage,{onRegisterSave:()=>{},onRequestLeave:(f,dirty)=>{if(deferNavigation){pendingNavigation={f,dirty};return;}f();}}))));
  const tile=()=>document.querySelector('[aria-label="打开产品箱商品 Cleaner 200ml"]');
  await wait(()=>tile(),"active product tile missing");
  assert(document.body.textContent.includes("产品编号 9007199254740993"),"missing number");
  flushSync(()=>tile().click());
  const notes=()=>[...document.querySelectorAll("textarea")].find(t=>t.value==="preserve");
  await wait(()=>notes()&&button("准备刊登"),"active editable details missing");
  let confirm=false;window.answerConfirmation=()=>confirm;
  flushSync(()=>document.querySelector('[aria-label="选择 Cleaner 200ml"]').click());
  await wait(()=>button("移入回收站（1）"),"no batch archive action");
  flushSync(()=>button("上传（1）").click());
  flushSync(()=>button("返回产品库").click());
  assert(document.querySelector('[aria-label="选择 Cleaner 200ml"]').checked&&!pageWrites.length,"cancel lost selection or wrote");
  flushSync(()=>button("上传（1）").click());
  const storeSelect=()=>document.querySelector('.up-page select[aria-label="选择店铺"]');
  await wait(()=>storeSelect()?.options.length===4,"UP product stores missing");
  assert(!document.querySelector("dialog[open]")&&document.querySelector(".up-page").textContent.includes("9007199254740993"),"expected page with exact product number");
  const choose=id=>flushSync(()=>{storeSelect().value=id;storeSelect().dispatchEvent(new Event("change",{bubbles:true}));});
  const sites=()=>[...document.querySelectorAll(".up-targets input[type=checkbox]")];
  assert(!publishRequests && !button("确认上传"),"opening UP selected a target or submitted");
  choose("fixture");
  assert(sites().length===3&&!sites().some(s=>s.checked),"store switch auto-selected sites");
  flushSync(()=>sites()[0].click());
  assert(sites().every(s=>s.checked)&&button("确认上传")&&!publishRequests,"multi-site allowed a partial write");
  choose("second");
  assert(document.body.textContent.includes("已取消新店铺不可用的站点"),"incompatible destination not reported");
  assert(sites()[1].checked&&!sites()[2].checked,"shared site was lost or extra site silently added");
  await wait(()=>button("读取官方结果"),"UP did not show verification");
  choose("fixture");
  assert(sites()[1].checked&&!sites()[2].checked&&!publishRequests,"unexpected restored selection or write");
  assert(!pageWrites.length,"selection dispatched a create");
  const field=label=>document.querySelector('.up-rules input[aria-label="'+label+'"]');
  const type=(label,value)=>flushSync(()=>{
    const el=field(label)??document.querySelector('.up-charts input[aria-label="'+label+'"]');
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(el,value);
    el.dispatchEvent(new Event("input",{bubbles:true}));
  });
  await wait(()=>field("标题前缀"),"rules not read");
  for(const el of [...document.querySelectorAll(".up-rules input[type=checkbox]")].slice(0,3))flushSync(()=>el.click());
  type("每个变体库存","0");type("替换品牌","TestBrand");type("标题前缀","🟢".repeat(50));
  assert(document.body.textContent.includes("64/60")&&document.body.textContent.includes("超过 ERP 预检上限")&&button("确认上传").disabled,"Unicode cap not applied");
  type("标题前缀","Fresh");
  assert(button("确认上传").disabled&&!button("保存店铺规则").disabled,"unsaved rules accepted");
  choose("second");
  await wait(()=>field("标题前缀")?.value==="","title leaked");
  assert(field("每个变体库存").value==="0"&&field("替换品牌").value==="TestBrand","round settings lost");
  choose("fixture");
  assert(field("标题前缀").value==="Fresh","draft lost");
  flushSync(()=>button("保存店铺规则").click());
  await wait(()=>saved.size===1&&button("保存店铺规则").disabled&&!storeSelect().disabled,"store save missing");
  flushSync(()=>button("重新读取规则").click());
  await wait(()=>field("标题前缀")?.value==="Fresh"&&document.body.textContent.includes("Fresh Cleaner 200ml"),"saved title not restored");
  flushSync(()=>document.querySelector('.up-queue input[value="platform_auto"]').click());
  const chartField=label=>document.querySelector('.up-charts select[aria-label="'+label+'"]');
  const pick=(label,value)=>flushSync(()=>{const el=chartField(label);el.value=value;el.dispatchEvent(new Event("change",{bubbles:true}));});
  assert(!chartRequests.length,"auto sync");
  flushSync(()=>button("同步店铺尺码表").click());
  await wait(()=>chartField("查看尺码表"),"sync missing");
  assert(!chartField("查看尺码表").value,"auto chart");
  pick("查看尺码表","67");
  assert(!chartField("尺码行 SKU")&&document.querySelector(".up-chart-scroll").textContent.includes("67:1"),"preview selected");
  assert(document.querySelector(".up-chart-scroll").textContent.includes("FILTRABLE_SIZE S / M"),"missing equivalent sizes");
  flushSync(()=>button("复制新建").click());
  type("尺码表名称","New");
  const equivalents=chartField("FILTRABLE_SIZE 1");
  assert(equivalents.multiple&&Array.from(equivalents.selectedOptions,o=>o.value).join()==="10,11","copy lost equivalences");
  flushSync(()=>{
    equivalents.options[2].selected=true;
    equivalents.dispatchEvent(new Event("change",{bubbles:true}));
  });
  flushSync(()=>button("上传到店铺").click());
  assert(chartRequests.length===1,"cancel wrote chart");
  confirm=true;
  flushSync(()=>button("上传到店铺").click());
  await wait(()=>document.body.textContent.includes("编号 89"),"upload missing");
  confirm=false;
  const copy=chartRequests[1].create;
  assert(copy.name==="New"&&copy.rows[0].SIZE==="M"&&copy.rows[0].FILTRABLE_SIZE.join()==="10,11,12"&&!JSON.stringify(copy).includes("67"),"copy leaked IDs");
  flushSync(()=>button("新建尺码表").click());
  assert(!chartField("主尺码").value,"new inherited chart");
  type("尺码表名称","Unknown");
  pick("主尺码","SIZE");pick("测量方式","BODY_MEASURE");type("SIZE 1","S");
  confirm=true;
  flushSync(()=>button("上传到店铺").click());
  await wait(()=>document.body.textContent.includes("上传结果待核实"),"unknown write lost");
  confirm=false;
  assert(button("上传到店铺").disabled&&chartRequests.length===3,"unknown upload replay");
  flushSync(()=>button("同步店铺尺码表").click());
  await wait(()=>!storeSelect().disabled&&chartRequests.length===4,"manual reconciliation missing");
  flushSync(()=>button("取消新建").click());
  pick("查看尺码表","67");
  flushSync(()=>button("使用此表").click());
  assert(!chartField("尺码行 SKU").value&&button("确认上传").disabled,"auto row");
  pick("尺码行 SKU","67:1");
  const warranty=()=>[...document.querySelectorAll("select")].find(el=>el.options[0]?.text==="由平台决定");
  const setWarranty=value=>flushSync(()=>{warranty().value=value;warranty().dispatchEvent(new Event("change",{bubbles:true}));});
  setWarranty("seller");
  assert(button("确认上传").disabled,"missing warranty duration accepted");
  const days=[...document.querySelectorAll("label")].find(el=>el.textContent==="保修天数").querySelector("input");
  const setDays=value=>flushSync(()=>{Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(days,value);days.dispatchEvent(new Event("input",{bubbles:true}));});
  setDays("36501");assert(button("确认上传").disabled,"over-limit warranty accepted");
  setDays("36500");assert(!button("确认上传").disabled,"upper-bound warranty rejected");
  setDays("90");
  choose("second");
  assert(!chartField("查看尺码表"),"cross-store selection");
  choose("fixture");
  assert(chartField("尺码行 SKU").value==="67:1"&&chartRequests.length===4,"lost selection");
  flushSync(()=>sites()[2].click());
  flushSync(()=>button("确认上传").click());
  await wait(()=>document.querySelector(".up-page")?.textContent.includes("已提交后台"),"queue receipt missing");
  assert(JSON.stringify(pageWrites)==='[["fixture","MLB","MLM"]]'&&!button("确认上传"),"wrong destination or duplicate write enabled");
  flushSync(()=>sites()[2].click());
  assert(document.body.textContent.includes("已提交后台")&&!button("确认上传"),"queued destination lost");
  flushSync(()=>sites()[2].click());
  assert(document.body.textContent.includes("已提交后台")&&pageWrites.length===1,"receipt lost or resent");
  choose("second");
  assert(button("读取官方结果")&&!document.querySelector(".up-page").textContent.includes("已提交后台"),"receipt leaked across stores");
  flushSync(()=>sites()[1].click());
  flushSync(()=>sites()[2].click());
  flushSync(()=>sites()[1].click());
  await wait(()=>button("读取官方结果")&&!button("读取官方结果").disabled,"verify action missing");
  flushSync(()=>button("读取官方结果").click());
  await wait(()=>document.querySelector(".up-page")?.textContent.includes("智利 · 刊登成功"),"single-site verification was rejected for a multi-site selection");
  choose("fixture");
  assert(!button("确认上传")&&pageWrites.length===1,"same-store retry enabled");
  choose("extra");
  setWarranty("");
  assert(sites().length===1&&!sites()[0].checked,"already listed site selected");
  flushSync(()=>sites()[0].click());
  await wait(()=>button("确认上传")&&!button("确认上传").disabled,"new destination blocked");
  flushSync(()=>button("确认上传").click());
  await wait(()=>additions.length===1&&!button("确认上传"),"new destination not recorded");
  confirm=false;
  const readsBeforeClose=listReads;
  flushSync(()=>button("返回产品库").click());
  await wait(()=>listReads>readsBeforeClose&&!button("移入回收站（1）"),"publication refresh missing");
  await wait(()=>!document.querySelector(".up-page")&&button("准备刊登")&&!button("准备刊登").disabled&&!document.querySelector('[aria-label="选择 Cleaner 200ml"]').disabled,"UP close failed");
  if(!document.querySelector('[aria-label="选择 Cleaner 200ml"]').checked)flushSync(()=>document.querySelector('[aria-label="选择 Cleaner 200ml"]').click());
  flushSync(()=>button("移入回收站（1）").click());
  await new Promise(resolve=>setTimeout(resolve,0));
  assert(writes.length===0,"cancelled archive wrote a product");
  confirm=true;
  // A pending publish confirmation must also close the other direction.
  flushSync(()=>button("准备刊登").click());
  await wait(()=>button("确认刊登"),"publish dialog missing");
  const strategy=[...document.querySelectorAll("select")].find(s=>Array.from(s.options).some(o=>o.value==="localized"));
  flushSync(()=>{strategy.value="platform_auto";strategy.dispatchEvent(new Event("change",{bubbles:true}))});
  assert(button("确认刊登").disabled,"reopening the editor dropped the unverified batch");
  releaseFixture="access";
  flushSync(()=>button("刷新目标").click());
  await wait(()=>document.body.textContent.includes("请联系管理员检查服务配置"),"service access diagnostic missing");
  assert(button("确认刊登").disabled&&!document.body.textContent.includes("fixture private role")&&!publishRequests,"access failure unlocked or exposed raw details");
  releaseFixture="schema";
  flushSync(()=>button("刷新目标").click());
  await wait(()=>document.body.textContent.includes("核对统一升级"),"schema diagnostic missing");
  assert(button("确认刊登").disabled&&!document.body.textContent.includes("fixture private table")&&!publishRequests,"schema failure unlocked or exposed raw details");
  releaseFixture="not_admitted";
  flushSync(()=>button("刷新目标").click());
  await wait(()=>button("确认刊登")&&!button("确认刊登").disabled&&document.body.textContent.includes("本商品未被该批次准入"),"complete exact batch excluded product but failed to explain or release");
  assert(!publishRequests,"not-admitted receipt automatically reposted");
  flushSync(()=>button("确认刊登").click());
  await wait(()=>completePublish,"mock publish request not dispatched");
  assert(button("移入回收站（1）").disabled,"archive open while publish pending");
  flushSync(()=>button("移入回收站（1）").click());assert(writes.length===0,"publication/archival overlap");
  completePublish();
  await wait(()=>!button("移入回收站（1）").disabled,"archive did not reopen");
  // Capture an older refresh intent, then resume it during a new mutation.
  // The real App's dirty-discard path treats only a false return as rejection.
  deferNavigation=true;flushSync(()=>button("重新加载").click());
  assert(pendingNavigation&&pendingNavigation.dirty===false,"refresh did not use shared leave guard");
  deferNavigation=false;

  flushSync(()=>button("移入回收站（1）").click());
  await wait(()=>completeMove&&button("移入回收站（1）").disabled,"delayed archive not locked");
  assert(notes().disabled&&tile().disabled&&document.querySelector('input[aria-label="搜索产品箱"]').readOnly,"mutable editor/list controls active during archive");
  for(const select of document.querySelectorAll(".product-list-filters select"))assert(select.disabled,"filter active during archive");
  assert([...document.querySelectorAll("button")].every(b=>!["确认刊登","读取官方结果","刷新目标"].includes(b.textContent)||b.disabled),"publication active during archive");
  const before=listReads;
  assert(pendingNavigation.f()===false,"blocked deferred refresh was reported as successful navigation");
  flushSync(()=>tile().click());
  flushSync(()=>button("移入回收站（1）").click());
  assert(writes.length===1&&publishRequests===1&&listReads===before,"pending request allowed navigation or dispatch");
  const input=notes();input.focus();assert(document.activeElement!==input,"archiving editor accepted focus");
  completeMove(false);
  await wait(()=>button("重新加载核实回收站"),"unknown outcome lost readback gate");
  assert(notes()?.value==="preserve"&&tile()&&listReads===before,"unknown outcome discarded editor/list state");
  assert(button("移入回收站（1）").disabled,"unknown result enabled replay");
  flushSync(()=>button("重新加载核实回收站").click());
  await wait(()=>notes()&&!notes().disabled&&tile(),"explicit readback did not restore editor");
  flushSync(()=>document.querySelector('[aria-label="选择 Cleaner 200ml"]').click());
  await wait(()=>button("移入回收站（1）")&&!button("移入回收站（1）").disabled,"archive not available after readback");
  flushSync(()=>button("移入回收站（1）").click());
  await wait(()=>!tile()&&document.body.textContent.includes("已移入回收站：1 件"),"archive failed");
  const view=[...document.querySelectorAll("select")].find(s=>Array.from(s.options).some(o=>o.value==="trash"));
  flushSync(()=>{view.value="trash";view.dispatchEvent(new Event("change",{bubbles:true}))});
  await wait(()=>tile(),"trash row missing");
  flushSync(()=>tile().click());
  await wait(()=>button("恢复原商品"),"archive detail editable or unavailable");
  assert(!button("准备刊登"),"archive exposed publish action");
  flushSync(()=>button("恢复原商品").click());
  await wait(()=>!tile()&&document.body.textContent.includes("已恢复：1 件"),"restore failed");
  assert(!archived && writes.join(",")==="archive,archive,restore","unexpected repeated or missing write");
  // A slow detail read is cancelled when changing library view. With no
  // selected product, it must not leave the entire batch toolbar disabled.
  const selectView=value=>flushSync(()=>{view.value=value;view.dispatchEvent(new Event("change",{bubbles:true}))});
  selectView("active");
  const checkbox=()=>document.querySelector('[aria-label="选择 Cleaner 200ml"]');
  await wait(()=>tile()&&checkbox()&&!checkbox().disabled,"restored row unavailable");
  delayDetail=true;flushSync(()=>tile().click());
  await wait(()=>completeDetail&&checkbox()?.disabled,"pending detail did not block archive");
  selectView("trash");
  await wait(()=>detailSignal?.aborted&&!tile(),"view change did not cancel old detail");
  selectView("active");
  await wait(()=>tile()&&checkbox()&&!checkbox().disabled,"cancelled detail kept archive busy");
  completeDetail();
  await new Promise(resolve=>setTimeout(resolve,20));
  assert(!notes()&&!checkbox().disabled,"stale detail revived selection or archive lock");
  flushSync(()=>checkbox().click());
  await wait(()=>button("移入回收站（1）")&&!button("移入回收站（1）").disabled,"batch operation did not re-open");
  assert(writes.join(",")==="archive,archive,restore","cancelled read triggered an unexpected write");


  const products=["Alpha","Beta","Gamma","Delta"].map((title,i)=>({...row(),id:"item"+i,title,revision:i+1}));
  const sent=[];
  let releaseFirst,picturePosts=0,settlePicture,settleChecks,holdChecks=false;
  window.fetch=async(url,opt={})=>{
    const path=new URL(url,location.href).pathname;
    if(path==="/api/v1/products")return Response.json({items:products,total:4});
    if(path.endsWith("/publication-rules"))return Response.json(emptyRules);
    if(path.endsWith("/publication-batches")){
      const b=JSON.parse(opt.body);
      sent.push(b);
      return new Promise(resolve=>{releaseFirst=()=>resolve(Response.json({batch_id:b.batch_id,busy:1},{status:201}));});
    }
    const current=products.find(p=>path.includes("/products/"+p.id));
    if(!current)throw Error("unexpected batch request "+path);
    const changed=current.id==="item3";
    const product_revision=changed?current.revision+1:current.revision;
    if(path.endsWith("/publication/pictures")){
      const data=JSON.parse(opt.body);
      assert(current.id==="item0"&&opt.method==="POST"&&data.grant_id==="batch-picture"&&data.expected_revision===current.revision,"wrong batch image scope");
      picturePosts++;
      return new Promise(resolve=>{settlePicture=()=>resolve(Response.json({ready:false,more:true}));});
    }
    if(!path.endsWith("/publication"))return Response.json({...current,revision:product_revision});
    if(opt.method==="GET"){
      const result={product_revision,picture_targets:changed?[{id:"stale",store_id:"fixture",store_name:"Test",site_id:"MLB",pending:false}]:current.id==="item0"?[{id:"batch-picture",store_id:"fixture",store_name:"Test",site_id:"MLM",pending:false,remaining:2-picturePosts}]:[],targets:(current.id==="item0"?["MLB"]:["MLM","MLB"]).map(site_id=>({site_id,store_id:"fixture",store_name:"Test"}))};
      if(current.id==="item0"&&holdChecks)return new Promise(resolve=>{settleChecks=()=>resolve(Response.json(result));});
      return Response.json(result);
    }
    throw Error("client issued a product POST");
  };
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:createFeedback(()=>{})},React.createElement(OwnProductsPage,{key:"batch",onRegisterSave:()=>{},onRequestLeave:f=>f()}))));
  const selectProduct=name=>document.querySelector('[aria-label="选择 '+name+'"]');
  await wait(()=>selectProduct("Gamma")&&!selectProduct("Gamma").disabled,"missing batch product list");
  for(const p of products)flushSync(()=>selectProduct(p.title).click());
  flushSync(()=>button("上传（4）").click());
  await wait(()=>storeSelect()?.options.length===2,"batch destinations missing");
  const queueRows=document.querySelectorAll(".up-queue nav button");
  assert(queueRows[3].textContent.includes("版本变化"),"stale batch revision not flagged");
  flushSync(()=>queueRows[3].click());
  await wait(()=>document.body.textContent.includes("商品版本已变化"),"stale detail not blocked");
  assert(!document.body.textContent.includes("上传已审批图片"),"stale snapshot allowed new upload");
  flushSync(()=>queueRows[0].click());
  await wait(()=>storeSelect()?.options.length===2,"valid destinations lost after stale detail");
  const batchPicture=()=>[...document.querySelectorAll(".up-queue button")].find(b=>b.textContent.includes("上传已审批图片"));
  await wait(()=>batchPicture()&&!batchPicture().disabled,"valid batch picture grant missing");
  flushSync(()=>batchPicture().click());
  await wait(()=>settlePicture&&button("停止后续上传"),"batch picture not dispatched");
  flushSync(()=>button("停止后续上传").click());
  holdChecks=true;settlePicture();
  await wait(()=>settleChecks,"batch checks were not refreshed after stopping");
  assert(picturePosts===1&&(!batchPicture()||batchPicture().disabled),"old batch grant remained writable during readback");
  assert(!button("确认批量刊登")||button("确认批量刊登").disabled,"old batch targets remained writable during readback");
  holdChecks=false;settleChecks();
  await wait(()=>batchPicture()&&!batchPicture().disabled,"new batch checks did not restore eligible picture");
  assert(picturePosts===1&&sent.length===0,"batch continued without explicit confirmation");
  choose("fixture");
  assert(sites().length===3,"first product hid destination");
  flushSync(()=>sites()[0].click());
  await wait(()=>button("保存店铺规则")&&button("确认批量刊登"),"missing batch confirmation");
  flushSync(()=>document.querySelector('.up-queue input[value="platform_auto"]').click());
  confirm=false;
  flushSync(()=>button("确认批量刊登").click());
  await wait(()=>releaseFirst,"missing first request");
  assert(storeSelect().disabled&&button("返回产品库").disabled&&sent.length===1,"batch not locked");
  releaseFirst();
  await wait(()=>document.body.textContent.includes("已提交后台"),"batch not accepted");
  assert(document.body.textContent.includes("已跳过 1 件"),"missing busy product count");
  assert(sent.length===1&&sent[0].settings.store_id==="fixture"&&sent[0].settings.site_ids.join()==="MLB,MLM"&&sent[0].items.length===3&&products.slice(0,3).every((p,i)=>sent[0].items[i].product_id===p.id&&sent[0].items[i].expected_revision===p.revision),"wrong batch "+JSON.stringify(sent));
  assert(!button("确认批量刊登")&&!button("返回产品库").disabled,"batch still locked");
  flushSync(()=>sites()[2].click());
  assert(!button("确认批量刊登"),"submitted destination became writable after changing selection");

}
