import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { getSiteTitleMode, setSiteTitleMode, subscribeSiteTitleMode } from "../src/titleModePreference.ts";
import { moveGalleryImage, removeDuplicateGalleryLinks, renameVariantAttribute, toggleVariantImage, planSecondaryImageReuse } from "../src/editorUx.ts";
import { workbenchGridTemplateColumns } from "../src/workbenchSplitLayout.ts";
import { formatOwnProductAddedAt, getBeijingDate, resolveOwnProductDateRange, shiftCalendarDate } from "../src/productDateFilters.ts";

test("gallery reordering retains links and renormalizes the main image",()=>{
  const original=[
    {url:"https://cdn.example/a.jpg",type:"main"},
    {url:"https://cdn.example/b.jpg",type:"additional"},
    {url:"https://cdn.example/c.jpg",type:"additional"},
  ];
  const moved=moveGalleryImage(original,2,0);
  assert.deepEqual(moved.map(x=>x.url),[original[2].url,original[0].url,original[1].url]);
  assert.deepEqual(moved.map(x=>x.type),["main","additional","additional"]);
  assert.deepEqual(original.map(x=>x.type),["main","additional","additional"]);
});

test("deduplicate only identical gallery URLs and preserve variants/colors",()=>{
  const original=[
    {url:"https://cdn.example/gray.jpg",type:"main"},
    {url:"https://cdn.example/pink.jpg",type:"additional"},
    {url:"https://cdn.example/gray.jpg ",type:"additional"},
    {url:"https://cdn.example/pink2.jpg",type:"additional"},
    {url:"",type:"additional"},
    {url:"",type:"additional"},
  ];
  const result=removeDuplicateGalleryLinks(original);
  assert.deepEqual(result.map(x=>x.url),[
    "https://cdn.example/gray.jpg",
    "https://cdn.example/pink.jpg",
    "https://cdn.example/pink2.jpg",
    "",
    "",
  ]);
  assert.deepEqual(result.map(x=>x.type),["main","additional","additional","additional","additional"]);
  assert.equal(original.length,6);
});

test("variant image checkbox toggles only the selected variant's URLs",()=>{
  const gray=["https://cdn.example/gray.jpg"];
  const pink=["https://cdn.example/pink.jpg"];
  const updated=toggleVariantImage(gray,pink[0],true);
  assert.deepEqual(updated,[gray[0],pink[0]]);
  assert.deepEqual(toggleVariantImage(updated,pink[0],true),updated);
  assert.deepEqual(toggleVariantImage(updated,gray[0],false),pink);
  assert.deepEqual(gray,["https://cdn.example/gray.jpg"]);
});

test("editing a variant attribute name never clobbers another attribute",()=>{
  const original={Color:"Gray",Size:"A"};
  assert.deepEqual(renameVariantAttribute(original,"Color","Colour"),{Colour:"Gray",Size:"A"});
  assert.deepEqual(renameVariantAttribute(original,"Color","Size"),original);
  assert.deepEqual(original,{Color:"Gray",Size:"A"});
});

test("gallery can move an image directly to any position without mutating the source",()=>{
  const original=[
    {url:"https://cdn.example/1.jpg",type:"main"},
    {url:"https://cdn.example/2.jpg",type:"additional"},
    {url:"https://cdn.example/3.jpg",type:"additional"},
    {url:"https://cdn.example/4.jpg",type:"additional"},
  ];
  const moved=moveGalleryImage(original,1,3);
  assert.deepEqual(moved.map(x=>x.url),[original[0].url,original[2].url,original[3].url,original[1].url]);
  assert.deepEqual(moved.map(x=>x.type),["main","additional","additional","additional"]);
  assert.deepEqual(moveGalleryImage(original,2,2),original);
  assert.equal(moveGalleryImage(original,NaN,0),original);
  assert.equal(moveGalleryImage(original,0,1.5),original);
  assert.deepEqual(original.map(x=>x.url),[
    "https://cdn.example/1.jpg","https://cdn.example/2.jpg",
    "https://cdn.example/3.jpg","https://cdn.example/4.jpg",
  ]);
});

