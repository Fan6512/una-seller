import { copyTaskPayload, copyTaskPath, copyTaskObservation, copyTaskActive, copyImageNeedsAttention, copyAttentionKey } from "../src/copyTaskModel.ts";
import { batchReasonLabel, createCopyTaskStore, copyTimestamp, validCopyTaskStatus } from "../src/copyTaskStore.ts";
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { createServer } from "vite";
import { getSiteTitleMode, setSiteTitleMode, subscribeSiteTitleMode, bindTitlePreference, getTitlePreferenceSnapshot, reloadTitlePreference, saveTitlePreference, TitlePreferenceUnauthorized } from "../src/titleModePreference.ts";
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

test("account title preference loads cloud state, uses CAS, fences switched accounts and never retries uncertain writes",async t=>{
  const tick=()=>new Promise(resolve=>setTimeout(resolve,0));
  assert.equal(getSiteTitleMode(),"localized");
  let saved={mode:"platform_auto",revision:3},writes=0,unknown=false,unauthorized=false;
  const io={read:async()=>saved,write:async value=>{
    writes++;
    assert.equal(value.revision,saved.revision);
    if(unauthorized)throw new TitlePreferenceUnauthorized();
    saved={mode:value.mode,revision:saved.revision+1};
    if(unknown)throw Error("commit response lost");
    return saved;
  }};
  let dispose=bindTitlePreference(io);
  t.after(()=>dispose());
  await tick();
  assert.equal(getSiteTitleMode(),"platform_auto");
  assert.equal(getTitlePreferenceSnapshot().phase,"ready");
  await saveTitlePreference("localized");
  assert.equal(getTitlePreferenceSnapshot().revision,4);
  dispose();
  assert.equal(getSiteTitleMode(),"localized");
  dispose=bindTitlePreference(io); // simulated new session/device
  await tick();
  assert.equal(getTitlePreferenceSnapshot().revision,4);
  unknown=true;
  await saveTitlePreference("platform_auto");
  assert.equal(getTitlePreferenceSnapshot().phase,"unconfirmed");
  await saveTitlePreference("platform_auto");
  assert.equal(writes,2);
  await reloadTitlePreference();
  assert.equal(getSiteTitleMode(),"platform_auto");
  assert.equal(getTitlePreferenceSnapshot().revision,5);
  unauthorized=true;unknown=false;
  await saveTitlePreference("localized");
  assert.equal(getTitlePreferenceSnapshot().phase,"unconfirmed");
  assert.match(getTitlePreferenceSnapshot().notice,/未通过登录验证/);
  assert.equal(saved.revision,5);
  dispose();
  let late;
  dispose=bindTitlePreference({read:()=>new Promise(resolve=>late=resolve),write:async()=>{throw Error("not sent")}});
  await tick();
  const old=dispose;
  dispose=bindTitlePreference({read:async()=>({mode:"localized",revision:0}),write:async()=>{throw Error("not sent")}});
  await tick();old();
  late({mode:"platform_auto",revision:99});
  await tick();
  assert.equal(getTitlePreferenceSnapshot().revision,0);
  assert.equal(getSiteTitleMode(),"localized");
  assert.equal(getTitlePreferenceSnapshot().phase,"ready");
});

test("cloud title preference actual HTTP request rejects late auth, never replays writes, and uses only owner token",async t=>{
  const original=globalThis.fetch;
  const life=new AbortController(), calls=[];
  let releaseToken;
  const server=await createServer({server:{middlewareMode:true},optimizeDeps:{noDiscovery:true,include:[]},
    plugins:[{name:"title-auth-fixture",enforce:"pre",resolveId(id){if(id==="./auth")return "\0title-auth-fixture";},
      load(id){if(id==="\0title-auth-fixture")return `
        export const getAccessToken=async(refresh)=>globalThis.titleTestToken(refresh);
        export const rejectSession=()=>{};
        export const authLifetime=()=>new AbortController().signal;`;}}]});
  t.after(async()=>{
    globalThis.fetch=original;
    delete globalThis.titleTestToken;
    await server.close();
  });
  const {requestTitlePreference}=await server.ssrLoadModule("/src/titleModeCloud.ts");
  const signal=new AbortController().signal;
  globalThis.titleTestToken=()=>Promise.resolve("owner-token");
  let status=200;
  globalThis.fetch=async(url,options)=>{
    calls.push({url,options});
    return Response.json(status===200?{mode:"platform_auto",revision:4}:{code:"OPERATION_OUTCOME_UNKNOWN"},{status});
  };
  assert.deepEqual(await requestTitlePreference("GET",life.signal,signal),{mode:"platform_auto",revision:4});
  assert.equal(calls[0].options.headers.Authorization,"Bearer owner-token");
  assert.equal(calls[0].options.body,undefined);
  status=503;
  await assert.rejects(requestTitlePreference("PUT",life.signal,signal,{mode:"platform_auto",revision:3}));
  assert.equal(calls.length,2);
  assert.deepEqual(JSON.parse(calls[1].options.body),{mode:"platform_auto",revision:3});
  status=401;
  await assert.rejects(requestTitlePreference("PUT",life.signal,signal,{mode:"platform_auto",revision:3}),error=>error.constructor.name==="TitlePreferenceUnauthorized");
  assert.equal(calls.length,3);
  globalThis.titleTestToken=()=>new Promise(resolve=>{releaseToken=resolve;});
  const late=requestTitlePreference("PUT",life.signal,signal,{mode:"platform_auto",revision:3});
  life.abort();
  releaseToken("old-owner-token");
  await assert.rejects(late);
  assert.equal(calls.length,3,"old account request was dispatched");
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
  // Localization-only rendering wraps the same guarded button when a shortcut
  // hint is present. Verify both the gate and the shared action, not its JSX position.
  const translateStart=source.indexOf("const translateButton=");
  const translateEnd=source.indexOf("return <fieldset",translateStart);
  assert.ok(translateStart>=0&&translateEnd>translateStart);
  const translateButton=source.slice(translateStart,translateEnd);
  assert.match(translateButton,/disabled=\{disabled\s*\|\|\s*generating\s*\|\|\s*!savedEnglish\.trim\(\)\s*\|\|\s*englishDirty\}/);
  assert.match(translateButton,/onClick=\{\(\)=>void generate\("translate"\)\}/);
  assert.match(source,/\{!englishOnly\s*&&\s*\(translateShortcut\?<span[^>]*>\{translateButton\}<kbd[^>]*>\{translateShortcut\}<\/kbd><\/span>:translateButton\)\}/);
  assert.equal(source.match(/generate\("translate"\)/g)?.length,1);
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
  assert.match(own,/await ask\("确认清空超长历史描述/);
  assert.match(own,/description:p\.description/);
  assert.match(own,/updateOwnProduct\(product\.id,\{\.\.\.current,revision:product\.revision\}/);
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  assert.match(app,/<SourceProductLink url=\{product\.source_url\}/);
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
  const capability=readFileSync(new URL("../src-tauri/capabilities/default.json",import.meta.url),"utf8");
  assert.match(capability,/"core:window:allow-close"/);
  assert.match(capability,/"core:window:allow-destroy"/);
  assert.match(app,/onCloseRequested/);
  assert.match(app,/aria-modal="true"/);
  assert.match(app,/保存并继续/);
  assert.match(app,/放弃修改/);
  assert.match(app,/>取消<\/button>/);
  assert.match(app,/currentWindow\.destroy\(\)/);
  assert.match(app,/currentWindow\.close\(\)/);
  assert.match(app,/forceCloseRequestInFlight\.current/);
  assert.match(app,/if \(destroyInFlight\.current\) \{[\s\S]*?markCloseFailureAvailable\(true\)/);
  assert.match(app,/WINDOW_DESTROY_TIMEOUT_MS/);
  assert.match(app,/closeRequestDecision/);
  assert.match(app,/if \(decision === "allow-native"\)/);
  assert.match(app,/markCloseFailureAvailable\(false\)/);
  assert.doesNotMatch(app,/leaveGuard\.confirm\(null\)/);
  assert.match(app,/if \(!afterGuard && draftDirtyRef\.current\)/);
  assert.match(app,/registerInboxSave/);
  assert.match(app,/registerOwnSave/);
  assert.match(app,/registerGroupSave/);
  assert.match(app,/workspaceTab === "groups" && state\.groupDirty/);
  const leaveFinish=app.slice(app.indexOf("const finishPendingLeave"),app.indexOf("const cancelPendingLeave"));
  assert.match(leaveFinish,/if \(workspaceTab === "inbox"\) updateDraftDirty\(false\)/);
  assert.match(app,/const editingOwn=section==="history"\|\|workspaceTab==="products"/);
  assert.match(leaveFinish,/if \(editingOwn\) updateOwnDirty\(false\)/);
  assert.match(leaveFinish,/else updateGroupDirty\(false\)/);
  assert.ok(leaveFinish.indexOf("leaveGuard.take(saved)")<leaveFinish.indexOf("intent.run()"),
    "the synchronous leave gate must reset before running the pending close/navigation action");
  assert.match(leaveFinish,/if \(intent\.kind === "navigate" && !saved\)/);
  assert.match(leaveFinish,/leaveGuard\.restore\(intent\)/);
  assert.ok(leaveFinish.indexOf("intent.run()")<leaveFinish.indexOf("updateDraftDirty(false)"),
    "dirty state must only be cleared after the navigation action succeeds");
  assert.doesNotMatch(leaveFinish,/action\?\.\(\)/);
  assert.match(draft,/onRegisterSave\(invokeSave\)/);
  assert.match(draft,/onRequestLeave\(\(\) => setReload/);
  // A deferred navigation may be resumed only while its operation guard
  // allows it. Return false (not undefined) on rejection, so App's existing
  // leave guard retains the user's dirty state instead of discarding it.
  assert.match(own,/onRequestLeave\(\(\)=>\{if\(mutation\.current\|\|publicationInFlight\.current\)return false;pendingInitialSelection\.current=null;setSelected\(id\);split\.revealDetail\(\);\},dirty\)/);
  assert.match(own,/onRequestLeave\(\(\)=>\{if\(mutation\.current\|\|publicationInFlight\.current\)return false;setReload\(n=>n\+1\);\},dirty\)/);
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

test("copy task retains the original request UUID and only sends selected source coordinates",()=>{
  const source={request_id:"same-request",store_id:"source-store",site_id:"MLM",
    logistic_type:"remote",item_id:"MLM123",target_store_id:"not allowed",owner:"not allowed"};
  const expected={request_id:"same-request",store_id:"source-store",site_id:"MLM",logistic_type:"remote",item_id:"MLM123"};
  assert.deepEqual(copyTaskPayload(source),expected);
  assert.deepEqual(copyTaskPayload(source),copyTaskPayload(expected));
  assert.notEqual(copyTaskPayload(source),source);
  assert.equal(copyTaskPath(),"/api/v1/stores/copy-tasks");
  assert.equal(copyTaskPath("task/id"),"/api/v1/stores/copy-tasks/task%2Fid");
  assert.equal(copyTaskPath("task-id",true),"/api/v1/stores/copy-tasks/task-id/cancel");
  assert.throws(()=>copyTaskPath("",true));
  assert.throws(()=>copyTaskPath(undefined,true));
});

test("copy status distinguishes durable product creation from current image evidence",()=>{
  const task={id:"task",state:"completed",product_id:"product",publication_blocked:true,
    image_count:5,pending_images:1,ready_images:2,failed_images:1,unresolved_images:1,
    review_count:3,updated_at:"2026-12-08T04:00:00Z"};
  assert.deepEqual(copyTaskObservation(task),{active:false,productId:"product",
    imageCounts:{total:5,pending:1,ready:2,failed:1,unresolved:1}});
  assert.deepEqual(copyTaskObservation({...task,state:"running"}),{active:true,productId:null,imageCounts:null});
  assert.equal(copyTaskObservation({...task,product_id:null}).productId,null);
  assert.equal(copyTaskObservation({...task,image_count:4}).imageCounts,null);
  assert.equal(copyTaskObservation({...task,unresolved_images:-1,image_count:3}).imageCounts,null);
  assert.equal(copyTaskObservation({...task,image_count:0,pending_images:0,ready_images:0,failed_images:0,unresolved_images:0}).imageCounts.total,0);
  assert.equal(copyTaskObservation({...task,ready_images:5,pending_images:0,failed_images:0,unresolved_images:0}).productId,"product");
  assert.equal(copyTaskActive("queued"),true);
  assert.equal(copyTaskActive("retry_wait"),true);
  assert.equal(copyTaskActive("needs_review"),false);
  assert.equal(copyTaskActive("cancelled"),false);
});

test("batch copy explains authorization recovery and keeps internal reasons out of UI labels",()=>{
  assert.match(batchReasonLabel("authorization_changed"),/重新授权.*核实产品库后新建批次.*原批次不会自动恢复/);
  assert.match(batchReasonLabel("batch_capacity_exceeded"),/减少选择/);
  for(const [code,hint] of [
    ["identity_conflict",/核对店铺、站点和来源刊登/],
    ["identity_unresolved",/核对店铺、站点和来源刊登/],
    ["uptin_migration_deadline",/确认迁移结果/],
    ["source_review",/检查原刊登和产品库/],
    ["retry_exhausted",/先核对产品库/],
    ["user_cancelled",/已入库商品不受影响/],
    ["unexpected_provider_detail",/不要直接重复复制/],
    ["constructor",/不要直接重复复制/],
  ]) {
    const label=batchReasonLabel(code);
    assert.match(label,hint);
    assert.ok(!label.includes(code));
  }
  assert.equal(batchReasonLabel(undefined),undefined);
  assert.equal(batchReasonLabel("  "),undefined);
});

test("batch copy blocks unpersisted or overlapping writes and ignores inconsistent snapshots",async()=>{
  const previous=globalThis.window, values=new Map();
  let writable=false;
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:key=>values.get(key)??null,
    setItem:(key,value)=>{if(!writable)throw new Error("quota");values.set(key,value);},
  }}});
  try {
    const store=createCopyTaskStore("a");
    const rows=Array.from({length:101},(_,i)=>({store_id:"a0000000-0000-4000-8000-000000000001",site_id:"MLB",logistic_type:"remote",item_id:"MLB"+i}));
    assert.throws(()=>store.selectSources(rows),/100/);
    store.selectSources(rows.slice(0,100));
    assert.equal(store.getSnapshot().selected.length,100);
    store.selectSources([rows[0],{...rows[0],store_id:rows[0].store_id.toUpperCase()}]);
    assert.equal(store.getSnapshot().selected.length,1);
    const pair=rows.slice(0,2);
    store.selectSources(pair);
    assert.throws(()=>store.beginBatch(),/quota/);
    assert.equal(store.getSnapshot().batch,undefined);
    writable=true;
    const {request_id}=store.beginBatch();
    assert.throws(()=>store.begin(pair[0],"same"),/批量复制/);
    const result={id:crypto.randomUUID(),request_id,state:"completed",selections:pair.map(row=>({...row,state:"grouped",group_state:"completed"})),
      stats:{selection_count:2,completed_rows:2,completed_products:1,deduplicated_rows:1,active_rows:0,cancelled_rows:0,rejected_rows:0,needs_review_rows:0}};
    for(const invalid of [{...result,request_id:crypto.randomUUID()},
      {...result,selections:[result.selections[0],result.selections[0]]},{...result,stats:{...result.stats,completed_products:2}}]) {
      await assert.rejects(store.requestBatch(request_id,async()=>invalid),/核实/);
      assert.equal(store.getSnapshot().batch.result,undefined);
    }
    await store.requestBatch(request_id,async()=>result);
    assert.equal(store.getSnapshot().batch.result.stats.deduplicated_rows,1);
    assert.equal(createCopyTaskStore("a").getSnapshot().batch.id,result.id);
  } finally {
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("copy task recovery is account-scoped, idempotent and survives app restart",()=>{
  const previous=globalThis.window;
  const values=new Map();
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:key=>values.get(key)??null,
    setItem:(key,value)=>values.set(key,value),
  }}});
  try {
    const selection={store_id:"store-a",site_id:"MLM",logistic_type:"remote",item_id:"MLM123"};
    const first=createCopyTaskStore("account-a");
    const begun=first.begin(selection,"Example product");
    assert.equal(begun.created,true);
    assert.equal(begun.persisted,true);
    assert.match(begun.entry.request_id,/^[0-9a-f-]{36}$/i);
    const duplicate=first.begin(selection,"Example product");
    assert.equal(duplicate.created,false);
    assert.equal(duplicate.entry.request_id,begun.entry.request_id);
    const otherSite=first.begin({...selection,site_id:"MLB"},"Example product");
    assert.equal(otherSite.created,true);
    const isolated=createCopyTaskStore("account-b");
    assert.equal(isolated.getEntries().length,0);

    const restarted=createCopyTaskStore("account-a");
    assert.equal(restarted.getEntries().length,2);
    const status={id:"task-a",state:"running",product_id:null,publication_blocked:true,
      image_count:3,pending_images:2,ready_images:1,failed_images:0,unresolved_images:0,
      review_count:2,updated_at:"2026-12-08T04:00:00Z"};
    assert.equal(restarted.observe(status,begun.entry.request_id),true);
    assert.equal(restarted.getEntries()[0].task_id,"task-a");
    assert.equal(restarted.activeEntries().length,1);
    const afterRestart=createCopyTaskStore("account-a");
    assert.equal(afterRestart.getEntries()[0].state,"running");
    assert.equal(afterRestart.getEntries()[0].last_status.ready_images,1);
    const complete={...status,state:"completed",product_id:"own-product-1",
      image_count:3,pending_images:1,ready_images:2,missing_image_groups:0,updated_at:"2026-12-08T04:01:00Z"};
    assert.equal(afterRestart.observe(complete,begun.entry.request_id),true);
    assert.equal(afterRestart.activeEntries().length,1);
    assert.equal(afterRestart.getEntries().find(entry=>entry.request_id===begun.entry.request_id).product_id,"own-product-1");
    assert.equal(afterRestart.observe({...complete,product_id:null,updated_at:"2026-12-08T04:01:10Z"},begun.entry.request_id),true);
    assert.equal(afterRestart.getEntries().find(entry=>entry.request_id===begun.entry.request_id).product_id,null);
    assert.equal(afterRestart.activeEntries().length,0,"missing identity is terminal, explicit GET can verify it");
    const imagesDone={...complete,pending_images:0,ready_images:3,updated_at:"2026-12-08T04:01:30Z"};
    assert.equal(afterRestart.observe(imagesDone,begun.entry.request_id),true);
    assert.equal(afterRestart.activeEntries().length,0);
    const finalRestart=createCopyTaskStore("account-a");
    assert.equal(finalRestart.getEntries().find(entry=>entry.request_id===begun.entry.request_id).last_status.product_id,"own-product-1");
    assert.equal(finalRestart.begin(selection,"Example product").created,false);
    const newest={...imagesDone,updated_at:"2026-12-08T04:01:30.900000Z"};
    assert.equal(finalRestart.observe(newest,begun.entry.request_id),true);
    assert.equal(finalRestart.observe({...status,updated_at:"2026-12-08T04:01:30.100000Z"},begun.entry.request_id),false);
    assert.equal(finalRestart.getEntries().find(entry=>entry.request_id===begun.entry.request_id).state,"completed");
    assert.equal(finalRestart.observe({...status,updated_at:"2026-12-08T04:00:30Z"},begun.entry.request_id),false);
    const secondSelection={...selection,site_id:"MLB"};
    const cancelled={...status,id:"task-b",state:"cancelled",product_id:null,updated_at:"2026-12-08T04:02:00Z"};
    assert.equal(finalRestart.observe(cancelled,otherSite.entry.request_id),true);
    const retry=finalRestart.begin(secondSelection,"Example product");
    assert.equal(retry.created,true);
    assert.notEqual(retry.entry.request_id,otherSite.entry.request_id);
  } finally {
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("copy task is not submitted when durable local request recovery cannot be stored",()=>{
  const previous=globalThis.window;
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:()=>null,setItem:()=>{throw new Error("storage denied");},
  }}});
  try {
    const store=createCopyTaskStore("account-a");
    const result=store.begin({store_id:"store-a",site_id:"MLM",logistic_type:"remote",item_id:"MLM123"},"Example");
    assert.equal(result.persisted,false);
    assert.equal(result.entry,null);
    assert.equal(store.getEntries().length,0);
  } finally {
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("copy task retries a failed status persistence write on the next identical poll",()=>{
  const previous=globalThis.window;
  const values=new Map();
  let failWrites=0;
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:key=>values.get(key)??null,
    setItem:(key,value)=>{if(failWrites>0){failWrites--;throw new Error("storage temporarily unavailable");}values.set(key,value);},
  }}});
  try {
    const selection={store_id:"store-a",site_id:"MLM",logistic_type:"remote",item_id:"MLM123"};
    const store=createCopyTaskStore("account-a");
    const begun=store.begin(selection,"Example");
    assert.equal(begun.persisted,true);
    const key=[...values.keys()][0];
    const status={id:"task-persist",state:"running",product_id:null,publication_blocked:true,
      image_count:2,pending_images:2,ready_images:0,failed_images:0,unresolved_images:0,
      review_count:0,updated_at:"2026-12-08T04:00:00Z"};
    failWrites=1;
    assert.equal(store.observe(status,begun.entry.request_id),false);
    assert.equal(JSON.parse(values.get(key))[0].task_id,undefined);
    assert.equal(store.getEntries()[0].task_id,"task-persist");
    assert.equal(store.observe(status,begun.entry.request_id),true);
    assert.equal(JSON.parse(values.get(key))[0].task_id,"task-persist");
    const restarted=createCopyTaskStore("account-a");
    assert.equal(restarted.getEntries()[0].task_id,"task-persist");
    assert.equal(restarted.getEntries()[0].state,"running");
  } finally {
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("RFC3339Nano task ordering respects trimmed zeroes and offsets",()=>{
  const t="2026-12-08T04:01:30";
  assert.ok(copyTimestamp(t+".000123Z")>copyTimestamp(t+".00012Z"));
  assert.ok(copyTimestamp(t+".00012Z")<copyTimestamp(t+".000123Z"));
  assert.equal(copyTimestamp(t+".12Z"),copyTimestamp(t+".120000000Z"));
  assert.equal(copyTimestamp(t+".000123Z"),copyTimestamp("2026-12-08T12:01:30.000123+08:00"));
  assert.equal(copyTimestamp(t+".1234567890Z"),null);
});

test("copy status requests serialize same-timestamp image readback; terminal attention can be dismissed without deleting recovery",async()=>{
  const previous=globalThis.window;
  const values=new Map();
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:key=>values.get(key)??null,setItem:(key,value)=>values.set(key,value),
  }}});
  try {
    const selection={store_id:"s",site_id:"MLM",logistic_type:"remote",item_id:"MLM1"};
    const store=createCopyTaskStore("a");
    const begun=store.begin(selection,"Product").entry;
    const timestamp="2026-12-08T04:01:30.000123Z";
    const pending={id:"task-a",state:"completed",product_id:"product",publication_blocked:true,
      image_count:2,pending_images:1,ready_images:1,failed_images:0,unresolved_images:0,
      review_count:0,missing_image_groups:0,updated_at:timestamp};
    const failed={...pending,pending_images:0,failed_images:1};
    const missing={...failed,image_count:1,ready_images:1,failed_images:0,missing_image_groups:1};
    assert.equal(validCopyTaskStatus({...pending,product_id:null}),true);
    assert.equal(copyImageNeedsAttention({...pending,pending_images:0,ready_images:2,missing_image_groups:0}),false);
    assert.equal(copyImageNeedsAttention({...pending,pending_images:0,ready_images:2,missing_image_groups:undefined}),true);
    assert.equal(copyImageNeedsAttention({...pending,image_count:0,pending_images:0,ready_images:0,missing_image_groups:1}),true);
    assert.equal(copyImageNeedsAttention(missing),true);
    assert.equal(copyImageNeedsAttention(failed),true);
    assert.equal(store.observe(pending,begun.request_id),true);
    assert.equal(store.observe({...pending,updated_at:"2026-12-08T04:01:30.00012Z"},begun.request_id),false);
    let release;
    let secondStarted=false;
    const first=store.requestStatus(begun.request_id,()=>new Promise(resolve=>{release=resolve;}));
    const second=store.requestStatus(begun.request_id,async()=>{secondStarted=true;return failed;});
    await new Promise(resolve=>setTimeout(resolve,0));
    assert.equal(secondStarted,false);
    release(pending);
    await Promise.all([first,second]);
    assert.equal(store.getEntries()[0].last_status.failed_images,1);
    assert.equal(store.dismissAttention("copy-images:task-a"),true);
    const restarted=createCopyTaskStore("a");
    assert.equal(restarted.getEntries()[0].dismissed_attention,copyAttentionKey(failed));
    assert.equal(restarted.begin(selection,"Product").entry.request_id,begun.request_id);
    assert.equal(restarted.activeEntries().length,0);
    assert.equal(restarted.observe(missing,begun.request_id),true);
    assert.equal(restarted.getEntries()[0].dismissed_attention,undefined);
    assert.equal(restarted.activeEntries().length,1);
    const reviewSelection={...selection,item_id:"MLM2"};
    const reviewRequest=restarted.begin(reviewSelection,"Review").entry;
    const review={...pending,id:"review-task",state:"needs_review",product_id:null,
      image_count:0,pending_images:0,ready_images:0,missing_image_groups:null,error_code:"source_review"};
    assert.equal(restarted.observe(review,reviewRequest.request_id),true);
    assert.equal(restarted.dismissAttention("copy:review-task"),true);
    assert.equal(restarted.begin(reviewSelection,"Review").entry.request_id,reviewRequest.request_id);
    assert.equal(createCopyTaskStore("a").getEntries().find(e=>e.request_id===reviewRequest.request_id).dismissed_attention,copyAttentionKey(review));
  } finally {
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("explicit repeat copy keeps previous products and recovers the same new UUID",()=>{
  const previous=globalThis.window;
  const values=new Map();
  Object.defineProperty(globalThis,"window",{configurable:true,value:{localStorage:{
    getItem:key=>values.get(key)??null,setItem:(key,value)=>values.set(key,value),
  }}});
  try {
    const selection={store_id:"store-a",site_id:"MLM",logistic_type:"remote",item_id:"MLM123"};
    const first=createCopyTaskStore("account-a");
    const original=first.begin(selection,"Original").entry;
    const complete={id:"task-a",state:"completed",product_id:"product-a",publication_blocked:true,
      image_count:1,pending_images:1,ready_images:0,failed_images:0,unresolved_images:0,
      missing_image_groups:0,review_count:0,updated_at:"2026-12-08T04:00:00Z"};
    assert.equal(first.observe(complete,original.request_id),true);
    assert.equal(first.begin(selection,"Original").created,false);
    const next=first.begin(selection,"Copy",original.request_id);
    assert.equal(next.created,true);
    assert.notEqual(next.entry.request_id,original.request_id);
    assert.equal(first.begin(selection,"Copy",original.request_id).entry.request_id,next.entry.request_id);
    const restarted=createCopyTaskStore("account-a");
    assert.equal(restarted.getEntry("store-a","MLM","remote","MLM123").request_id,next.entry.request_id);
    assert.equal(restarted.begin(selection,"Copy",original.request_id).created,false);
    assert.equal(restarted.observe({...complete,id:"task-b",product_id:"product-b",pending_images:0,ready_images:1},next.entry.request_id),true);
    assert.equal(restarted.observe({...complete,pending_images:0,ready_images:1,updated_at:"2026-12-08T04:02:00Z"},original.request_id),true);
    const final=createCopyTaskStore("account-a");
    assert.equal(final.getEntry("store-a","MLM","remote","MLM123").product_id,"product-b");
    assert.equal(final.getEntries().find(e=>e.request_id===original.request_id).product_id,"product-a");
    assert.equal(final.begin(selection,"Stale confirmation",original.request_id).created,false);
    final.markStale("task-b");
    assert.ok(final.activeEntries().some(e=>e.task_id==="task-b"));
    assert.equal(final.observe({...complete,id:"task-b",product_id:"product-b",pending_images:0,ready_images:1},next.entry.request_id),true);
    assert.equal(final.activeEntries().some(e=>e.task_id==="task-b"),false);
    assert.equal(final.begin(selection,"Third copy",next.entry.request_id).created,true);
  }finally{
    if(previous===undefined)delete globalThis.window;
    else Object.defineProperty(globalThis,"window",{configurable:true,value:previous});
  }
});

test("managed copy image edits use current slot coordinates and verified asset ids only",async()=>{
  const {validateCopyImageState,imageGroup,imageGroupEdit,imageReasonLabel}=await import("../src/copyImageModel.ts");
  const state=validateCopyImageState({revision:7,source_review:[],review_confirmed:false,local_ready:false,publication_blocked:true,
    reasons:["copy_missing","invalid_fields"],slots:[
      {variant_key:"",position:0,state:"pending",asset_id:null,error_code:"",attempts:0,can_retry:false},
      {variant_key:"",position:1,state:"failed",asset_id:null,error_code:"source_missing",attempts:0,can_retry:false},
      {variant_key:"sku1",position:0,state:"ready",asset_id:"asset-1",error_code:"",attempts:0,can_retry:false}
    ]});
  assert.equal(validateCopyImageState({...state,publication_blocked:null}).publication_blocked,null);
  assert.throws(()=>validateCopyImageState({...state,publication_blocked:undefined}));
  assert.equal(imageGroup(state,"").length,2);
  assert.deepEqual(imageGroupEdit(state,"",[{position:1},{position:0},{asset_id:"asset-1"}]),
    {expected_revision:7,action:"set_group",variant_key:"",slots:[{position:1},{position:0},{asset_id:"asset-1"}]});
  assert.throws(()=>imageGroupEdit(state,"",[{position:0},{position:0}]));
  assert.throws(()=>imageGroupEdit(state,"",[{asset_id:"https://example.invalid/signed"}]));
  assert.throws(()=>validateCopyImageState({...state,slots:[...state.slots,state.slots[0]]}));
  assert.notEqual(imageReasonLabel("copy_missing"),imageReasonLabel("invalid_fields"));
});

test("managed groups reject retained and newly selected duplicate assets but permit cross-group reuse and repair",async()=>{
  const {imageGroupEdit,uniqueImagePositions}=await import("../src/copyImageModel.ts");
  const make=(variant_key,position,asset_id)=>({variant_key,position,asset_id,state:asset_id?"ready":"failed",error_code:"",attempts:0,can_retry:false});
  const state={revision:4,slots:[make("",0,"asset-a"),make("",1,null),make("sku",0,"asset-a"),make("sku",1,"asset-b")]};
  assert.throws(()=>imageGroupEdit(state,"",[{position:0},{asset_id:"asset-a"}]),/不能重复/);
  assert.throws(()=>imageGroupEdit(state,"",[{asset_id:"asset-b"},{asset_id:"asset-b"}]),/不能重复/);
  assert.deepEqual(imageGroupEdit(state,"",[{position:0},{asset_id:"asset-b"}]).slots,[{position:0},{asset_id:"asset-b"}]);
  assert.deepEqual(imageGroupEdit(state,"sku",[{position:0},{position:1}]).slots,[{position:0},{position:1}]);
  const duplicate={...state,slots:[...state.slots,make("",2,"asset-a"),make("",3,"asset-a")]};
  assert.throws(()=>imageGroupEdit(duplicate,"",[{position:0},{position:2}]),/不能重复/);
  const positions=uniqueImagePositions(duplicate.slots.filter(s=>s.variant_key===""));
  assert.deepEqual(positions,[0,1]);
  assert.deepEqual(imageGroupEdit(duplicate,"",positions.map(position=>({position}))).slots,[{position:0},{position:1}]);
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

test("SKU matrix retains identities and latest edits, rejects stale plans and excess rows",()=>{
  const store=createProductDraftStore(draftFixture(2)),before=store.getSkuOverview();
  const [a,b]=store.getSkuIds(), added=draftFixture(1).listing_fields.variants[0];
  const keep=[{index:1,fields:before[1].category_attributes}];
  store.updateSku(b,row=>({...row,purchase_cost_cny:"12.3456"}));
  assert.equal(store.applySkuMatrix(before,keep,Array(100).fill(added)),false);
  assert.equal(store.applySkuMatrix(before,keep,[added]),true);
  assert.equal(store.getSkuIds()[0],b);
  assert.equal(store.getSku(a),undefined);
  assert.equal(store.getSku(b).purchase_cost_cny,"12.3456");
  assert.equal(store.applySkuMatrix(before,[],[]),false);
  for(const kind of ["cost","net"])for(const raw of ["","-1","01","1.23456","1e3"])
    assert.ok(planVariantBatch([added],[0],kind,raw).error);
});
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

test("production draft entry points read the store at save time, without deferred state copies",()=>{
  for(const path of ["OwnProductsPage.tsx","WorkingDraftEditor.tsx"]){const source=readFileSync(new URL("../src/"+path,import.meta.url),"utf8");assert.match(source,/const current=store\.getSnapshot\(\)/);assert.match(source,/useSyncExternalStore\(store\.subscribeBase/);assert.doesNotMatch(source,/fieldsRef|dirtyVariantIndexesRef|deferParentRender/);}
  const source=readFileSync(new URL("../src/ListingFieldsEditor.tsx",import.meta.url),"utf8");assert.match(source,/store\.subscribeSku\(uid,listener\)/);assert.match(source,/store\.applySkuPlan\(batch\.snapshot,batchPlan\.next\)/);assert.doesNotMatch(source,/latestDraft|commitVariantDraft|lastPropValue/);
});

test("SKU overview is stable for price, pricing and inventory edits, but not display fields",()=>{
  const store=createProductDraftStore(draftFixture(100)),ids=store.getSkuIds(),overview=store.getSkuOverview();
  store.updateSku(ids[49],row=>({...row,purchase_cost_cny:"21.25",target_net_proceeds_usd:"9",available_quantity:0,pricing:{mode:"manual"}}));
  assert.equal(store.getSkuOverview(),overview);
  assert.equal(store.getSku(ids[49]).purchase_cost_cny,"21.25");
  store.updateSku(ids[49],row=>({...row,seller_sku:"中文SKU"}));
  const changed=store.getSkuOverview();assert.notEqual(changed,overview);assert.equal(changed[49].seller_sku,"中文SKU");
  assert.equal(changed[48],overview[48]);assert.equal(changed[50],overview[50]);
  store.removeSku(ids[0]);assert.equal(store.getSkuOverview()[48],changed[49]);
});

const workingDraftSaveFixture = String.raw`
import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import WorkingDraftEditor from "/src/WorkingDraftEditor.tsx";
import {createFeedback} from "/src/operationFeedback.ts";
import {OperationFeedbackContext} from "/src/operationFeedbackContext.ts";
import {setSiteTitleMode} from "/src/titleModePreference.ts";
import "/src/styles.css";
import "/src/workbench.css";
let reads=0,writes=0,lastBody=null,registeredSave=null,dirty=false;
window.fetch=(input,options={})=>{
  const url=new URL(input,location.href);
  if(url.pathname!=="/api/v1/collections/fixture-collection/working-draft")
    throw Error("unexpected fixture request "+url.pathname);
  if(options.method==="PUT"){
    writes++;lastBody=JSON.parse(options.body);
    const {expected_revision,...draft}=lastBody;
    return Promise.resolve(Response.json({draft:{source_product_id:"fixture-source",
      revision:expected_revision+1,...draft,updated_at:"2026-12-08T00:00:00Z"}}));
  }
  reads++;return Promise.resolve(Response.json({draft:null}));
};
setSiteTitleMode("localized");
const feedback=createFeedback(()=>{});
const root=createRoot(document.querySelector("main"));
const register=action=>{registeredSave=action;};
const mountSeed=sourceTitle=>flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
  React.createElement(WorkingDraftEditor,{
    collectionId:"fixture-collection",sourceTitle,sourceDescription:"Source description",
    sourceProduct:{images:[],variants:[],bullet_points:[]},locked:false,
    onDirtyChange:value=>{dirty=value;},onRegisterSave:register,
    onRequestLeave:(action,isDirty)=>{if(isDirty)throw Error("unexpected dirty navigation");action();}
  }))));
mountSeed("Seed Product");
const check=(ok,message)=>{if(!ok)throw Error(message);};
const waitFor=async(fn,message)=>{
  for(let i=0;i<160;i++){if(fn())return;await new Promise(resolve=>setTimeout(resolve,10));}
  throw Error("Timed out: "+message);
};
const button=()=>document.querySelector(".workbench-save-bar button");
const headingStatus=()=>document.querySelector(".working-draft-heading span")?.textContent;
const barStatus=()=>document.querySelector(".workbench-save-bar [role=status]")?.textContent;
const titleInput=()=>document.querySelector(".listing-active-title textarea");
const clickLanguage=label=>{
  const el=[...document.querySelectorAll("button")].find(node=>node.textContent.trim().startsWith(label));
  check(el,"missing language tab "+label);flushSync(()=>el.click());
};
const setTitle=value=>{
  const el=titleInput();check(el,"missing active title input");
  const setter=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,"value").set;
  flushSync(()=>{setter.call(el,value);el.dispatchEvent(new Event("input",{bubbles:true}));});
};
const saveShortcut=()=>{
  const el=titleInput();check(el,"missing title input for shortcut");el.focus();
  return !el.dispatchEvent(new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true}));
};
const run=async()=>{
  await waitFor(()=>reads===1&&headingStatus()==="尚未保存","initial working draft load");
  check(barStatus()==="尚未保存","heading and save bar disagree before first save");
  check(button()&&!button().disabled,"valid initialized source must allow first save");
  check(dirty===false,"initial source must not be marked dirty just to enable first save");
  flushSync(()=>button().click());
  await waitFor(()=>writes===1&&barStatus()==="已保存","first save of initialized source");
  check(button().disabled,"saved clean draft must disable save");
  check(lastBody.expected_revision===0&&lastBody.title==="Seed Product","first save payload/revision mismatch");

  clickLanguage("西语 MX");
  setTitle("S".repeat(61));
  await waitFor(()=>document.querySelector(".working-draft-error")?.textContent.includes("墨西哥西语与巴西葡语标题不能超过 60 字符"),"Spanish 61-char validation");
  check(button().disabled,"invalid Spanish title left save button enabled");
  check(saveShortcut(),"Ctrl+S was not intercepted for invalid Spanish title");
  await new Promise(resolve=>setTimeout(resolve,0));
  check(writes===1,"invalid Spanish title issued a PUT");

  setTitle("S".repeat(60));
  await waitFor(()=>!document.querySelector(".working-draft-error")&&!button().disabled,"valid 60-char Spanish title did not recover");
  clickLanguage("英语 EN");
  setTitle("E".repeat(501));
  await waitFor(()=>document.querySelector(".working-draft-error")?.textContent.includes("商品标题不能超过 500 字符"),"base title 501-char validation");
  check(button().disabled,"overlong base title left save button enabled");
  check(saveShortcut(),"Ctrl+S was not intercepted for overlong base title");
  await new Promise(resolve=>setTimeout(resolve,0));
  check(writes===1,"invalid base title issued a PUT");

  setTitle("Valid title");
  await waitFor(()=>!document.querySelector(".working-draft-error")&&!button().disabled,"valid title did not restore save action");
  check(saveShortcut(),"Ctrl+S did not reach valid save action");
  await waitFor(()=>writes===2&&barStatus()==="已保存","valid edited draft did not save");
  check(lastBody.expected_revision===1&&lastBody.title==="Valid title","second save did not use current snapshot/revision");
  flushSync(()=>root.render(null));
  mountSeed("");
  await waitFor(()=>reads===2&&headingStatus()==="尚未保存"&&!button().disabled,"incomplete initial draft");
  check(!document.querySelector(".working-draft-error"),"missing publication titles blocked draft");
  check(saveShortcut(),"incomplete first-save Ctrl+S was not intercepted");
  await waitFor(()=>writes===3&&barStatus()==="已保存","incomplete first save");
  check(lastBody.expected_revision===0&&lastBody.listing_fields.titles.en==="","missing title was fabricated");
  document.body.dataset.result="pass";
};
void run().catch(error=>{document.body.dataset.result="fail";const node=document.createElement("pre");node.textContent=error.stack||String(error);document.body.append(node);});
`;
test("DS-06C working draft first-save state and validation gate agree across button and Ctrl+S",{timeout:45_000},async()=>{
  const profile=await mkdtemp(join(tmpdir(),"una-working-draft-save-"));
  const server=await createServer({
    server:{port:0},
    optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[{
      name:"working-draft-save-fixture",enforce:"pre",
      resolveId(id){
        if(id==="./auth")return "\0working-draft-save-auth";
        if(id==="/working-draft-save-fixture.js")return "\0working-draft-save-fixture.js";
      },
      load(id){
        if(id==="\0working-draft-save-auth")
          return 'const lifetime=new AbortController().signal;export const authLifetime=()=>lifetime;export const getAccessToken=async()=>"fixture-token";export const rejectSession=()=>{};';
        if(id==="\0working-draft-save-fixture.js")return workingDraftSaveFixture;
      },
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/working-draft-save")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await server.transformIndexHtml(req.url,
          '<!doctype html><html><head></head><body><main></main><script type="module" src="/working-draft-save-fixture.js"></script></body></html>'));
      });}
    }]
  });
  try{
    await server.listen();
    const port=server.httpServer.address().port;
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    const {stdout}=await promisify(execFile)(chrome,[
      "--headless","--no-sandbox","--disable-background-networking","--user-data-dir="+profile,
      "--dump-dom","--virtual-time-budget=20000","http://127.0.0.1:"+port+"/working-draft-save"
    ],{timeout:35_000});
    assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-3000));
  }finally{
    await server.close();
    await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});
  }
});