test("site title preference defaults safely, persists, survives a failed write, and syncs across windows",t=>{
  const key="una-seller:site-title-mode:v1";
  const values=new Map();
  let failRead=false,failWrite=false;
  const browser=new EventTarget();
  browser.localStorage={
    getItem(k){if(failRead)throw new Error("blocked");return values.get(k)??null;},
    setItem(k,v){if(failWrite)throw new Error("quota");values.set(k,v);},
  };
  const previous=Object.getOwnPropertyDescriptor(globalThis,"window");
  Object.defineProperty(globalThis,"window",{configurable:true,value:browser});
  let unsubscribe=()=>{};
  t.after(()=>{
    unsubscribe();
    if(previous)Object.defineProperty(globalThis,"window",previous);
    else delete globalThis.window;
  });
  assert.equal(getSiteTitleMode(),"localized");
  values.set(key,"invalid");
  assert.equal(getSiteTitleMode(),"localized");
  const observed=[];
  unsubscribe=subscribeSiteTitleMode(()=>observed.push(getSiteTitleMode()));
  setSiteTitleMode("platform_auto");
  assert.equal(values.get(key),"platform_auto");
  assert.deepEqual(observed,["platform_auto"]);
  failWrite=true;
  setSiteTitleMode("localized");
  assert.equal(values.get(key),"platform_auto");
  assert.equal(getSiteTitleMode(),"localized");
  failRead=true;
  assert.equal(getSiteTitleMode(),"localized");
  failRead=false;
  failWrite=false;
  const dispatchStorage=(changedKey,storageArea=browser.localStorage)=>{
    const event=new Event("storage");
    Object.defineProperties(event,{key:{value:changedKey},storageArea:{value:storageArea}});
    browser.dispatchEvent(event);
  };
  dispatchStorage("unrelated");
  assert.deepEqual(observed,["platform_auto","localized"]);
  dispatchStorage(key);
  assert.equal(getSiteTitleMode(),"platform_auto");
  assert.deepEqual(observed,["platform_auto","localized","platform_auto"]);
  values.delete(key);
  dispatchStorage(null);
  assert.equal(getSiteTitleMode(),"localized");
  unsubscribe();
  setSiteTitleMode("platform_auto");
  assert.deepEqual(observed,["platform_auto","localized","platform_auto","localized"]);
  setSiteTitleMode("localized");
});