const incompleteOwnProductFixture = String.raw`
import "/tests/fixtures/answerConfirmation.mjs";
import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import OwnProductsPage from "/src/OwnProductsPage.tsx";
import {initialListingFields} from "/src/listingFields.ts";
import {createFeedback} from "/src/operationFeedback.ts";
import {OperationFeedbackContext} from "/src/operationFeedbackContext.ts";
import {bindTitlePreference} from "/src/titleModePreference.ts";
import "/src/styles.css";
import "/src/workbench.css";
let record={id:"own-incomplete",source_product_id:null,source_platform:"amazon",source_site:"US",
  source_url:"https://example.invalid/item",source_title:"Fixture source",title:"Fixture source",description:"",notes:"",
  price:null,currency:null,main_image_url:null,created_at:"2026-12-07T01:00:00Z",updated_at:"2026-12-07T01:00:00Z",
  category:null,bullet_points:[],images:[],variants:[],revision:7,
  listing_fields:initialListingFields({titles:{en:"Fixture source",es:"",pt:""}})};
const targets=[
  {store_id:"a",store_name:"A",site_id:"MLB"},
  {store_id:"a",store_name:"A",site_id:"MLM"},
  {store_id:"b",store_name:"B",site_id:"MLB"}
];
let writes=0,creates=0,reads=0,dirty=false,lastBody=null,recoveryPhase=0,successReads=0,observedBatch="",proof="";
window.fetch=async(path,options={})=>{
  const url=new URL(path,location.href);
  if(url.pathname==="/api/v1/products")return Response.json({items:[record]});
  if(url.pathname==="/api/v1/account/publication-rules"&&options.method==="GET"){
    const off={prefix:"",suffix:"",prefix_on:false,suffix_on:false};
    return Response.json({revision:0,rules:{title:off,en:off,pt:off,es:off,replace:false,find:"",with:"",title_only:false}});
  }
  if(url.pathname==="/api/v1/products/own-incomplete"){
    if(options.method==="PUT"){
      writes++;lastBody=JSON.parse(options.body);
      record={...record,...lastBody,title:lastBody.title||record.title,revision:record.revision+1};
      return Response.json({product:record});
    }
    reads++;return Response.json(record);
  }
  if(url.pathname.endsWith("/publication")){
    if(options.method==="GET"){
      // Mirror PublicationTargets: an active successful attempt replaces its approval.
      if(recoveryPhase===3){successReads++;return Response.json({targets:[{...targets[2],state:"success"}]});}
      return Response.json({targets:recoveryPhase===1?[{...targets[2],state:"rejected",platform_http_status:400,platform_error_code:"body.required_fields"}]:recoveryPhase===2?[targets[2]]:targets});
    }
    throw Error("unexpected direct create");
  }
  if(url.pathname.includes("/publication-batches/")){
    const batch_id=url.searchParams.get("batch_id"),empty={batch_id,admitted_product_ids:[],jobs:[]};
    if(options.method==="POST"){check(JSON.stringify(JSON.parse(options.body))==="{}","unexpected seal payload");return Response.json({...empty,status:"sealed"});}
    const row={batch_id,store_id:"b",product_id:record.id,revision:record.revision,site_id:"MLB",requested_site_ids:["MLB"],done:true,state:recoveryPhase===2?"confirmed_not_created":recoveryPhase===3?"success":"not_submitted",retry:-1};
    if(batch_id!==observedBatch||proof==="unregistered")return Response.json({...empty,status:"not_registered"});
    const jobs=proof==="wrong"?[{...row,batch_id:"older"}]:proof==="mixed"?[row,{...row,site_id:"MLM"}]:proof==="duplicate"?[row,row]:proof==="unknown"?[{...row,state:"pending_verify"}]:proof==="omitted"?[{...row,requested_site_ids:["MLB","MLM"]}]:proof==="no-declaration"?[{...row,requested_site_ids:undefined}]:proof==="exact"?[row]:[];
    return Response.json({...empty,status:"registered",store_id:"b",admitted_product_ids:[record.id],jobs});
  }
  if(url.pathname.endsWith("/publication-batches")&&options.method==="POST"){
    creates++;
    const {batch_id,settings,items}=JSON.parse(options.body);
    check(items.length===1&&items[0].product_id===record.id,"invalid queued item");
    if(settings.store_id==="a"&&settings.site_ids[0]==="MLB")return Response.json({error:"缺少葡语站点标题"},{status:422});
    if(settings.store_id==="a")throw new TypeError("fixture lost response");
    if(recoveryPhase===2){
      observedBatch=batch_id;
      if(items[0].expected_revision!==record.revision)throw Error("stale retry");
      recoveryPhase=3;
      return Response.json({batch_id});
    }
    if(creates===3)return Response.json({error:"缺少类目"},{status:422});
    observedBatch=batch_id;
    if(creates===4){proof="unregistered";return Response.json({batch_id,all_busy:true,busy:1});}
    if(creates===5){proof="missing";return Response.json({batch_id});}
    recoveryPhase=1;record={...record,revision:record.revision+1};
    return Response.json({batch_id});
  }
  throw Error("unexpected fixture fetch "+url.pathname);
};
window.answerConfirmation=()=>true;
let resolvePreference;
bindTitlePreference({read:()=>new Promise(resolve=>resolvePreference=resolve),write:async()=>{throw Error("unexpected title setting write")}});
localStorage.removeItem("una-seller:workbench-split:products");
localStorage.removeItem("una-seller:workbench-split:products:view");
const root=createRoot(document.querySelector("main"));
const feedback=createFeedback(()=>{});
const mount=()=>flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
  React.createElement(OwnProductsPage,{initialSelectedId:"own-incomplete",onDirtyChange:v=>{dirty=v;},onRegisterSave:()=>{},
  onRequestLeave:(action,isDirty)=>{if(isDirty)throw Error("unexpected dirty navigation");action();}}))));
const q=s=>document.querySelector(s);
const check=(ok,message)=>{if(!ok)throw Error(message);};
const waitFor=async(fn,message)=>{for(let i=0;i<200;i++){if(fn())return;await new Promise(r=>setTimeout(r,10));}throw Error("Timed out: "+message);};
const findButton=text=>[...document.querySelectorAll("button")].find(n=>n.textContent.trim()===text);
const click=text=>{const el=findButton(text);check(el&&!el.disabled,"missing or disabled: "+text);flushSync(()=>el.click());};
const set=(el,value)=>{check(el&&!el.disabled,"missing or disabled input");flushSync(()=>{
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,value);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement?"change":"input",{bubbles:true}));
});};
const selectTarget=key=>{const el=[...document.querySelectorAll("select")].find(n=>[...n.options].some(o=>o.value==="a:MLB"));set(el,key);};
const run=async()=>{
  mount();
  await waitFor(()=>reads===1&&q(".listing-active-title textarea"),"initial product");
  check(document.body.textContent.includes("正在读取云端标题偏好"),"editor did not explain unconfirmed choice");
  resolvePreference({mode:"localized",revision:1});
  await waitFor(()=>!document.body.textContent.includes("正在读取云端标题偏好"),"confirmed preference did not clear editor hint");
  set(q(".listing-active-title textarea"),"");
  await waitFor(()=>dirty&&!q(".workbench-save-bar button").disabled,"incomplete draft should be saveable");
  flushSync(()=>q(".workbench-save-bar button").click());
  await waitFor(()=>writes===1&&!dirty&&document.body.textContent.includes("已保存到产品箱"),"incomplete save");
  check(lastBody.expected_revision===7&&lastBody.listing_fields.titles.en==="","save invented a title or revision");
  check(creates===0,"saving created a publication");
  flushSync(()=>root.render(null));mount();
  await waitFor(()=>reads===2&&q(".listing-active-title textarea"),"reopened product");
  check(q(".listing-active-title textarea").value===""&&!dirty,"incomplete draft failed to reopen");
  click("准备刊登");
  await waitFor(()=>findButton("确认刊登")&&!findButton("确认刊登").disabled,"missing title must not disable click");
  const seal=async()=>{
    await waitFor(()=>findButton("封存未登记批次")&&!findButton("封存未登记批次").disabled,"explicit seal not offered");
    check(findButton("确认刊登")?.disabled,"unregistered wrongly unlocked");
    click("封存未登记批次");
    await waitFor(()=>findButton("确认刊登")&&!findButton("确认刊登").disabled,"sealed did not permit fresh approval");
  };
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("缺少葡语站点标题"),"first target failure");
  click("刷新目标");await seal();
  selectTarget("a:MLM");
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("待核实，请勿重发")&&findButton("确认刊登")?.disabled,"unknown result must block resend");
  await waitFor(()=>[...document.querySelectorAll("select")].some(n=>!n.disabled&&[...n.options].some(o=>o.value==="a:MLB")),"target refresh complete");
  selectTarget("a:MLB");
  check(findButton("确认刊登").disabled,"same store unknown reservation not blocked");
  selectTarget("b:MLB");
  await waitFor(()=>!findButton("确认刊登").disabled,"unrelated store incorrectly blocked");
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("缺少类目"),"unrelated store reason");
  click("刷新目标");await seal();
  check(creates===3,"unexpected replay count "+creates);
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("本次未新建任务")&&findButton("确认刊登")?.disabled,"all busy is not a failed or accepted batch");
  click("刷新目标");await seal();
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("已提交后台")&&findButton("确认刊登")?.disabled,"queued without a platform result");
  for(const mode of ["missing","wrong","duplicate","mixed","unknown","omitted","no-declaration"]){
    proof=mode;click("刷新目标");
    await waitFor(()=>!findButton("刷新目标").disabled,"receipt refresh did not finish "+mode);
    check(findButton("确认刊登").disabled&&creates===5,"unsafe readback unlocked "+mode);
  }
  proof="exact";click("刷新目标");
  await waitFor(()=>findButton("确认刊登")&&!findButton("确认刊登").disabled,"verified not-sent did not release");
  click("确认刊登");
  await waitFor(()=>document.body.textContent.includes("已确认未创建")&&!findButton("确认刊登"),"definitive rejection displayed");
  check(creates===6,"rejection unexpectedly resent");
  flushSync(()=>root.render(null));mount();
  await waitFor(()=>reads>=3&&q(".listing-active-title textarea"),"reopened rejected product");
  click("准备刊登");
  await waitFor(()=>document.body.textContent.includes("已确认未创建"),"durable rejection history");
  check(!findButton("确认刊登")&&creates===6,"old approval available after release");
  recoveryPhase=2;proof="exact";
  click("刷新目标");
  await waitFor(()=>findButton("确认刊登")&&!findButton("确认刊登").disabled,"new approval available");
  click("确认刊登");
  await waitFor(()=>successReads>=1&&document.body.textContent.includes("官方商品身份已确认")&&!findButton("读取官方结果")?.disabled,"fresh explicit retry survives target refresh");
  check(!findButton("确认刊登")&&creates===7,"successful attempt must not offer another create");
  flushSync(()=>root.render(null));mount();
  await waitFor(()=>reads>=4&&q(".listing-active-title textarea"),"reopened successful product");
  click("准备刊登");
  await waitFor(()=>successReads>=2&&document.body.textContent.includes("官方商品身份已确认")&&findButton("读取官方结果"),"durable success after reopen");
  check(!findButton("确认刊登")&&creates===7,"reopening success offered or issued another create");
  document.body.dataset.result="pass";
};
void run().catch(error=>{document.body.dataset.result="fail";const el=document.createElement("pre");el.textContent=error.stack||String(error);document.body.append(el);});
`;
test("product-box incomplete save/reopen and target-specific publication feedback in Chromium",{timeout:45_000},async()=>{
  const profile=await mkdtemp(join(tmpdir(),"una-incomplete-own-"));
  const server=await createServer({
    server:{port:0},
    optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[{
      name:"incomplete-own-fixture",enforce:"pre",
      resolveId(id){
        if(id==="./auth")return "\0incomplete-own-auth";
        if(id==="/incomplete-own-fixture.js")return "\0incomplete-own-fixture.js";
      },
      load(id){
        if(id==="\0incomplete-own-auth")return 'const lifetime=new AbortController().signal; export const authLifetime=()=>lifetime; export const getAccessToken=async()=>"fixture"; export const rejectSession=()=>{};';
        if(id==="\0incomplete-own-fixture.js")return incompleteOwnProductFixture;
      },
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/incomplete-own")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/incomplete-own-fixture.js"></script></body></html>'));
      });}
    }]
  });
  try{
    await server.listen();
    const port=server.httpServer.address().port;
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    const {stdout}=await promisify(execFile)(chrome,["--headless","--no-sandbox","--disable-background-networking","--user-data-dir="+profile,"--dump-dom","--virtual-time-budget=20000","http://127.0.0.1:"+port+"/incomplete-own"],{timeout:35000});
    assert.ok(stdout.includes('data-result="pass"'),stdout.slice(-3000));
  }finally{
    await server.close();
    await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});
  }
});