test("auto mode binds both editors to English without language tabs; localized mode retains all languages",()=>{
  const source=readFileSync(new URL("../src/ListingFieldsEditor.tsx",import.meta.url),"utf8");
  const auto=source.slice(source.indexOf('<fieldset key="platform-auto-title"'),
    source.indexOf('<fieldset key="localized-title-description"'));
  const title=auto.indexOf('{renderTitle("en",');
  const desc=auto.indexOf('<fieldset key="platform-auto-description"');
  assert.ok(title>=0 && desc>title);
  assert.ok(auto.indexOf('{renderDescription("en")}')>desc);
  assert.doesNotMatch(auto,/\{languageTabs\}|render(?:Title|Description)\(activeLanguage/);
  assert.match(source,/key=\{siteTitleMode\+":"\+lang\}/);
  assert.match(source,/key=\{siteTitleMode\+":description:"\+lang\}/);
  assert.match(source,/renderTitle\(activeLanguage,selectedLanguage.full\)/);
  assert.match(source,/renderDescription\(activeLanguage\)/);
  assert.match(source,/englishOnly=\{platformAuto\}/);
  assert.match(source,/if\(platformAuto&&lang!=="en"\)return/);
});

test("AI copy UI hides regional candidates and translation in English-only mode",()=>{
  const source=readFileSync(new URL("../src/AICopyPanel.tsx",import.meta.url),"utf8");
  assert.match(source,/const language = englishOnly \? "en" : selectedLanguage/);
  assert.match(source,/englishOnly && operation === "translate"/);
  assert.match(source,/!englishOnly && <div className="listing-language-tabs"/);
  assert.match(source,/!englishOnly && <button[^>]+!savedEnglish\.trim\(\)/);
  assert.match(source,/!englishOnly && language !== "en" && regional/);
});

test("workbench keeps one editable selling-points area at the bottom of the basic tab and preserves historical descriptions",()=>{
  const source=readFileSync(new URL("../src/ListingFieldsEditor.tsx",import.meta.url),"utf8");
  assert.doesNotMatch(source,/卖点与分类属性|采购成本（人民币 CNY）/);
  assert.doesNotMatch(source,/目标净收益/);
  assert.match(source,/目标净回款（USD）/);
  assert.match(source,/<legend>附加属性<\/legend>/);
  assert.equal((source.match(/<legend>商品卖点<\/legend>/g)||[]).length,1);
  assert.equal((source.match(/value=\{\(value\.bullet_points\?\?\[\]\)\.join/g)||[]).length,1);
  const basicPanel=source.slice(source.indexOf('<div id="listing-basic-panel"'),source.indexOf('<div id="listing-images-panel"'));
  assert.ok(basicPanel.indexOf("<legend>商品卖点</legend>")>basicPanel.indexOf("<legend>附加属性</legend>"));
  assert.match(source,/set\("bullet_points",points\)/);
  const own=readFileSync(new URL("../src/OwnProductsPage.tsx",import.meta.url),"utf8");
  assert.match(own,/const \[selected,setSelected\]=useState<string\|null>\(null\)/);
  assert.match(own,/setSelected\(prev=>page\.items\.some\(p=>p\.id===prev\)\?prev:null\)/);
  assert.match(own,/if\(!selected\)\{setProduct\(null\)/);
  assert.doesNotMatch(own,/旧版商品描述（历史参考，非默认刊登）/);
  assert.match(own,/legacyDescriptionOversize&&<details/);
  assert.match(own,/清空超长历史描述/);
  assert.match(own,/window\.confirm\("确认清空超长历史描述/);
  assert.match(own,/description:p\.description/);
  assert.match(own,/updateOwnProduct\(product\.id,\{\.\.\.fields,revision:product\.revision\}/);
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  assert.match(app,/<SourceProductMaterials key=\{product\.id\} description=\{product\.description\} points=\{product\.bullet_points\}/);
});

test("package fields are the single editor source for official PACKAGE_* attributes",()=>{
  const editor=readFileSync(new URL("../src/ListingFieldsEditor.tsx",import.meta.url),"utf8");
  const form=readFileSync(new URL("../src/CategoryAttributesForm.tsx",import.meta.url),"utf8");
  assert.match(editor,/PACKAGE_WEIGHT/);
  assert.match(editor,/managedAttributeIDs=\{PACKAGE_ATTRIBUTE_IDS\}/);
  assert.match(editor,/values=\{\(value\.category_attributes \?\? \[\]\)\.filter\(field=>!isPackageAttribute\(field\.id\)\)\}/);
  assert.match(editor,/这里是包装数据的唯一输入入口/);
  assert.match(editor,/packageRequired/);
  assert.match(form,/managedAttributeIDs\?: readonly string\[\]/);
  assert.match(form,/!managed\.has\(rule\.id\)/);
});

test("dirty workbench navigation offers save, discard, cancel, and intercepts Tauri close",()=>{
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  const draft=readFileSync(new URL("../src/WorkingDraftEditor.tsx",import.meta.url),"utf8");
  const own=readFileSync(new URL("../src/OwnProductsPage.tsx",import.meta.url),"utf8");
  assert.match(app,/onCloseRequested/);
  assert.match(app,/aria-modal="true"/);
  assert.match(app,/保存并继续/);
  assert.match(app,/放弃修改/);
  assert.match(app,/>取消<\/button>/);
  assert.match(app,/currentWindow\.destroy\(\)/);
  assert.match(app,/if \(!afterGuard && draftDirtyRef\.current\)/);
  assert.match(app,/registerInboxSave/);
  assert.match(app,/registerOwnSave/);
  assert.match(app,/registerGroupSave/);
  assert.match(app,/workspaceTab === "groups" && state\.groupDirty/);
  const leaveFinish=app.slice(app.indexOf("const finishPendingLeave"),app.indexOf("const cancelPendingLeave"));
  assert.match(leaveFinish,/if \(workspaceTab === "inbox"\) updateDraftDirty\(false\)/);
  assert.match(leaveFinish,/else if \(workspaceTab === "products"\) updateOwnDirty\(false\)/);
  assert.match(leaveFinish,/else updateGroupDirty\(false\)/);
  assert.ok(leaveFinish.indexOf("updateDraftDirty(false)")<leaveFinish.indexOf("action?.()"),
    "Tauri close guard refs must clear before the pending close/navigation action");
  assert.match(draft,/onRegisterSave\(invokeSave\)/);
  assert.match(draft,/onRequestLeave\(\(\) => setReload/);
  assert.match(own,/onRequestLeave\(\(\)=>\{setSelected\(id\);split\.revealDetail\(\);\},dirty\)/);
  assert.match(own,/onRegisterSave\(invokeSave\)/);
  assert.doesNotMatch(app,/window\.confirm\("当前工作台存在未保存的修改/);
});

test("workbench splitter ratio changes the actual group workspace grid",()=>{
  assert.equal(workbenchGridTemplateColumns(30,250,320),"minmax(250px, 30fr) 12px minmax(320px, 70fr)");
  assert.equal(workbenchGridTemplateColumns(50,250,320),"minmax(250px, 50fr) 12px minmax(320px, 50fr)");
  assert.equal(workbenchGridTemplateColumns(70,250,320),"minmax(250px, 70fr) 12px minmax(320px, 30fr)");
});

test("WB-04 same-product groups use explicit sources and safe readback",()=>{
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  const groups=readFileSync(new URL("../src/ProductGroupsPage.tsx",import.meta.url),"utf8");
  const api=readFileSync(new URL("../src/collections.ts",import.meta.url),"utf8");
  assert.match(app,/workspaceTab==="groups"/);
  assert.match(app,/<ProductGroupsPage onDirtyChange={updateGroupDirty} onRegisterSave={registerGroupSave}/);
  assert.match(groups,/source_platform === "amazon"/);
  assert.match(groups,/alreadyPromoted = !!item\.own_product_id/);
  assert.match(groups,/member\.lifecycle !== "transferred"/);
  assert.match(groups,/if \(effectiveCount\(result\.group\) === 0\)/);
  assert.match(groups,/setSelectedID\(remainingGroups\[0\]\?\.id \?\? null\)/);
  assert.match(groups,/最后一个有效来源已移除/);
  assert.match(groups,/const costPattern = \/\^\(0\|\[1-9\]\[0-9\]\{0,11\}\)/);
  assert.match(groups,/SOURCE_ALREADY_PROMOTED/);
  assert.match(groups,/已转入产品箱，不能加入同款组/);
  assert.match(groups,/source_product_ids: Array\.from\(pickerSelected\)/);
  assert.match(groups,/expected_revision: group\.revision/);
  assert.match(groups,/重新读取核实/);
  assert.match(groups,/重新读取会覆盖本地未保存修改/);
  assert.match(groups,/workbenchGridTemplateColumns\(split\.ratio, 250, 320\)/);
  assert.match(groups,/item\.group_id/);
  assert.match(groups,/already-grouped/);
  assert.match(groups,/SOURCE_ALREADY_GROUPED/);
  assert.match(groups,/next\.delete\(blockedSourceID\)/);
  assert.match(groups,/errorSourceProductID\(error\)/);
  assert.match(api,/group_id: string \| null/);
  assert.match(api,/cache: "no-store"/);
  assert.match(api,/export function createProductGroup/);
  assert.match(api,/export function addProductGroupMember/);
});

test("secondary reuse preserves target main, copies order, deduplicates, and leaves input untouched",()=>{
  const source=["https://cdn.example/black","https://cdn.example/b","https://cdn.example/c","https://cdn.example/b","https://cdn.example/white"];
  const target=["https://cdn.example/white","https://cdn.example/old"];
  const plan=planSecondaryImageReuse(source,target);
  assert.deepEqual(plan,{urls:[target[0],source[1],source[2]],changed:true});
  assert.deepEqual(target,["https://cdn.example/white","https://cdn.example/old"]);
  assert.equal(source.length,5);
  assert.equal(planSecondaryImageReuse(source,plan.urls).changed,false);
  assert.notEqual(planSecondaryImageReuse(source,target).urls,plan.urls);
});
test("secondary reuse skips missing main, invalid and empty source without deleting existing pictures",()=>{
  const target=["https://cdn.example/a","https://cdn.example/b"];
  for(const source of [[],["https://cdn.example/a"],["https://cdn.example/a","http://bad.example/a"],["https://cdn.example/a","https://cdn.example/a"]]){
    const plan=planSecondaryImageReuse(source,target);
    assert.ok(plan.error);assert.deepEqual(plan.urls,target);assert.equal(plan.changed,false);
  }
  assert.ok(planSecondaryImageReuse(target,[]).error);
  assert.ok(planSecondaryImageReuse(["https://cdn.example/a",...Array.from({length:30},(_,i)=>"https://cdn.example/"+i)],target).error);
});

test("workbench split ratios are independently persisted and magnetically snap to 30/50/70",()=>{
  const source=readFileSync(new URL("../src/workbenchSplit.tsx",import.meta.url),"utf8");
  assert.match(source,/PRESETS = \[30, 50, 70\]/);
  assert.match(source,/storageKey/);
  assert.match(source,/localStorage\.getItem\(storageKey\)/);
  assert.match(source,/localStorage\.setItem\(storageKey, String\(snapped\)\)/);
  assert.match(source,/setPointerCapture/);
  assert.match(source,/ArrowLeft"\) next = ratio > 50 \? 50 : 30/);
  assert.match(source,/ArrowRight"\) next = ratio < 50 \? 50 : 70/);
  assert.match(source,/aria-valuetext/);
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  const own=readFileSync(new URL("../src/OwnProductsPage.tsx",import.meta.url),"utf8");
  assert.match(app,/una-seller:workbench-split:inbox/);
  assert.match(own,/una-seller:workbench-split:products/);
  assert.match(app,/WorkbenchSplitter containerRef=\{inboxWorkspaceRef\}/);
  assert.match(own,/WorkbenchSplitter containerRef=\{workspaceRef\}/);
});

test("published gallery inserts only the selected family after its entire current row", async () => {
  const { galleryColumns, expandedRowEnd } = await import("../src/publishedGalleryLayout.ts");
  assert.equal(galleryColumns(1079), 5);
  assert.equal(galleryColumns(1080), 6);
  assert.equal(galleryColumns(534), 3);
  assert.equal(galleryColumns(160), 1);
  assert.equal(expandedRowEnd(2, 6, 12), 5);
  assert.equal(expandedRowEnd(2, 3, 12), 2);
  assert.equal(expandedRowEnd(10, 6, 11), 10);
  assert.equal(expandedRowEnd(-1, 6, 12), -1);
  assert.equal(expandedRowEnd(12, 6, 12), -1);
});

test("published metadata localizes labels and official choices without translating identifiers", async () => {
  const { publishedMetadataLabel, publishedChoiceLabel } = await import("../src/publishedMetadataLabels.ts");
  const map = { Marca: "品牌", Filtros: "滤芯", Generic: "通用", Blue: "蓝色", Otros: "其他属性" };
  assert.equal(publishedMetadataLabel("Marca", map), "品牌");
  assert.equal(publishedMetadataLabel("Filtros", map), "滤芯");
  assert.equal(publishedMetadataLabel("Otros", map), "其他属性");
  assert.equal(publishedMetadataLabel("Modelo", {}), "型号");
  assert.equal(publishedMetadataLabel("unknown label", {}), "unknown label");
  assert.equal(publishedChoiceLabel("BRAND", "Generic", map), "Generic");
  assert.equal(publishedChoiceLabel("MODEL", "Blue", map), "Blue");
  assert.equal(publishedChoiceLabel("COLOR", "Blue", map), "蓝色");
  assert.equal(publishedChoiceLabel("COLOR", "Other", {}), "其他");
  assert.equal(publishedChoiceLabel("MEASURE", "Unit", {}), "Unit");
  assert.equal(publishedChoiceLabel("SALE_FORMAT", "Unit", {}), "单件");
});

test("product library date presets and added timestamps use Beijing calendar time",()=>{
  const beforeMidnight=new Date("2026-12-04T15:59:59.000Z");
  const beijingMidnight=new Date("2026-12-04T16:00:00.000Z");
  assert.equal(getBeijingDate(beforeMidnight),"2026-12-04");
  assert.equal(getBeijingDate(beijingMidnight),"2026-12-05");
  const now=new Date("2026-12-04T08:00:00.000Z");
  assert.deepEqual(resolveOwnProductDateRange("today","","",now),{createdFrom:"2026-12-04",createdTo:"2026-12-04"});
  assert.deepEqual(resolveOwnProductDateRange("7d","","",now),{createdFrom:"2026-11-28",createdTo:"2026-12-04"});
  assert.deepEqual(resolveOwnProductDateRange("30d","","",now),{createdFrom:"2026-11-05",createdTo:"2026-12-04"});
  assert.deepEqual(resolveOwnProductDateRange("custom","2026-12-01",""),{createdFrom:"2026-12-01"});
  assert.deepEqual(resolveOwnProductDateRange("all","2026-12-01","2026-12-03"),{});
  assert.equal(shiftCalendarDate("2026-01-01",-1),"2025-12-31");
  assert.equal(formatOwnProductAddedAt("2026-12-03T16:00:00.000Z"),"2026-12-04 00:00");
  assert.equal(formatOwnProductAddedAt("not-a-date"),"时间未知");
});

import { packagePresentation, modelUsesOfficialEntry, parseWorkbenchView, effectiveWorkbenchView, commonRuleEditable, variantRuleEditable } from "../src/workbenchPresentation.ts";
test("DS-06A package presentation never guesses missing or invalid measurements",()=>{
  const fields={weight_g:"200",length_cm:"20",width_cm:"15",height_cm:"20"};
  assert.deepEqual(packagePresentation(fields),{volumetric:"1.00kg",summary:"200g · 20×15×20cm · 抛重 1.00kg"});
  for(const raw of ["","0","-2","NaN","Infinity","2e3","10001"])assert.equal(packagePresentation({...fields,width_cm:raw}).volumetric,null);
  assert.equal(packagePresentation({...fields,weight_g:""}).volumetric,"1.00kg");
  assert.equal(fields.weight_g,"200");
  assert.equal(modelUsesOfficialEntry(null),false);
  assert.equal(modelUsesOfficialEntry({attributes:[],technical_requirements:["MODEL"]}),false);
  assert.equal(modelUsesOfficialEntry({attributes:[{id:"BRAND",name:"Brand",value_type:"string"}]}),false);
});

test("DS-06A MODEL hides legacy input only for the actual editable common or SKU path",()=>{
  const model={id:"MODEL",name:"Model",value_type:"string"};
  const rules=rule=>({attributes:[rule]});
  assert.equal(modelUsesOfficialEntry(rules(model)),true);
  for(const tag of ["read_only","fixed","hidden","conditional_required","variation_attribute","allow_variations","multivalued","size_grid_required"]){
    const rule={...model,tags:{[tag]:true}};
    assert.equal(commonRuleEditable(rule),false,tag);
    assert.equal(modelUsesOfficialEntry(rules(rule)),false,tag);
  }
  for(const rule of [{...model,hierarchy:"CHILD_DEPENDENT"},{...model,value_type:"unknown"},
      {...model,value_type:"list",values:[]},{...model,value_type:"number_unit",allowed_units:[]}]){
    assert.equal(modelUsesOfficialEntry(rules(rule)),false);
  }
  const child={...model,hierarchy:"CHILD_PK",tags:{variation_attribute:true}};
  assert.equal(modelUsesOfficialEntry(rules(child),false),commonRuleEditable(child));
  assert.equal(modelUsesOfficialEntry(rules(child),true),variantRuleEditable(child));
  assert.equal(modelUsesOfficialEntry(rules({...child,tags:{read_only:true}}),true),false);
});
test("DS-06A view preference is validated separately from temporary selection fallback",()=>{
  for(const mode of ["split","list","editor"]){
    assert.equal(parseWorkbenchView(mode),mode);
    assert.equal(effectiveWorkbenchView(mode,false),"list");
    assert.equal(effectiveWorkbenchView(mode,true),mode);
  }
  for(const invalid of [null,undefined,"",{},42,"EDITOR"])assert.equal(parseWorkbenchView(invalid),"split");
});

import {applyGalleryLink,galleryLinkError,removeGalleryImage} from "../src/editorUx.ts";
test("DS-06B link modal commits only valid unique HTTPS URLs; cancel has no draft mutation",()=>{
  const first={url:"https://cdn.example/a.jpg",type:"main"};
  const original=[first];
  for(const invalid of ["","http://cdn.example/b","file:///tmp/a","blob:https://cdn.example/id","https://","https://user:pass@cdn.example/b","https://cdn.example/a.jpg"]){
    assert.notEqual(galleryLinkError(original,invalid,null),"");
    assert.equal(applyGalleryLink(original,invalid,null),original);
  }
  const next=applyGalleryLink(original," https://cdn.example/b.jpg ",null);
  assert.deepEqual(next,[first,{url:"https://cdn.example/b.jpg",type:"additional"}]);
  assert.equal(original.length,1);
  assert.equal(applyGalleryLink(next,first.url,1),next);
  assert.deepEqual(applyGalleryLink(next,"https://cdn.example/c.jpg",1).map(x=>x.url),[first.url,"https://cdn.example/c.jpg"]);
  assert.deepEqual(removeGalleryImage(next,0),[{url:"https://cdn.example/b.jpg",type:"main"}]);
  assert.equal(removeGalleryImage(next,-1),next);
  const cap=Array.from({length:60},(_,i)=>({url:"https://cdn.example/"+i,type:i?"additional":"main"}));
  assert.equal(applyGalleryLink(cap,"https://cdn.example/new",null),cap);
});

import {galleryTileKeys,galleryEdgeSpeed} from "../src/editorUx.ts";
test("DS-06B gallery keys preserve URL identity and duplicate occurrences",()=>{
  const original=["a","b","a",""].map((url,i)=>({url,type:i?"additional":"main"}));
  const keys=galleryTileKeys(original);
  assert.equal(new Set(keys).size,4);
  assert.equal(galleryTileKeys(moveGalleryImage(original,1,0))[0],keys[1]);
  assert.equal(galleryTileKeys(moveGalleryImage(original,1,0))[1],keys[0]);
});
test("DS-06B edge scroll speed uses bounded visible vertical region",()=>{
  assert.equal(galleryEdgeSpeed(0,0,300),-720);
  assert.equal(galleryEdgeSpeed(300,0,300),720);
  assert.equal(galleryEdgeSpeed(24,0,300),-360);
  assert.equal(galleryEdgeSpeed(276,0,300),360);
  for(const y of [-1,48,150,252,301,NaN])assert.equal(galleryEdgeSpeed(y,0,300),0);
  assert.equal(galleryEdgeSpeed(10,0,20),0);
  assert.equal(galleryEdgeSpeed(10,20,10),0);
});

import {planVariantBatch} from "../src/editorUx.ts";
test("DS-06C batch plans preserve identity, pricing and images, and require explicit valid targets",()=>{
  const rows=[{seller_sku:"A",available_quantity:null,variant_id:"one",pricing:{mode:"manual"},image_urls:["a"]},{seller_sku:"B",available_quantity:0,variant_id:"two",pricing:{mode:"auto"},image_urls:["b"]},{seller_sku:"",available_quantity:7,variant_id:"three"}];
  assert.ok(planVariantBatch(rows,[],"stock","99").error);
  for(const raw of ["","-1","1.5","1e2","2147483648"])assert.ok(planVariantBatch(rows,[0],"stock",raw).error);
  assert.ok(planVariantBatch(rows,[3],"stock","99").error);
  const stock=planVariantBatch(rows,[1,0,0],"stock","0");
  assert.deepEqual(stock.changes,[{index:0,before:"未填写",after:"0"}]);assert.equal(stock.next[0].available_quantity,0);assert.equal(stock.next[1],rows[1]);assert.equal(stock.next[2],rows[2]);assert.equal(rows[0].available_quantity,null);
  assert.equal(stock.next[0].pricing,rows[0].pricing);assert.equal(stock.next[0].image_urls,rows[0].image_urls);assert.equal(stock.next[0].variant_id,"one");
  const sku=planVariantBatch(rows,[2,0],"sku","X-","sequence");assert.equal(sku.error,"");assert.deepEqual(sku.next.map(r=>r.seller_sku),["X-1","B","X-2"]);assert.equal(sku.next[1],rows[1]);
  assert.ok(planVariantBatch(rows,[2],"sku","X","prefix").error);assert.ok(planVariantBatch(rows,[0],"sku","a".repeat(120),"suffix").error);
  assert.ok(planVariantBatch([{seller_sku:"A"},{seller_sku:"XA"}],[0],"sku","X").error);
  // Generated rows may not collide with one another, including whitespace-normalized codes.
  assert.ok(planVariantBatch([{seller_sku:"A "},{seller_sku:"A"}],[0,1],"sku","X","prefix").error);
  // Sequence values are unique by construction, but still must not collide with untouched rows.
  assert.ok(planVariantBatch([{seller_sku:"A"},{seller_sku:"NEW-2"},{seller_sku:"C"}],[0,2],"sku","NEW-","sequence").error);
  assert.equal(planVariantBatch([{seller_sku:"A"},{seller_sku:"B"},{seller_sku:"C"}],[0,2],"sku","NEW-","sequence").error,"");
  assert.equal(planVariantBatch(rows,[0],"sku","-X","suffix").next[0].seller_sku,"A-X");
});


import { createProductDraftStore } from "../src/productDraftStore.ts";

const draftSku = i => ({
  variant_id:"", seller_sku:"SKU-"+i, available_quantity:99, attributes:{Color:"Blue", Size:String(i)},
  price:"5",currency:"USD",image_urls:["https://cdn.example/"+i+".jpg"],purchase_cost_cny:"20.25",
  target_net_proceeds_usd:"8",pricing:{mode:"manual"},category_attributes:[]
});
const draftFixture = n => ({title:"Product",description:"",notes:"",listing_fields:{titles:{en:"Product",es:"",pt:""},variants:Array.from({length:n},(_,i)=>draftSku(i))}});

test("draft store: 100 rows, local edit and atomic bulk preserve complete payload",()=>{
  const original=draftFixture(100), store=createProductDraftStore(original);
  const ids=store.getSkuIds(), base=store.getBaseSnapshot(), untouched=store.getSku(ids[99]);
  const notifications=Array(100).fill(0);
  const unsubs=ids.map((id,i)=>store.subscribeSku(id,()=>notifications[i]++));
  let listChanges=0,baseChanges=0,dirtyChanges=0;
  store.subscribeSkuIds(()=>listChanges++);
  store.subscribeBase(()=>baseChanges++);
  store.subscribeDirty(()=>dirtyChanges++);
  assert.equal(store.updateSku(ids[0],row=>({...row,purchase_cost_cny:"21.25"})),true);
  assert.equal(store.getDirty(),true);
  assert.deepEqual(notifications,[1,...Array(99).fill(0)]);
  assert.equal(store.getSkuIds(),ids);
  assert.equal(store.getBaseSnapshot(),base);
  assert.equal(store.getSku(ids[99]),untouched);
  const stock=store.getSnapshot().listing_fields.variants;
  assert.equal(store.applySkuPlan(stock,stock.map(row=>({...row,available_quantity:37}))),true);
  const codes=store.getSnapshot().listing_fields.variants;
  assert.equal(store.applySkuPlan(codes,codes.map((row,i)=>({...row,seller_sku:"NEW-"+i}))),true);
  store.updateBase(current=>({...current,notes:"中文备注"}));
  const saved=store.getSnapshot();
  assert.deepEqual(saved,{...original,notes:"中文备注",listing_fields:{...original.listing_fields,
    variants:original.listing_fields.variants.map((row,i)=>({...row,seller_sku:"NEW-"+i,available_quantity:37,
      purchase_cost_cny:i===0?"21.25":"20.25"}))}});
  assert.equal(original.listing_fields.variants[0].purchase_cost_cny,"20.25");
  assert.equal(listChanges,0);assert.equal(baseChanges,1);assert.equal(dirtyChanges,1);
  assert.ok(!JSON.stringify(saved).includes("draft-sku-"));
  unsubs.forEach(fn=>fn());
});

test("draft store: stable UID across removal/reorder, stale preview rejected",()=>{
  const store=createProductDraftStore(draftFixture(4));
  const [a,b,c,d]=store.getSkuIds(), oldRows=store.getSnapshot().listing_fields.variants;
  let cChanges=0;
  const unsubscribe=store.subscribeSku(c,()=>cChanges++);
  assert.equal(store.removeSku(b),true);
  assert.deepEqual(store.getSkuIds(),[a,c,d]);
  assert.equal(store.moveSku(c,0),true);
  assert.deepEqual(store.getSkuIds(),[c,a,d]);
  assert.equal(cChanges,0);
  assert.equal(store.applySkuPlan(oldRows,oldRows.map(row=>({...row,available_quantity:0}))),false);
  assert.equal(store.updateSku(b,row=>({...row,seller_sku:"wrong"})),false);
  assert.equal(store.updateSku(c,row=>({...row,seller_sku:"correct"})),true);
  assert.equal(store.getSnapshot().listing_fields.variants[0].seller_sku,"correct");
  assert.equal(cChanges,1);
  const added=store.addSku(draftSku(5));
  assert.ok(added&&!([a,b,c,d].includes(added)));
  unsubscribe();
  store.updateSku(c,row=>({...row,seller_sku:"after unsubscribe"}));
  assert.equal(cChanges,1);
});

test("draft store: exact reversion clears dirty; obsolete batch cannot overwrite latest edit",()=>{
  const initial=draftFixture(2),store=createProductDraftStore(initial);
  const [a,b]=store.getSkuIds(), expected=store.getSnapshot().listing_fields.variants;
  store.updateSku(a,row=>({...row,purchase_cost_cny:"21.25"}));
  store.updateSku(b,row=>({...row,seller_sku:"另一个"}));
  assert.equal(store.applySkuPlan(expected,expected.map(row=>({...row,available_quantity:12}))),false);
  store.updateSku(a,row=>({...row,purchase_cost_cny:"20.25"}));
  assert.equal(store.getDirty(),true);
  store.updateSku(b,row=>({...row,seller_sku:"SKU-1"}));
  assert.equal(store.getDirty(),false);
  store.reset(initial,null);
  const [newA]=store.getSkuIds();
  assert.notEqual(newA,a);
  assert.equal(store.getDirty(),false);
  store.updateSku(newA,row=>({...row,seller_sku:"first save"}));
  assert.equal(store.getDirty(),true);
  store.reset(store.getSnapshot());
  assert.equal(store.getDirty(),false);
});
