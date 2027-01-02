import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { promisify } from "node:util";
import { createServer, build } from "vite";
import { createServer as createHttpServer } from "node:http";

import { createHash } from "node:crypto";

const DS06C_BASELINE_BLOBS = {editor:"2ce00c5870c853531699c2d728371b6bc0293d0f",ux:"5122b6d273516dac450dfba66d7330b1c643876b",parent:"92dc5dd5363aedc1641c0b4dccc1e5373451a43c"};

const fixture = String.raw`
import "/tests/fixtures/answerConfirmation.mjs";
import React, { useLayoutEffect, useState, useSyncExternalStore } from "react";
import { createProductDraftStore } from "/src/productDraftStore.ts";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import ListingFieldsEditor from "/src/ListingFieldsEditor.tsx";
import { createFeedback } from "/src/operationFeedback.ts";
import { OperationFeedbackContext } from "/src/operationFeedbackContext.ts";
import PublishedListingEditor from "/src/PublishedListingEditor.tsx";
import PublishedListingsPage from "/src/PublishedListingsPage.tsx";
import PublishedListingView from "/src/PublishedListingView.tsx";
import { usePublishedDraftGuard } from "/src/publishedDraftGuard.ts";
import { createCopyTaskStore } from "/src/copyTaskStore.ts";
import { createBackgroundTaskStore } from "/src/backgroundTaskStore.ts";
import ListingSyncMonitor from "/src/ListingSyncMonitor.tsx";
import CopyBatchActions from "/src/CopyBatchActions.tsx";
import BackgroundTaskIsland from "/src/BackgroundTaskIsland.tsx";
import { initialListingFields, validateListingFields } from "/src/listingFields.ts";
import { setSiteTitleMode } from "/src/titleModePreference.ts";
import OwnProductsPage from "/src/OwnProductsPage.tsx";
import ProductShortcutSettings from "/src/ProductShortcutSettings.tsx";
import { readProductShortcuts } from "/src/productEditorShortcuts.ts";
import { PublicationOwner } from "/src/publicationReceipts.ts";
import { getAssetSignedRead, getAssetThumbnail, localThumbnailUsage } from "/src/ownProducts.ts";
import SourceProductLink, { SourceProductHeading } from "/src/SourceProductMaterials.tsx";
import ListingGalleryWall from "/src/ListingGalleryWall.tsx";
import "/src/styles.css";
import "/src/workbench.css";

const fields = [
  { id: "BRAND", name: "Brand", value_type: "string", tags: { required: true } },
  { id: "MODEL", name: "Model", value_type: "string", tags: { required: true } },
  { id: "COUNT", name: "Count", value_type: "number", tags: { new_required: true } },
  { id: "CAPACITY", name: "Capacity", value_type: "number_unit", tags: { required: true },
    allowed_units: [{ id: "l", name: "L" }] },
  { id: "MATERIAL", name: "Material", value_type: "list", values: [{ id: 200, name: "Glass" }] },
  { id: "EMPTY_LIST", name: "Empty List", value_type: "list" },
  { id: "PACKAGE_WEIGHT", name: "Package weight", value_type: "number_unit", tags: { required: true, hidden: true },
    default_unit: "g" },
];
const master = "For home use.";
const originalDigest = "a".repeat(64);
const revisedDigest = "b".repeat(64);
let staleAutomationResolve, staleAutomationSignal;
let staleAutomationCalls = 0;
const listingWrites=[];
window.fetch = (path, options) => {
  const url = new URL(path, location.href);
  if (url.pathname === "/api/v1/products/ai-copy") {
    aiRequest = JSON.parse(options.body);
    if (options.method !== "POST" || !options.headers.Authorization) throw Error("missing AI method/auth");
    if (aiMode === "wait") return new Promise((_, reject) => options.signal.addEventListener("abort", () => {
      aiCancelled = true;
      reject(options.signal.reason);
    }, { once: true }));
    if (aiMode === "late") return new Promise(resolve => {
      options.signal.addEventListener("abort", () => { aiCancelled = true; }, { once: true });
      const result = aiRequest.operation === "english"
        ? { description: "Obsolete description", selling_points: ["Obsolete point"], missing_facts: [] }
        : { titles: { en: "Obsolete title", es: "Viejo", pt: "Antigo" } };
      lateAI = () => new Promise(consumed => {
        const response = Response.json(result);
        const read = response.json.bind(response);
        response.json = async () => {
          const data = await read();
          consumed();
          return data;
        };
        resolve(response);
      });
    });
    if (aiMode === "error") return Promise.resolve(Response.json({ error: "AI fixture unavailable" }, { status: 502 }));
    if (aiRequest.operation === "titles") return Promise.resolve(Response.json({
      titles: { en: "Refined Glass Pitcher " + "X".repeat(45), es: "é".repeat(61), pt: "Jarra de vidro" },
    }));
    if (aiRequest.operation === "english") return Promise.resolve(Response.json({
      description: "For home use.", selling_points: ["Glass body"], missing_facts: ["Capacity"],
    }));
    if (aiRequest.operation === "translate") return Promise.resolve(Response.json({
      es: "Cuerpo de vidrio\n\nPara el hogar.", pt: "Corpo de vidro\n\nPara uso doméstico.",
      source_digest: originalDigest, review_terms: ["Glass body"],
    }));
    throw Error("unexpected AI operation");
  }
  if (url.pathname === "/api/v1/categories/predict") {
    return Promise.resolve(Response.json({ items: [{ category_id: "CBT2", category_name: "Other", domain_name: "Mixed",
      path: [{ id: "CBT1", name: "Home" }, { id: "CBT2", name: "Other" }], path_zh: ["家居", "Other"] }] }));
  }
  if(url.pathname.endsWith("/action")){
    const action=JSON.parse(options.body);
    listingWrites.push([url.pathname,action]);
    if(action.kind==="stock_nodes")return Promise.resolve(Response.json({state:"verified",locations:[
      {store_id:"W1",network_node_id:"N1",quantity:3},{store_id:"W2",network_node_id:"N2",quantity:14}
    ]}));
    if(url.pathname.includes("MLBguardA")&&JSON.parse(options.body).kind==="resume")
      return Promise.resolve(Response.json({state:"pending",message:"等待回读"}));
    return Promise.resolve(Response.json(url.pathname.includes("MLBguardB")?{state:"rejected",message:"平台拒绝修改"}:{state:"verified"}));
  }
  if (url.pathname.endsWith("/price-automation")) {
    const listingId = url.pathname.split("/").at(-2);
    if (listingId === "MLB1") return Promise.resolve(Response.json({
      item_id: listingId, state: "inactive", checked_at: "2026-12-14T05:00:00Z",
    }));
    if (listingId === "MLB2") return Promise.resolve(Response.json({
      item_id: listingId, state: "protected",
      automation: { status: "PAUSED", item_rule: { rule_id: "INT_EXT" }, min_price: 10, max_price: 20 },
      checked_at: "2026-12-14T05:00:00Z",
    }));
    if (listingId === "MLB6") {
      staleAutomationCalls++;
      if (staleAutomationCalls === 1) {
        staleAutomationSignal = options.signal;
        return new Promise(resolve => { staleAutomationResolve = resolve; });
      }
      return Promise.resolve(Response.json({ item_id: listingId, state: "protected", automation: { status: "ACTIVE" } }));
    }
    if (listingId === "MLB5") return Promise.resolve(Response.json({
      item_id: listingId, state: "not_applicable", checked_at: "2026-12-14T05:00:00Z",
    }));
    if (listingId === "MLB3") return Promise.resolve(Response.json({ error: "fixture rate limited", code: "listing_rate_limited" }, { status: 429 }));
    if (listingId === "MLB4") return Promise.resolve(Response.json({
      item_id: listingId, state: "inactive", checked_at: "2026-12-14T05:00:00Z",
    }));
    return Promise.resolve(Response.json({ error: "fixture unavailable" }, { status: 502 }));
  }
  const id = url.searchParams.get("category_id");
  if (id === "CBT4") return Promise.resolve(Response.json({ error: "upstream failed" }, { status: 502 }));
  if (!options.headers.Authorization) throw Error("missing bearer");
  if (id === "MLB771") {
    return Promise.resolve(Response.json({ category_id: id, path: [{ id, name: "Jarras" }],
      attributes: [
        { id: "BRAND", name: "Marca", value_type: "string", attribute_group_name: "Outros", tags: { required: true } },
        { id: "VALUE_ADDED_TAX", name: "IVA", value_type: "string", attribute_group_name: "Outros", tags: { conditional_required: true } },
        { id: "IMPORT_DUTY", name: "Impuesto interno", value_type: "string", attribute_group_name: "Outros", tags: { conditional_required: true } },
        { id: "BAND_COUNT_FIXTURE", name: "Cantidad de bandas", value_type: "string", attribute_group_name: "Outros", tags: { conditional_required: true } },
        { id: "ITEM_CONDITION", name: "Condição do item", value_type: "list", attribute_group_name: "Outros",
          tags: { required: true }, values: [{ id: "1", name: "Novo" }, { id: "2", name: "Usado" }] },
      ],
      translations_zh: { Jarras: "水壶", Marca: "品牌", Outros: "其他属性", Novo: "全新", Usado: "二手", Generic: "通用" },
    }));
  }
  return Promise.resolve(Response.json({
    category_id: id, technical_specs_verified: true,
    translations_zh: id === "CBT2" ? { Brand: "品牌", Plastic: "塑料", Style: "款式" } : undefined,
    path_zh: id === "CBT2" ? ["家居", "Other"] : undefined,
    technical_requirements: id === "CBT2" ? ["STYLE","READONLY_CODE","SPECIAL_GRID"] : id === "CBT1055" ? ["INTERNAL_MEMORY"] : id === "CBT2002" ? ["MODEL"] : undefined,
    technical_requirement_names: id === "CBT2" ? { STYLE: "Style" } : undefined,
    path: [{ id: "CBT1", name: "Home" }, { id, name: id === "CBT1" ? "Jugs" : "Other" }],
    attributes: id === "CBT1" ? fields : id === "CBT2" ? [
      fields.find(rule => rule.id === "BRAND"),
      { ...fields.find(rule => rule.id === "CAPACITY"), allowed_units: [{ id: "ml", name: "mL" }] },
      { ...fields.find(rule => rule.id === "MATERIAL"), values: [{ id: 300, name: "Plastic" }] },
      {id:"READONLY_CODE",name:"Read-only code",value_type:"string",tags:{read_only:true}},
      {id:"SPECIAL_GRID",name:"Special grid",value_type:"string",tags:{size_grid_required:true}},
    ] : id === "CBT1055" ? [
      {id:"IS_DUAL_SIM",name:"Is Dual SIM",hierarchy:"PARENT_PK",value_type:"boolean",tags:{required:true},
        values:[{id:"242084",name:"No"},{id:"242085",name:"Yes"}]},
      {id:"COLOR",name:"Color",hierarchy:"CHILD_PK",value_type:"string",tags:{required:true,allow_variations:true},
        values:[{id:"52049",name:"Black"},{id:"52055",name:"White"},{id:"52028",name:"Blue"}]},
      {id:"INTERNAL_MEMORY",name:"Internal memory",hierarchy:"CHILD_PK",value_type:"number_unit",
        allowed_units:[{id:"GB",name:"GB"},{id:"MB",name:"MB"}]},
      {id:"MAIN_COLOR",name:"Main color",hierarchy:"CHILD_DEPENDENT",value_type:"list",values:[{id:"2450295",name:"Black"}]},
    ] : id === "CBT1066" ? [
      {id:"PACKAGE_WEIGHT",name:"Package weight",hierarchy:"CHILD_PK",value_type:"number_unit",tags:{hidden:true},
        allowed_units:[{id:"g",name:"g"}]},
      {id:"PACKAGE_LENGTH",name:"Package length",hierarchy:"PARENT_PK",value_type:"number_unit",
        allowed_units:[{id:"in",name:"in"}]},
    ] : id==="CBT2001" ? [{id:"MODEL",name:"Model",value_type:"string",tags:{read_only:true}}]
      : id==="CBT2003" ? [{id:"MODEL",name:"Model",value_type:"string"}]
      : id==="CBT2004" ? [
          {id:"MODEL",name:"Model",hierarchy:"CHILD_PK",value_type:"string",tags:{variation_attribute:true}},
          {id:"COLOR",name:"Color",hierarchy:"CHILD_PK",value_type:"string",tags:{allow_variations:true}}
        ]
      : [],
  }));
};
let editor, working, aiRequest, aiCancelled, aiMode, lateAI, saveAccepted, reloadSaved, setEditorDisabled, setEditorValue;
function Fixture() {
  const [store] = useState(() => createProductDraftStore({title:"Sample Jug",description:"",notes:"",listing_fields:initialListingFields({
    category_id: "CBT1", category_path: "Home / Jugs",
    weight_g: "", model:"Legacy Model", length_cm:"20",width_cm:"15",height_cm:"20",
    titles: { en: "Sample Jug", es: "", pt: "" },
  })}));
  const value=useSyncExternalStore(store.subscribe,store.getSnapshot).listing_fields;
  const setValue=next=>{const current=store.getSnapshot();store.reset({...current,listing_fields:typeof next==="function"?next(current.listing_fields):next});};
  const [saved, setSaved] = useState(undefined);
  const [revision, setRevision] = useState(1);
  const [editorKey, setEditorKey] = useState(1);
  const [disabled, setDisabled] = useState(false);
  setEditorDisabled = setDisabled;
  setEditorValue = setValue;
  editor = value;
  working = value.category_attributes ?? [];
  saveAccepted = () => {
    const next = JSON.parse(JSON.stringify(editor));
    if (next.descriptions) next.description_translation = { ...next.description_translation,
      en_digest: next.descriptions.en === master ? originalDigest : revisedDigest };
    setSaved(next);
    setValue(next);
    setRevision(n => n + 1);
  };
  reloadSaved = () => {
    setValue(initialListingFields(JSON.parse(JSON.stringify(saved))));
    setEditorKey(n => n + 1);
  };
  return React.createElement(ListingFieldsEditor, {
    key: editorKey, store, aiSaved: saved, disabled,
    aiProduct: { source_product_id: "fixture-product", expected_revision: revision },
  });
}
const assert = (condition, message) => { if (!condition) throw Error(message); };
const loaded = async (selector, text) => {
  for (let i = 0; i < 120; i++) {
    const result = [...document.querySelectorAll(selector)].find(node => node.textContent.includes(text));
    if (result) return result;
    await new Promise(resolve => setTimeout(resolve, 12));
  }
  throw Error("Timed out: " + text);
};
const input = (node, value) => flushSync(() => {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(node), "value").set;
  setter.call(node, value);
  node.dispatchEvent(new Event(node instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
});
const switchCategory = id => input(document.querySelector('input[placeholder="例如 CBT12345"]'), id);
try {
  const root = createRoot(document.querySelector("main"));
  const feedback = createFeedback(() => {});
  const settleDialog = () => new Promise(resolve=>setTimeout(resolve,0));
  const click = async (selector, text) => {
    const button = await loaded(selector, text);
    flushSync(() => button.click());
    await settleDialog();
  };
  const published = { id: "MLB1", category_id: "MLB771", description: "Fixture details",
    attributes: [{ id: "BRAND", value_name: "Generic" }, { id: "ITEM_CONDITION", value_name: "Novo" }],
    cbt_category_path: { original: ["Home", "Other"], zh: ["家居", "其他"] } };
  if(window.fixtureMode==="editor") {

  flushSync(() => root.render(React.createElement(OperationFeedbackContext.Provider, {
    value: feedback,
  }, React.createElement(Fixture))));
  const targetLabel=await loaded("label","目标净回款（USD）");
  input(targetLabel.querySelector("input"),"12.3456");
  assert(editor.pricing.mode==="manual" && editor.target_net_proceeds_usd==="12.3456","product input did not switch to manual");
  const restoreProduct=[...document.querySelectorAll("button")].find(n=>n.textContent==="恢复自动计算");
  flushSync(()=>restoreProduct.click());
  assert(editor.pricing.mode==="auto" && editor.pricing.restore_auto && editor.target_net_proceeds_usd==="","product restore did not clear manual override");
  const brand = await loaded("label", "Brand");
  const packageWeight = await loaded("label", "重量（g） · 必填");
  assert(packageWeight.querySelector("input").getAttribute("aria-required") === "true",
    "official package weight requirement was not shown on the unique package field");
  assert(![...document.querySelectorAll("label")].some(node => node.textContent.includes("Package weight")),
    "PACKAGE_WEIGHT was duplicated in the generic category attribute form");
  const deferredPackage = [...document.querySelectorAll("p")].find(node => node.textContent.includes("必填项，刊登前核实"));
  assert(!deferredPackage || !deferredPackage.textContent.includes("Package weight"),
    "hidden but explicitly managed PACKAGE_WEIGHT was incorrectly deferred as unsupported");
  input(packageWeight.querySelector("input"), "250");
  assert(editor.weight_g === "250" && !working.some(field => field.id === "PACKAGE_WEIGHT"),
    "package measurement did not use the dedicated single source of truth");
  assert(brand.querySelector("input").getAttribute("aria-required") === "true", "required text missing");
  assert((await loaded("label","Model · 必填")).querySelector("input").getAttribute("aria-required")==="true","official MODEL required flag lost");
  await loaded("small","官方 MODEL 必填，请在官方属性或变体规格填写");
  assert(![...document.querySelectorAll("label")].some(n=>n.textContent.includes("型号（基础参考）")),"duplicate editable MODEL");
  await loaded("small","已保存基础型号（只读参考）：Legacy Model");
  assert(editor.model==="Legacy Model","legacy model modified by rule load");
  assert(document.querySelector(".listing-weight-hint").textContent.includes("1.00kg"),"volumetric hint missing");
  assert(document.querySelector(".listing-package-summary").textContent==="250g · 20×15×20cm · 抛重 1.00kg","package summary wrong");
  const optional=[...document.querySelectorAll("details.listing-attribute-group")].find(n=>n.querySelector("summary").textContent.includes("其他属性"));
  assert(optional&&!optional.open,"optional attributes should start collapsed");
  flushSync(()=>optional.querySelector("summary").click());
  assert(optional.open,"optional attribute disclosure cannot open");
  assert((await loaded("label", "Count")).querySelector("input").getAttribute("aria-required") === "true", "new_required number missing");
  input(brand.querySelector("input"), "Sample Brand");
  input((await loaded("label", "Count")).querySelector("input"), "3");
  input((await loaded("label", "Material")).querySelector("select"), "200");
  input((await loaded("label", "Capacity")).querySelector("input"), "1.5");
  input((await loaded("label", "Capacity 单位")).querySelector("select"), "l");
  await loaded("p", "存在特殊官方要求");
  assert(![...document.querySelectorAll("label")].some(node => node.textContent.includes("Empty List")), "missing enumeration became editable");
  const draft = initialListingFields({ category_attributes: working }, undefined, "Sample Jug");
  assert(draft.category_attributes.find(v => v.id === "MATERIAL").value_id === "200", "option ID missing");
  assert(draft.category_attributes.find(v => v.id === "CAPACITY").unit_id === "l", "unit ID missing");
  assert(validateListingFields(draft) === "", "valid work draft rejected");
  assert(validateListingFields(initialListingFields(null, undefined, "Old Draft")) === "", "legacy draft rejected");
  for (const [language, key, title] of [["西语 MX", "es", "Jarra"], ["葡语 BR", "pt", "Jarro"]]) {
    const tab = await loaded("button", language);
    flushSync(() => tab.click());
    input(document.querySelector(".listing-active-title textarea"), title);
    assert(editor.titles[key] === title && editor.category_id === "CBT1" && editor.category_path === "Home / Jugs",
      "non-English title edit cleared the confirmed category");
  }
  const englishTab = await loaded("button", "英语 EN");
  flushSync(() => englishTab.click());
  input(document.querySelector(".listing-active-title textarea"), "Sample Pitcher");
  assert(editor.titles.en === "Sample Pitcher" && editor.category_id === "" && editor.category_path === "",
    "English title edit kept the old category");
  const reopened = initialListingFields(JSON.parse(JSON.stringify(editor)));
  assert(reopened.category_id === "" && reopened.category_path === "" &&
    JSON.stringify(reopened.category_attributes) === JSON.stringify(draft.category_attributes),
    "draft round trip lost historical attributes or restored the category");
  switchCategory("CBT2");
  await loaded("small", "历史参考（CBT1）：Sample Brand");
  const newBrand = (await loaded("label", "品牌 · Brand")).querySelector("input");
  await loaded("p", "家居 / Other");
  await loaded("p", "Home / Other");
  const deferredTechnical = await loaded("p", "款式 · Style");
  assert(deferredTechnical.textContent.includes("必填项，刊登前核实")&&
    deferredTechnical.textContent.includes("Read-only code（平台依赖／只读")&&
    deferredTechnical.textContent.includes("Special grid（暂无可编辑控件"),"required technical fields without editable controls were omitted");
  await loaded("option", "塑料 · Plastic");
  await loaded("small","当前已读取规则未标记 MODEL 必填");
  assert((await loaded("label","型号（基础参考）")).querySelector("input").value==="Legacy Model","legacy model fallback lost");
  assert(![...document.querySelectorAll("label")].some(node=>node.textContent.includes("Model · 必填")),"MODEL required status leaked across categories");
  assert(newBrand.value === "" && working.length === 4 && working.every(field => field.category_id === "CBT1"),
    "changing category accepted or lost historical values");
  assert((await loaded("label", "Material")).querySelector("select").value === "", "historical enum was applied to the wrong category");
  assert((await loaded("label", "Capacity 单位")).querySelector("select").value === "", "historical unit was applied to the wrong category");
  await loaded("small", "待核实：请选择该类目的官方选项");
  await loaded("small", "待核实：请选择官方单位");
  const reuseButtons = [...document.querySelectorAll("button")].filter(node => node.textContent.trim() === "沿用此值");
  assert(reuseButtons.length === 1, "incompatible choices must not be offered for reuse");
  flushSync(() => reuseButtons[0].click());
  assert(newBrand.value === "Sample Brand" &&
    working.some(field => field.category_id === "CBT2" && field.id === "BRAND" && field.value === "Sample Brand") &&
    working.filter(field => field.category_id === "CBT1").length === 4,
    "deliberate confirmation did not save a separate current-category value");
  const translatedOption = (await loaded("label", "Material")).querySelector("select");
  input(translatedOption, "300");
  assert(working.some(field => field.category_id === "CBT2" && field.id === "MATERIAL" &&
    field.value_id === "300" && field.value === "Plastic"), "translated enum altered the official value");
  await loaded("summary", "当前未采用的已填属性");
  switchCategory("CBT3");
  await loaded("p", "官方未返回可用属性");
  switchCategory("CBT4");
  await loaded('[role="alert"]', "仍可保存工作稿");
  flushSync(() => [...document.querySelectorAll("button")].find(node => node.textContent.includes("推荐 CBT 类目")).click());
  const suggestion = await loaded(".category-suggestion-list button", "家居 / Other");
  assert(suggestion.textContent.includes("Home / Other"), "suggestion lost its official path");
  flushSync(() => suggestion.click());
  assert(editor.category_id === "CBT2" && editor.category_path === "Home / Other", "translated prediction altered confirmed official data");
  const beforeAI = JSON.stringify(editor);
  await click("button", "AI 优化标题");
  await loaded("small", "已超过 60 字符");
  assert(JSON.stringify(editor) === beforeAI, "generation applied unapproved content");
  assert(aiRequest.source_product_id === "fixture-product" && aiRequest.operation === "titles" &&
    aiRequest.expected_revision === 1 && Object.keys(aiRequest).length === 3, "title request sent unsaved metadata");
  const candidateTab = '[aria-label="候选文案语言"] button';
  await click(candidateTab, "西语 MX");
  const adoptTitle = await loaded("button", "采纳标题");
  assert(adoptTitle.disabled, "61-char Spanish candidate eligible for adoption");
  const editableTitle = (await loaded("label", "候选标题")).querySelector("textarea");
  input(editableTitle, "e\u0301".repeat(59) + "!");
  await loaded("small", "60 / 60 字符");
  assert(!adoptTitle.disabled, "60-char NFC Spanish title unavailable");
  flushSync(() => adoptTitle.click());
  assert(editor.titles.es === "é".repeat(59) + "!" && editor.category_id === "CBT2" &&
    editor.category_path === "Home / Other", "Spanish adoption modified the category or persisted decomposed text");
  await click(candidateTab, "英语 EN");
  const englishAdoptTitle = await loaded("button", "采纳标题");
  assert(englishAdoptTitle !== adoptTitle && !adoptTitle.isConnected, "candidate input group was reused across languages");
  assert(!englishAdoptTitle.disabled, "English title longer than 60 should only warn");
  input((await loaded("label", "候选标题")).querySelector("textarea"), "Refined Glass Pitcher");
  const history = JSON.stringify(editor.category_attributes);
  let confirmed = false, dialogCount = 0;
  window.answerConfirmation = message => {
    dialogCount++;
    assert(message === "采纳新的英文标题会清空当前 CBT 类目及路径，但已填写属性会保留为历史参考。", "wrong confirmation message");
    return confirmed;
  };
  await click("button", "采纳标题");
  assert(editor.titles.en === "Sample Pitcher" && editor.category_id === "CBT2" && dialogCount === 1,
    "cancelled English candidate applied");
  confirmed = true;
  await click("button", "采纳标题");
  assert(editor.titles.en === "Refined Glass Pitcher" && editor.category_id === "" && editor.category_path === "" &&
    JSON.stringify(editor.category_attributes) === history && dialogCount === 2,
    "confirmed English candidate lost history or failed to clear category");

  assert((await loaded("button", "翻译详情至 MX/BR")).disabled, "translation enabled before saving an English master");
  await click("button", "AI 生成英文详情");
  await loaded("li", "Capacity");
  assert(aiRequest.operation === "english" && !editor.descriptions &&
    ![...document.querySelectorAll("label")].some(node => node.textContent.includes("候选西语详情")),
    "English-only generation created regional copy or overwrote saved descriptions");
  const copied = [];
  Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => copied.push(text) } });
  await click("button", "单独采纳英文卖点");
  assert(editor.bullet_points.length === 1 && editor.bullet_points[0] === "Glass body" &&
    !editor.descriptions, "selling points were not adopted independently");
  await click("button", "复制候选英文详情");
  assert(copied[0] === master && !editor.descriptions, "English description candidate was combined with selling points or saved itself");
  await click("button", "采纳英文详情");
  assert(editor.descriptions.en === master && editor.descriptions.es === "" && editor.descriptions.pt === "",
    "English adoption changed regional descriptions");
  assert((await loaded("button", "翻译详情至 MX/BR")).disabled, "unsaved English could be translated");
  flushSync(() => saveAccepted());
  assert(![...document.querySelectorAll("label")].some(node => /候选标题|候选英文详情|英文卖点候选/.test(node.textContent)),
    "old title, English description or selling points survived revision change");
  assert(editor.descriptions.en === master && editor.bullet_points[0] === "Glass body", "revision invalidation changed adopted fields");
  await loaded('[role="status"]', "旧版 AI 候选已作废，请重新生成");
  await click("button", "翻译详情至 MX/BR");
  await loaded("li", "Glass body");
  assert(aiRequest.operation === "translate" && aiRequest.expected_revision === 2 &&
    Object.keys(aiRequest).length === 3 && editor.descriptions.es === "",
    "translation sent client text, used an older revision or automatically adopted");
  await click("button", "复制候选西语详情");
  assert(copied[1] === "Cuerpo de vidrio\n\nPara el hogar." && editor.descriptions.es === "",
    "regional copy changed product fields");
  await click("button", "采纳西语详情");
  assert(editor.descriptions.es === copied[1] && editor.descriptions.pt === "" &&
    editor.description_translation.es_source_digest === originalDigest &&
    !editor.description_translation.pt_source_digest, "Spanish adoption affected Portuguese or lost source");
  await click(candidateTab, "葡语 BR");
  await click("button", "采纳葡语详情");
  assert(editor.descriptions.pt === "Corpo de vidro\n\nPara uso doméstico." &&
    editor.description_translation.pt_source_digest === originalDigest, "Portuguese adoption lost its source");
  // Regenerate current-revision candidates before checking the display mode.
  await click("button", "AI 优化标题");
  await loaded("label", "候选标题");
  assert(aiRequest.expected_revision === 2, "new title generation did not use current revision");
  await click("button", "AI 生成英文详情");
  await loaded("label", "候选英文详情");
  await click(candidateTab, "葡语 BR");
  // Switch while both the product editor and AI candidate are on Portuguese.
  const editorTabs = '[aria-label="标题与详情语言"] button';
  await click(editorTabs, "葡语 BR");
  const oldTitle = document.querySelector(".listing-active-title textarea");
  const oldDescription = document.querySelector('textarea[placeholder="填写纯文本商品描述"]');
  oldDescription.focus();
  const beforeModeSwitch = JSON.stringify(editor);
  const beforeAIRequest = aiRequest;
  flushSync(() => setSiteTitleMode("platform_auto"));
  await loaded("legend", "英文商品详情");
  assert(!document.querySelector('[aria-label="标题与详情语言"]') &&
    !document.querySelector('[aria-label="候选文案语言"]') &&
    ![...document.querySelectorAll("button")].some(node => node.textContent.includes("翻译详情至 MX/BR")),
    "auto mode exposed language tabs or regional translation");
  assert(!oldTitle.isConnected && !oldDescription.isConnected, "auto mode reused a regional input");
  assert(document.querySelector(".listing-active-title textarea").value === editor.titles.en &&
    document.querySelector('textarea[placeholder="填写纯文本商品描述"]').value === editor.descriptions.en,
    "auto mode did not bind both fields to English");
  assert(JSON.stringify(editor) === beforeModeSwitch && aiRequest === beforeAIRequest,
    "mode switch changed saved fields or issued an AI request");
  await loaded("label", "候选英文标题");
  await loaded("label", "候选英文详情");
  assert(![...document.querySelectorAll("label")].some(node =>
    /候选西语详情|候选葡语详情/.test(node.textContent)), "auto mode exposed regional AI candidates");
  input(document.querySelector('textarea[placeholder="填写纯文本商品描述"]'), "Auto-mode English draft.");
  const before = JSON.parse(beforeModeSwitch);
  assert(editor.descriptions.en === "Auto-mode English draft." &&
    editor.descriptions.es === before.descriptions.es && editor.descriptions.pt === before.descriptions.pt &&
    JSON.stringify(editor.titles) === JSON.stringify(before.titles),
    "English-only description edit clobbered regional data or titles");
  input(document.querySelector('textarea[placeholder="填写纯文本商品描述"]'), before.descriptions.en);
  flushSync(() => setSiteTitleMode("localized"));
  await click(editorTabs, "葡语 BR");
  assert(document.querySelector(".listing-active-title textarea").value === before.titles.pt &&
    document.querySelector('textarea[placeholder="填写纯文本商品描述"]').value === before.descriptions.pt &&
    JSON.stringify(editor) === beforeModeSwitch, "localized mode failed to restore the regional fields");
  await click(editorTabs, "英语 EN");
  await loaded("button", "重新翻译详情至 MX/BR");
  flushSync(() => saveAccepted());
  input(document.querySelector('textarea[placeholder="填写纯文本商品描述"]'), "Revised English master.");
  await loaded("p", "西语详情可能已过期");
  assert((await loaded("button", "重新翻译详情至 MX/BR")).disabled, "unsaved English revision can be translated");
  flushSync(() => saveAccepted());
  flushSync(() => reloadSaved());
  await loaded("p", "西语详情可能已过期");
  await loaded("p", "葡语详情可能已过期");
  assert(editor.descriptions.es === copied[1] && editor.descriptions.pt === "Corpo de vidro\n\nPara uso doméstico." &&
    editor.description_translation.en_digest === revisedDigest, "editing and reloading English lost region copy");
  // Both operations must ignore late provider responses after a save.
  for (const operation of ["AI 优化标题", "AI 生成英文详情"]) {
    aiMode = "late";
    aiCancelled = false;
    lateAI = undefined;
    await click("button", operation);
    assert(typeof lateAI === "function", "late response fixture did not start");
    const adopted = JSON.stringify(editor);
    flushSync(() => saveAccepted());
    await loaded('[role="status"]', "商品版本已变化，已取消旧版本生成");
    assert(aiCancelled, "revision change did not abort old request");
    // Wait for the actual mocked JSON read, then drain promise continuations
    // and give React a task boundary instead of assuming a fixed delay.
    await lateAI();
    await Promise.resolve();
    await Promise.resolve();
    await new Promise(resolve => setTimeout(resolve, 0));
    flushSync(() => {});
    assert(![...document.querySelectorAll("label")].some(node => /候选(?:英文)?标题|候选英文详情|英文卖点候选/.test(node.textContent)),
      "late response restored obsolete candidate: " + operation);
    assert(JSON.stringify(editor) === adopted, "late response changed adopted fields: " + operation);
  }
  aiMode = "wait";
  aiCancelled = false;
  await click("button", "AI 优化标题");
  await click("button", "取消生成");
  await loaded('[role="status"]', "已取消生成");
  assert(aiCancelled, "desktop cancelled without aborting AI fetch");
  aiMode = "error";
  await click("button", "AI 优化标题");
  await loaded('[role="alert"]', "AI fixture unavailable");
  assert(editor.titles.en === "Refined Glass Pitcher", "error changed adopted title");
  // Check missing/readonly and optional official MODEL without disturbing earlier history assertions.
  for(const id of ["CBT2001","CBT2002"]){
    switchCategory(id);
    await loaded("small","官方 MODEL 暂无可编辑入口");
    const baseModel=(await loaded("label","型号（基础参考）")).querySelector("input");
    input(baseModel,"Corrected reference");
    assert(editor.model==="Corrected reference","uneditable official MODEL blocked editing the reference");
    input(baseModel,"Legacy Model");
  }
  switchCategory("CBT2003");
  const optionalModel=(await loaded("label","Model")).querySelector("input");
  await loaded("small","已保存基础型号（只读参考）：Legacy Model");
  assert(optionalModel.closest("details").open&&!document.querySelector('input[placeholder="如有实际型号可填写"]'),
    "optional editable MODEL was hidden or duplicated");
  // Actual SKU path: use an existing variant draft shape, not a fabricated official value.
  switchCategory("CBT2004");
  await loaded("small","已保存基础型号（只读参考）：Legacy Model");
  const beforeVariants=editor.variants;
  flushSync(()=>setEditorValue({...editor,variants:initialListingFields(null,{images:[],bullet_points:[],variants:[{
    attributes:{Color:"Blue"},price:"",currency:"",image_urls:[]
  }]},"Fixture").variants}));
  await click('[role="tab"]',"SKU 变体");
  await loaded(".listing-variant-official strong","Model");
  const skuModel=document.querySelector('input[aria-label="变体 1 Model"]');
  assert(skuModel&&!document.querySelector('input[placeholder="如有实际型号可填写"]'),"SKU MODEL duplicated or missing");
  input(skuModel,"SKU model");
  assert(editor.variants[0].category_attributes.some(f=>f.id==="MODEL"&&f.value==="SKU model")&&editor.model==="Legacy Model",
    "SKU model edit corrupted legacy reference");
  // A source-only refresh must not invalidate the overview or lose the latest source values.
  const sourceStore=createProductDraftStore({title:"",description:"",notes:"",listing_fields:editor});
  const overview=sourceStore.getSkuOverview();
  sourceStore.updateSku(sourceStore.getSkuIds()[0],v=>({...v,price:"45.60",currency:"BRL"}));
  assert(sourceStore.getSkuOverview()===overview&&!("price" in overview[0])&&!("currency" in overview[0]),"source fields invalidated SKU overview");
  assert(sourceStore.applySkuMatrix(overview,[{index:0,fields:overview[0].category_attributes}],[]),"source refresh rejected the unchanged matrix");
  const sourceRow=sourceStore.getSnapshot().listing_fields.variants[0];
  assert(sourceRow.price==="45.60"&&sourceRow.currency==="BRL","matrix lost underlying source values");

  // Start with an inferred optional axis, not an explicitly added one.
  input(skuModel,"");
  input(document.querySelector('input[aria-label="变体 1 Color"]'),"Black");
  const openOptionalColor=async()=>{
    await click(".sku-axis button","+ 添加选项");
    const field=document.querySelector('input[aria-label="新增 COLOR"]');
    assert(field.value==="","stale collapsed color returned");
    return field;
  };
  const collapseOptionalColor=()=>flushSync(()=>document.querySelector(".sku-section").click());
  const oldConfirm=window.answerConfirmation;
  window.answerConfirmation=()=>true;
  await openOptionalColor();
  await click(".sku-common-colors button","蓝 Blue");
  collapseOptionalColor();
  flushSync(()=>document.querySelector('[aria-label="移除 Color Black"]').click());
  await settleDialog();
  assert(!editor.variants.length&&document.querySelector('[aria-label="移除 Color Blue"]'),"last linked option hid pending color");
  input(await openOptionalColor(),"Old before apply");
  collapseOptionalColor();
  await click("button","应用组合（新增 1）");
  assert(editor.variants.length===1&&editor.variants[0].category_attributes.some(f=>f.id==="COLOR"&&f.value==="Blue"),"remaining pending color was not applied");
  const pendingInput=await openOptionalColor();
  await click(".sku-common-colors button","红 Red");
  input(pendingInput,"Old before cancel");
  collapseOptionalColor();
  await click("button","取消待应用选项");
  input(await openOptionalColor(),"Old before removal");
  collapseOptionalColor();
  flushSync(()=>document.querySelector('[aria-label="删除属性 Color"]').click());
  await settleDialog();
  input(document.querySelector('select[aria-label="添加规格属性"]'),"COLOR");
  await openOptionalColor();
  collapseOptionalColor();
  window.answerConfirmation=oldConfirm;
  flushSync(()=>setEditorValue({...editor,variants:beforeVariants}));
  await click('[role="tab"]',"基础与类目属性");
  switchCategory("CBT1066");
  const unsupportedPackage = await loaded("p", "当前类目的包装属性不能由统一包装字段安全映射");
  assert(unsupportedPackage.textContent.includes("Package weight") &&
    unsupportedPackage.textContent.includes("Package length"),
    "SKU-dependent or non-metric PACKAGE_* rules were incorrectly treated as covered by a single global package field");
  switchCategory("CBT1055");
  const commonColor=(await loaded("label","Color · 必填")).querySelector("select");
  assert(commonColor.options.length>1,"single-product official string suggestions missing");
  input((await loaded("label","Is Dual SIM · 必填 · 家族共用")).querySelector("select"),"242085");
  await click('[role="tab"]', "SKU 变体");
  await loaded(".listing-variant-rule-search label", "Color（颜色）");
  assert(![...document.querySelectorAll("p")].some(p=>p.textContent.includes("存在特殊官方要求")),"optional dependent field alone produced a warning");
  await click("button", "+ 添加变体");
  await click("button", "+ 添加变体");
  assert(editor.variants.every(v=>v.available_quantity===99),"new SKU stock not 99");
  await click("button","批量改库存");
  assert((await loaded("button","应用批量修改")).disabled,"batch without selection was actionable");
  flushSync(()=>document.querySelector('input[aria-label="批量选择变体 1"]').click());
  input(document.querySelector('input[aria-label="批量修改值"]'),"0");
  assert(editor.variants[0].available_quantity===99,"batch preview mutated draft");
  await click("button","应用批量修改");
  assert(editor.variants[0].available_quantity===0&&editor.variants[1].available_quantity===99,"stock batch modified wrong rows");
  await click("button","批量改编码");
  input(document.querySelector('.listing-sku-batch select'),"sequence");
  input(document.querySelector('input[aria-label="批量修改值"]'),"SKU-");
  await click("button","全选 SKU");
  await click("button","应用批量修改");
  assert(editor.variants[0].seller_sku==="SKU-1"&&editor.variants[1].seller_sku==="SKU-2","batch sequence failed");
  await click("button","批量改库存");
  await click("button","全选 SKU");
  const oldBatchRows=editor.variants;
  input(document.querySelector('input[aria-label="变体 1 采购成本（¥）"]'),"21.25");
  assert(editor.variants[0].purchase_cost_cny==="21.25","local SKU edit was not recorded");
  assert((await loaded("button","应用批量修改")).disabled,"stale batch remained actionable");
  await loaded('[role="status"]',"SKU 已变化");
  await click("button","取消批量修改");
  assert(editor.variants[0].available_quantity===0&&editor.variants[1].available_quantity===99&&editor.variants[0].purchase_cost_cny==="21.25","stale batch changed data");
  input(document.querySelector('input[aria-label="变体 1 采购成本（¥）"]'),oldBatchRows[0].purchase_cost_cny??"");
  assert(document.querySelectorAll(".listing-sku-main-slot").length===2,"missing per-SKU main slots");
  input(document.querySelector('input[aria-label="变体 1 净回款（$）"]'),"8.1234");
  assert(editor.variants[0].pricing.mode==="manual" && editor.variants[1].pricing.mode==="auto","SKU mode was not independent");
  const restoreSKU=[...document.querySelectorAll("button")].filter(n=>n.textContent==="恢复此 SKU 自动计算")[0];
  flushSync(()=>restoreSKU.click());
  assert(editor.variants[0].pricing.restore_auto && editor.variants[0].target_net_proceeds_usd==="" && editor.pricing.mode==="auto","SKU restore changed product mode or retained override");
  const color1=await loaded(".listing-variant-rule-search label","Color（颜色）");
  assert(color1.querySelector("input"),"bilingual search missing");
  input(color1.querySelector("input"),"黑色");
  const firstColor=document.querySelector('select[aria-label="变体 1 Color"]');
  assert([...firstColor.options].some(o=>o.textContent.includes("Black（黑色）"))&&!([...firstColor.options].some(o=>o.textContent.includes("White"))),"Chinese option filter failed");
  assert(!commonColor.isConnected,"child spec still editable as a shared attribute");
  assert(![...document.querySelectorAll(".listing-variant-official strong, .listing-variant-rule-search label")].some(node=>node.textContent.includes("Main color")),
    "dependent spec rendered as an independent variation axis");
  input(firstColor,"52049");
  input(color1.querySelector("input"),"");
  const secondColor=document.querySelector('select[aria-label="变体 2 Color"]');
  const secondCustom=document.querySelector('input[aria-label="变体 2 Color 自定义值"]');
  input(secondCustom,"黑色");
  await loaded("small","请填写英文规格 · 可保存工作稿，刊登前修正");
  input(secondColor,"52055");
  assert(editor.variants[0].category_attributes[0].value==="Black"&&
    editor.variants[0].category_attributes[0].value_id==="52049"&&
    editor.variants[1].category_attributes[0].value_id==="52055"&&
    working.some(f=>f.id==="IS_DUAL_SIM"&&f.value==="Yes"&&f.value_id==="242085"),
    "official child and parent options did not retain the unmodified English values and IDs");
  input(document.querySelector('input[aria-label="变体 1 Internal memory"]'),"64.0");
  input(document.querySelector('select[aria-label="变体 1 Internal memory unit"]'),"GB");
  await loaded("small","待填写规格值");
  assert(document.querySelector('input[aria-label="变体 2 Internal memory"]').getAttribute("aria-required")==="true",
    "supplemental official required rule was treated as optional");
  input(document.querySelector('input[aria-label="变体 2 Internal memory"]'),"64");
  input(document.querySelector('select[aria-label="变体 2 Internal memory unit"]'),"GB");
  input(secondColor,"52049");
  await loaded("small","重复官方规格组合");
  input(secondCustom," black ");
  await loaded("small","重复官方规格组合");
  input(secondColor,"52055");
  const existingRows=JSON.stringify(editor.variants);
  const axis=document.querySelector(".sku-axis");
  await click(".sku-axis button","+ 添加选项");
  const palette=axis.querySelector(".sku-common-colors");
  assert(palette.querySelectorAll("button").length===15,"missing common color");
  const black=await loaded(".sku-common-colors button","黑 Black");
  assert(!black.disabled&&black.getAttribute("aria-pressed")==="true","existing color not toggleable");
  assert(!axis.querySelector(".sku-option-editor").textContent.includes("完成"),"palette requires explicit completion");
  await click(".sku-common-colors button","蓝 Blue");
  await click(".sku-common-colors button","透明 Clear");
  const blue=await loaded(".sku-common-colors button","蓝 Blue");
  assert(blue.getAttribute("aria-pressed")==="true","pending blue not selected");
  assert(axis.querySelector('[aria-label="移除 Color Clear"]'),"customizable color absent from official list was lost");
  await click(".sku-common-colors button","透明 Clear");
  assert(!axis.querySelector('[aria-label="移除 Color Clear"]')&&blue.getAttribute("aria-pressed")==="true","toggle lost other colors");
  flushSync(()=>document.querySelector(".sku-section").click());
  assert(!axis.querySelector(".sku-common-colors")&&axis.querySelector('[aria-label="移除 Color Blue"]'),"outside click failed to collapse and retain selection");
  await click(".sku-axis button","+ 添加选项");
  assert((await loaded(".sku-common-colors button","蓝 Blue")).getAttribute("aria-pressed")==="true","reopened palette lost pending color");
  input(axis.querySelector('input[aria-label="新增 COLOR 自定义值"]'),"Ocean Mist");
  flushSync(()=>document.querySelector(".sku-section").click());
  assert(!axis.querySelector(".sku-common-colors")&&!axis.querySelector('[aria-label="移除 Color Ocean Mist"]'),"outside click committed unfinished text");
  await click(".sku-axis button","+ 添加选项");
  assert(axis.querySelector('input[aria-label="新增 COLOR 自定义值"]').value==="Ocean Mist","outside click lost unfinished text");
  await click(".sku-option-editor button","添加");
  assert(axis.querySelector('[aria-label="移除 Color Ocean Mist"]'),"custom color missing");
  flushSync(()=>axis.querySelector('[aria-label="移除 Color Ocean Mist"]').click());
  assert(JSON.stringify(editor.variants)===existingRows,"staged option mutated rows");
  await click("button","应用组合（新增 1）");
  assert(JSON.stringify(editor.variants.slice(0,2))===existingRows&&editor.variants.length===3&&
    editor.variants[2].category_attributes.some(f=>f.value_id==="52028")&&editor.variants[2].image_urls.length===0,"matrix lost rows or copied images");
  flushSync(()=>document.querySelector('[aria-label="选择变体 3"]').click());
  await click("button","批量改采购成本");
  input(document.querySelector('[aria-label="批量修改值"]'),"23.45");
  await click("button","应用批量修改");
  const netButton=document.querySelector('button[aria-label="批量改净回款（$）"]');
  assert(netButton&&document.querySelector(".sku-net-head>span").textContent==="净回款（$）","net header or accessible button label mismatch");
  flushSync(()=>netButton.click());
  const netPanel=document.querySelector('.listing-sku-batch[aria-label="批量改净回款（$）"]');
  assert(netPanel.querySelector("strong").textContent==="批量改净回款（$）"&&netPanel.querySelector("label").textContent==="净回款（$） · 改为手动","net panel mismatch");
  input(netPanel.querySelector('input[aria-label="净回款（$） · 改为手动"]'),"9.50");
  await click("button","应用批量修改");
  assert(editor.variants[2].purchase_cost_cny==="23.45"&&editor.variants[2].target_net_proceeds_usd==="9.50"&&
    editor.variants[2].pricing.mode==="manual"&&JSON.stringify(editor.variants.slice(0,2))===existingRows,"selected money batch leaked");
  await click(".sku-axis:nth-of-type(3) button","+ 添加选项");
  assert(!document.querySelector(".sku-common-colors"),"palette appeared for non-color rule");
  input(document.querySelector('input[aria-label="新增 INTERNAL_MEMORY"]'),"128");
  input(document.querySelector('select[aria-label="新增 INTERNAL_MEMORY unit"]'),"GB");
  await click(".sku-option-editor button","添加");
  await click("button","应用组合（新增 3）");
  assert(editor.variants.length===6&&new Set(editor.variants.map(v=>v.category_attributes.map(f=>f.value).join("_"))).size===6,
    "three colors and two capacities did not generate six combinations");
  window.answerConfirmation=()=>true;
  flushSync(()=>document.querySelector('[aria-label="移除 Internal memory 128GB"]').click());
  await settleDialog();
  assert(editor.variants.length===3&&editor.variants[2].purchase_cost_cny==="23.45","matrix expansion lost existing SKU data");
  await click(".sku-axis button","+ 添加选项");
  const linkedBlue=await loaded(".sku-common-colors button","蓝 Blue");
  const removeBlue=()=>flushSync(()=>linkedBlue.click());
  window.answerConfirmation=()=>false;removeBlue();await settleDialog();
  assert(editor.variants.length===3&&linkedBlue.getAttribute("aria-pressed")==="true","cancelled deletion removed SKU");
  window.answerConfirmation=()=>true;removeBlue();await settleDialog();
  assert(linkedBlue.isConnected&&linkedBlue.getAttribute("aria-pressed")==="false","confirmed removal closed picker or left color selected");
  assert(JSON.stringify(editor.variants)===existingRows,"option deletion damaged retained rows");
  await click('[role="tab"]', "基础与类目属性");
  switchCategory("CBT2");
  await click('[role="tab"]', "SKU 变体");
  await loaded("small","历史规格：CBT1055 · COLOR · Black");
  await click('[role="tab"]', "基础与类目属性");
  switchCategory("CBT1055");
  await click('[role="tab"]', "SKU 变体");
  await loaded(".listing-variant-rule-search label","Color（颜色）");
  assert(document.querySelector('select[aria-label="变体 1 Color"]').value==="52049","category switch lost its historical official selection");
  input(document.querySelector('input[aria-label="变体 1 采购成本（¥）"]'),"20.25");
  input(document.querySelector('input[aria-label="变体 1 净回款（$）"]'),"8.50");
  const openPicker=async i=>{flushSync(()=>document.querySelectorAll(".listing-variant-images-button")[i].click());};
  const appendImage=async url=>{
    input(document.querySelector('input[aria-label="追加变体图片 URL"]'),url);
    await click("button","添加链接");
  };
  const img=s=>"https://example.com/"+s+".jpg";
  await openPicker(0);
  assert(document.querySelector('article[aria-label="变体 1"] .listing-variant-image-picker'),"picker must appear within the selected variant");
  input(document.querySelector('input[aria-label="变体 1 SKU"]'),"BLACK-01");
  input(document.querySelector('input[aria-label="变体 2 SKU"]'),"WHITE-02");
  input(document.querySelector('input[aria-label="变体 2 净回款（$）"]'),"12.00");
  await appendImage(img("black"));await appendImage(img("shared"));await appendImage(img("shared2"));
  await click(".listing-variant-image-picker-head button","完成");
  await openPicker(1);
  assert(document.querySelector('article[aria-label="变体 2"] .listing-variant-image-picker')&&!document.querySelector('article[aria-label="变体 1"] .listing-variant-image-picker'),"switching variants must move the picker");
  assert([...document.querySelectorAll('article[aria-label="变体 2"] .listing-variant-image-options img')].some(im=>im.src===img("shared")),"other captured variant images unavailable");
  await appendImage(img("white"));await appendImage(img("old"));
  await loaded(".listing-variant-image-picker-head strong","White（白色）");
  await click(".listing-variant-image-picker-head button","复用副图");
  await loaded('[aria-label="复用副图"] option',"Black（黑色） / 64.0 GB");
  assert(![...document.querySelectorAll('[aria-label="复用副图"] option')].some(o=>o.textContent.includes("未命名")),"official-only variants lost display names");
  let overwriteCount=0;
  window.answerConfirmation=message=>{assert(message.includes("覆盖 1 个变体已有副图"),"unexpected overwrite confirmation");overwriteCount++;return false;};
  await click("button","应用复用副图");
  assert(overwriteCount===1&&editor.variants[1].image_urls[1]===img("old"),"cancelled reuse removed existing secondaries");
  flushSync(()=>setEditorDisabled(true));
  assert((await loaded("button","应用复用副图")).disabled&&document.querySelector('select[aria-label="变体 1 Color"]').disabled,
    "locked workbench permits reuse or official spec edits");
  flushSync(()=>setEditorDisabled(false));
  window.answerConfirmation=()=>true;
  await click("button","应用复用副图");
  assert(JSON.stringify(editor.variants[1].image_urls)===JSON.stringify([img("white"),img("shared"),img("shared2")]),"single reuse changed main or lost secondaries");
  await click(".listing-variant-image-picker-head button","完成");
  await click("button","+ 添加变体");
  input(document.querySelector('select[aria-label="变体 3 Color"]'),"52028");
  await click(".listing-sku-column-actions button","批量复用副图");
  await loaded('[aria-label="复用副图"] label',"White（白色） / 64 GB");
  await loaded('[aria-label="复用副图"] label',"Blue（蓝色）");
  await click('[aria-label="复用副图"] button',"清空选择");
  const bulkSource=document.querySelector('[aria-label="复用副图"] select');
  input(bulkSource,"1");
  assert(!document.querySelector('[aria-label="复用副图"] input:checked'),"source change silently selected other SKUs");
  input(bulkSource,"0");
  assert((await loaded("button","应用复用副图")).disabled,"empty target selection remained actionable");
  await click('[aria-label="复用副图"] button',"全选其他变体");
  await click("button","应用复用副图");
  await loaded('[role="status"]',"目标变体尚未设置有效主图");
  assert(editor.variants[2].image_urls.length===0,"bulk reuse fabricated a target main image");
  await click('[aria-label="复用副图"] button',"关闭");
  await click('[role="tab"]', "SKU 变体");
  await openPicker(2);await appendImage(img("blue"));await click(".listing-variant-image-picker-head button","完成");
  await click(".listing-sku-column-actions button","批量复用副图");
  await click("button","应用复用副图");
  assert(JSON.stringify(editor.variants[2].image_urls)===JSON.stringify([img("blue"),img("shared"),img("shared2")]),"bulk reuse changed main or lost order");
  await click('[aria-label="复用副图"] button',"关闭");
  await click('[role="tab"]', "图片管理");
  // Actual gallery UI: no blank image on cancel, validated URL commit, main
  // order, exact SKU reference preservation, delete and stale modal protection.
  const galleryBefore=JSON.stringify(editor.images??[]);
  const skuBefore=JSON.stringify(editor.variants.map(v=>v.image_urls));
  await click(".listing-gallery-toolbar button","链接上传");
  await loaded("dialog[open] h2","链接上传");
  input(document.querySelector("dialog[open] input"),"http://invalid.example/a");
  assert((await loaded("dialog[open] button","添加链接")).disabled,"invalid HTTP accepted");
  await click("dialog[open] button","取消");
  assert(JSON.stringify(editor.images??[])===galleryBefore,"cancel created a blank image");
  await click(".listing-gallery-toolbar button","链接上传");
  input(document.querySelector("dialog[open] input"),"https://cdn.example/ds06b-a.jpg");
  await click("dialog[open] button","添加链接");
  await click(".listing-gallery-toolbar button","链接上传");
  input(document.querySelector("dialog[open] input"),"https://cdn.example/ds06b-b.jpg");
  await click("dialog[open] button","添加链接");
  const last=editor.images.length-1;
  assert(!document.querySelector(".listing-gallery-number,.listing-gallery-actions"),"old tile controls retained");
  const thumb=document.querySelector('[data-gallery-index="'+last+'"] .listing-gallery-thumb');
  flushSync(()=>thumb.click());
  await loaded("dialog[open] h2","图片预览");
  input(document.querySelector("dialog[open] select"),"0");
  await click("dialog[open] button","应用顺序");
  assert(editor.images[0].url==="https://cdn.example/ds06b-b.jpg"&&editor.images[0].type==="main","keyboard-accessible main reorder failed");
  flushSync(()=>document.querySelector('[data-gallery-index="0"] .listing-gallery-thumb').click());
  await click("dialog[open] button","修改链接");
  input(document.querySelector("dialog[open] input"),"https://cdn.example/ds06b-c.jpg");
  await click("dialog[open] button","确认修改");
  assert(editor.images[0].url==="https://cdn.example/ds06b-c.jpg","edit link failed");
  flushSync(()=>document.querySelector('[aria-label="删除第 1 张图片"]').click());
  assert(editor.images[0].type==="main"&&JSON.stringify(editor.variants.map(v=>v.image_urls))===skuBefore,"gallery deletion modified SKU references or main role");
  const extraIndex=editor.images.findIndex(x=>x.url==="https://cdn.example/ds06b-a.jpg");
  flushSync(()=>document.querySelector('[data-gallery-index="'+extraIndex+'"] .listing-gallery-delete').click());
  assert(JSON.stringify(editor.images??[])===galleryBefore,"gallery did not restore original data");
  assert(validateListingFields(editor)==="","new workbench fields not valid");
  flushSync(()=>saveAccepted());flushSync(()=>reloadSaved());
  assert(editor.variants[0].purchase_cost_cny==="20.25"&&editor.variants[0].target_net_proceeds_usd==="8.50"&&editor.variants[0].seller_sku==="BLACK-01"&&editor.variants[1].seller_sku==="WHITE-02"&&editor.variants[1].target_net_proceeds_usd==="12.00"&&editor.variants[2].image_urls[0]===img("blue"),"variant reload lost new fields or images");
  assert(editor.variants[0].category_attributes.some(f=>f.id==="INTERNAL_MEMORY"&&f.value==="64.0"&&f.unit_id==="GB"),
    "variant reload altered official unit or numeric value");
  flushSync(()=>setEditorValue({...editor,variants:editor.variants.map((v,i)=>i===2?
    {...v,image_urls:Array.from({length:30},(_,n)=>img("cap"+n))}:v)}));
  await openPicker(2);
  input(document.querySelector('input[aria-label="追加变体图片 URL"]'),img("overflow"));
  assert((await loaded("button","添加链接")).disabled,"variant image picker permits the 31st image");
  const showPublished = listing => flushSync(() => root.render(React.createElement(PublishedListingEditor, {
    key: listing.id, listing, site: "MLB", logistic: "remote", store: "fixture", members: [listing], onDirtyChange: () => {},
  })));
  showPublished(published);
  await loaded(".published-price-automation-status", "未配置平台自动调价");
  assert(!document.querySelector('input[min="0.01"]').disabled,
    "verified inactive automation should leave the local price draft editable");
  const priceControl = document.querySelector('input[min="0.01"]');
  const stockControl = priceControl.closest(".published-edit-grid").querySelector('input[min="0"]');
  const hint = document.createElement("small");
  hint.textContent = "当前站点";
  priceControl.parentElement.append(hint);
  const priceRect = priceControl.getBoundingClientRect();
  const stockRect = stockControl.getBoundingClientRect();
  assert(priceRect.width > 0 && priceRect.left !== stockRect.left &&
    Math.abs(priceRect.top - stockRect.top) < 1 && priceRect.height === stockRect.height,
    "one-sided hint shifted price or stock input");
  hint.remove();
  await loaded(".published-category-path", "Home / Other");
  await loaded(".published-hint", "家居 / 其他");
  await loaded(".published-category-path", "Jarras");
  await loaded(".published-hint", "水壶");
  for (const label of ["增值税", "内部税", "条带数量"]) {
    const field = await loaded(".published-edit-field", label);
    assert(field.querySelector("small").textContent === "条件必填" && field.querySelector("input").value === "",
      "metadata translation changed unknown value or conditional requirement");
  }
  await loaded(".published-hint", "条件必填由平台根据实际商品判定");
  const brandInput = (await loaded(".published-edit-field", "品牌")).querySelector("input");
  const conditionInput = (await loaded(".published-edit-field", "商品成色")).querySelector("select");
  assert(brandInput.value === "Generic", "free-text brand was translated");
  assert(conditionInput.value === "Novo" && conditionInput.selectedOptions[0].textContent === "全新",
    "official choice did not retain the original submitted value");
  input(conditionInput, "Usado");
  await click("button", "保存本机草稿");
  const publishedDraft = JSON.parse(localStorage.getItem("una-seller:published-draft:v1:fixture:MLB:remote:MLB1"));
  assert(publishedDraft.attributes.BRAND === "Generic" && publishedDraft.attributes.ITEM_CONDITION === "Usado",
    "Chinese presentation changed the saved draft values");
  // Check at layout commit, before passive effects can mask a brief unlock.
  let lockedAtCommit = false;
  function SameListingProbe({ listing }) {
    useLayoutEffect(() => {
      lockedAtCommit = document.querySelector('input[min="0.01"]').disabled;
    });
    return React.createElement(PublishedListingEditor, {
      listing, site: "MLB", logistic: "remote", store: "fixture", members: [listing], onDirtyChange: () => {},
    });
  }
  const showSame = listing => flushSync(() => root.render(React.createElement(SameListingProbe, { listing })));
  showSame(published);
  await loaded(".published-price-automation-status", "未配置平台自动调价");
  showSame({ ...published, tags: ["dynamic_standard_price"] });
  assert(lockedAtCommit, "same listing tag refresh briefly unlocked before passive effect");
  await loaded(".published-price-automation-status", "无法核验平台自动调价状态");
  showPublished({ ...published, id: "MLB5", tags: [] });
  await loaded(".published-price-automation-status", "不适用 CBT 价格自动化接口");
  assert(!document.querySelector('input[min="0.01"]').disabled, "not_applicable should unlock the local draft");
  await click("button", "重新核验价格状态");
  await loaded(".published-price-automation-status", "不适用 CBT 价格自动化接口");
  // Advance wall time synchronously without running the 60s timer. The
  // price event must refuse the edit even when the last DOM commit was enabled.
  const priceInput = () => document.querySelector('input[min="0.01"]');
  input(priceInput(), "21");
  assert(priceInput().value === "21", "fresh verification did not allow price change");
  const realDateNow = Date.now;
  try {
    const beforeSleep = realDateNow();
    Date.now = () => beforeSleep + 61_000;
    assert(!priceInput().disabled, "fixture unexpectedly ran the expiry timer");
    input(priceInput(), "99");
    assert(priceInput().disabled, "expired price event did not synchronously lock the input");
    assert(priceInput().value === "21", "expired price event changed the local price draft");
  } finally { Date.now = realDateNow; }
  await loaded(".published-price-automation-status", "无法核验平台自动调价状态");
  await click("button", "重新核验价格状态");
  await loaded(".published-price-automation-status", "不适用 CBT 价格自动化接口");
  try {
    const beforeSleep = realDateNow();
    Date.now = () => beforeSleep + 61_000;
    flushSync(() => window.dispatchEvent(new Event("focus")));
    assert(priceInput().disabled, "focus recovery did not lock expired verification");
  } finally { Date.now = realDateNow; }
  await click("button", "重新核验价格状态");
  await loaded(".published-price-automation-status", "不适用 CBT 价格自动化接口");
  try {
    const beforeSleep = realDateNow();
    Date.now = () => beforeSleep + 61_000;
    flushSync(() => document.dispatchEvent(new Event("visibilitychange")));
    assert(priceInput().disabled, "visibility recovery did not lock expired verification");
  } finally { Date.now = realDateNow; }
  const staleListing = { ...published, id: "MLB6", tags: [] };
  showSame(staleListing);
  for (let i = 0; i < 100 && !staleAutomationResolve; i++) await new Promise(resolve => setTimeout(resolve, 10));
  assert(staleAutomationResolve, "first deferred price request was not dispatched");
  showSame({ ...staleListing });
  await loaded(".published-price-automation-status", "平台自动调价配置");
  assert(staleAutomationSignal.aborted, "superseded price lookup was not canceled");
  staleAutomationResolve(Response.json({ item_id: "MLB6", state: "inactive" }));
  await new Promise(resolve => setTimeout(resolve, 20));
  assert(document.querySelector('input[min="0.01"]').disabled, "late inactive result unlocked current protected listing");
  showPublished({ ...published, id: "MLB2", tags: ["dynamic_standard_price"], cbt_category_path: undefined });
  await loaded(".published-price-automation-status", "平台自动调价配置");
  assert(document.querySelector('input[min="0.01"]').disabled,
    "paused platform automation must still protect the local price draft");
  await loaded(".published-category-path", "Jarras");
  assert(![...document.querySelectorAll(".published-category-path,.published-hint")].some(node => node.textContent.includes("家居") || node.textContent.includes("Home / Other")),
    "site-only listing reused another listing's CBT breadcrumb");
  showPublished({ ...published, id: "MLB3", tags: [] });
  await loaded(".published-price-automation-status", "无法核验平台自动调价状态");
  await loaded(".published-price-automation-status", "官方限频");
  assert(document.querySelector('input[min="0.01"]').disabled,
    "unknown automation state must fail closed and lock the local price draft");
  showPublished({ ...published, id: "MLB4", tags: ["dynamic_standard_price"] });
  await loaded(".published-price-automation-status", "无法核验平台自动调价状态");
  assert(document.querySelector('input[min="0.01"]').disabled,
    "a persisted dynamic_standard_price tag must not be cleared by a contradictory inactive lookup");
  // Exercise the production view + editor + navigation guard, not a mocked guard.
  let replaceItems, rerenderGallery, openedProduct=null;
  const copyStore=createCopyTaskStore("fixture-copy-guard");
  const copyRequest=copyStore.begin({store_id:"guard-fixture",site_id:"MLB",logistic_type:"remote",item_id:"MLBguardA"},"Guard A").entry;
  copyStore.observe({id:"copy-guard-task",state:"completed",product_id:"own-copy-target",publication_blocked:true,
    image_count:1,ready_images:1,pending_images:0,failed_images:0,unresolved_images:0,
    review_count:0,missing_image_groups:0,updated_at:"2026-12-08T04:00:00Z"},copyRequest.request_id);
  function GalleryFixture() {
    const [items, setItems] = useState([
      { ...published, id: "MLBguardA", title: "Guard A", family_id: 1 },
      { ...published, id: "MLBguardB", title: "Guard B", family_id: 2 },
    ]);
    const [selectedId, onSelect] = useState("");
    const [mode, onModeChange] = useState("family");
    const [, setTick] = useState(0);
    replaceItems = setItems;
    rerenderGallery = () => setTick(x => x + 1);
    const guard = usePublishedDraftGuard();
    return React.createElement(PublishedListingView, {
      items, selectedId, onSelect, mode, onModeChange, site: "MLB", logistic: "remote",
      store: "guard-fixture", onUpdated:()=>{}, hasUnsaved: guard.hasUnsaved, allowDiscard: guard.allowDiscard, onDirtyChange: guard.onDirtyChange,
      copyTaskStore:copyStore,onOpenOwnProduct:async id=>{if(await guard.allowDiscard())openedProduct=id;},
    });
  }
  flushSync(() => root.render(React.createElement(GalleryFixture)));
  assert(!document.querySelector(".published-detail-wrap"), "gallery opened initial detail automatically");
  const viewGroup = document.querySelector('[role="radiogroup"][aria-label="商品查看方式"]');
  const listingMode = viewGroup?.querySelector('input[value="listing"]');
  const familyMode = viewGroup?.querySelector('input[value="family"]');
  assert(viewGroup && listingMode && familyMode?.checked, "published view switch must use the shared native radio control");
  flushSync(() => listingMode.click());
  assert(listingMode.checked && !document.querySelector(".published-expand-family"),
    "listing mode must disable Family expansion without changing the selected item");
  const manage=id=>document.querySelector('[aria-label="管理刊登 MLBguard'+id+'"]');
  flushSync(()=>manage("A").click());
  flushSync(()=>manage("B").click());
  assert((await loaded("button","修改库存")).disabled,"multi-item inventory edit enabled");
  await click("button","暂停销售");
  assert(!listingWrites.length,"sent before confirmation");
  await click("dialog[open] button","确认暂停销售");
  await loaded("dialog[open]","平台拒绝修改");
  assert(listingWrites.length===2&&listingWrites.every(([,v])=>v.kind==="pause"&&v.site==="MLB"&&v.confirm==="item")&&!manage("A").checked&&manage("B").checked,"partial selection mismatch");
  await click("dialog[open] button","关闭");
  await click("button","删除刊登");
  await loaded("dialog[open]","保留产品库及历史订单");
  assert(listingWrites.length===2,"delete without confirmation");
  await click("dialog[open] button","关闭");
  await click("button","修改净回款");
  input(document.querySelector('dialog[open] input[name="value"]'),"15.25");
  await click("dialog[open] button","保存并更新平台");
  await loaded("dialog[open]","平台拒绝修改");
  assert(listingWrites[2][1].value==="15.25"&&document.querySelector('dialog[open] input[name="value"]').value==="15.25","failed edit lost");
  await click("dialog[open] button","关闭");
  flushSync(()=>manage("A").click());
  await click("button","恢复销售");
  await click("dialog[open] button","确认恢复销售");
  await loaded("dialog[open]","等待回读");
  await click("dialog[open] button","核实结果");
  await loaded("dialog[open]","平台拒绝修改");
  assert(listingWrites.length===6&&listingWrites[5][0].includes("MLBguardA")&&listingWrites[5][1].kind==="verify"&&manage("B").checked,"mixed verification replayed rejection");
  await click("dialog[open] button:not([disabled])","关闭");
  await click("button:not([disabled])","修改库存");
  await loaded("dialog[open] option","W2 / N2");
  const stockNode=document.querySelector("dialog[open] select");
  assert(document.querySelector('dialog[open] input[name="value"]').disabled,"inventory enabled before selecting a node");
  input(stockNode,"1");
  const nodeQty=document.querySelector('dialog[open] input[name="value"]');
  assert(nodeQty.value==="14","selected inventory did not show node quantity");
  input(nodeQty,"18");
  await click("dialog[open] button","保存并更新平台");
  await loaded("dialog[open]","平台拒绝修改");
  const [[nodePath,lookup],[updatePath,change]]=listingWrites.slice(6);
  assert(nodePath===updatePath&&nodePath.includes("MLBguardB")&&lookup.kind==="stock_nodes"&&
    change.kind==="stock"&&change.site==="MLB"&&change.logistic_type==="remote"&&change.warehouse==="W2"&&
    change.node==="N2"&&change.value==="18"&&nodeQty.value==="18","warehouse selection or rejected edit lost");
  await click("dialog[open] button","关闭");
  flushSync(() => familyMode.click());
  assert(familyMode.checked && document.querySelector(".published-expand-family"),
    "Family mode must restore its expansion control");
  assert(!document.querySelector('input[type="search"]')&&document.querySelectorAll(".published-gallery-card").length===2,
    "gallery must render supplied server results without a second page-local filter");
  await click(".published-expand-family", "1 个规格");
  const expansion = document.querySelector(".published-family-expansion");
  assert(expansion && document.querySelector('[aria-expanded="true"]').getAttribute("aria-controls") === expansion.id &&
    document.activeElement === expansion, "family expansion missing focus or accessible connection");
  await click(".published-cover-button", "Guard A");
  await loaded(".published-detail-header h2", "Guard A");
  const importAction = [...document.querySelectorAll(".published-detail-toolbar button")].find(b => b.textContent === "导入产品库");
  assert(importAction && getComputedStyle(importAction).backgroundColor !== getComputedStyle(importAction).color,
    "import action foreground and background must differ without hovering");
  const sendEscape = () => flushSync(() => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })));
  await click(".published-detail-toolbar button", "关闭");
  assert(!document.querySelector(".published-detail-wrap"), "clean close failed");
  await click(".published-cover-button", "Guard A");
  sendEscape();await settleDialog();
  assert(!document.querySelector(".published-detail-wrap"), "Escape did not close clean detail");
  await click(".published-cover-button", "Guard A");
  const titleField = () => document.querySelector('textarea[placeholder="根据真实商品信息填写标题"]');
  input(titleField(), "unsaved A");
  flushSync(() => rerenderGallery());
  let confirms = 0;
  window.answerConfirmation = message => { assert(message.includes("未保存修改"), "unexpected dialog"); confirms++; return false; };
  await click(".published-cover-button", "Guard B");
  assert(confirms === 1 && titleField().value === "unsaved A" && document.querySelector(".published-detail-header h2").textContent === "Guard A",
    "cancelled card switch lost unsaved editor");
  await click(".published-detail-toolbar button", "关闭");
  assert(confirms === 2 && titleField().value === "unsaved A", "cancelled close lost draft");
  sendEscape();await settleDialog();
  assert(confirms === 3 && titleField().value === "unsaved A", "Escape bypassed cancelled dirty guard");
  window.answerConfirmation = () => { confirms++; return true; };
  await click(".published-cover-button", "Guard B");
  assert(confirms === 4 && titleField().value === "Guard B", "confirmed switch did not replace detail");
  input(titleField(), "unsaved B");
  // Simulate a background scope/permission update removing the selected listing.
  flushSync(() => replaceItems([{ ...published, id: "MLBguardA", title: "Guard A", family_id: 1 }]));
  assert(!document.querySelector(".published-detail-wrap"), "removed listing detail remained visible");
  await click(".published-cover-button", "Guard A");
  assert(confirms === 4 && titleField().value === "Guard A", "unmounted editor left stale dirty flag");
  input(titleField(), "saved A");
  await click("button", "保存本机草稿");
  await click(".published-detail-toolbar button", "关闭");
  assert(confirms === 4 && !document.querySelector(".published-detail-wrap") &&
    document.querySelector(".published-family-expansion"), "saved draft close prompted or lost expansion");
  await click(".published-cover-button", "Guard A");
  assert(titleField().value === "saved A", "saved draft failed to reload");
  input(titleField(),"copy jump unsaved");
  window.answerConfirmation=()=>false;
  await click(".copy-product-open","查看产品库");
  assert(openedProduct===null&&titleField().value==="copy jump unsaved","copy jump bypassed dirty guard");
  window.answerConfirmation=()=>true;
  await click(".copy-product-open","查看产品库");
  assert(openedProduct==="own-copy-target","confirmed copy jump failed exact identity");
  // Actual product-box page, not a synthetic layout. Existing API is mocked
  // at the transport boundary; count requests and assert exact save revision.
  let reads=0,writes=0,publishCalls=0,dirtyState=false,savedBody;
  let record={id:"own-fixture",source_product_id:null,source_platform:"meli",source_site:"MLB",
    source_url:"https://example.com/p",source_title:"Original",title:"Fixture Product",description:"historical source text",
    notes:"",price:"12",currency:"USD",main_image_url:null,created_at:"2026-12-07T01:00:00Z",
    updated_at:"2026-12-07T01:00:00Z",category:null,bullet_points:[],images:[],variants:[],revision:7,
    listing_fields:initialListingFields({titles:{en:"Fixture Product",es:"",pt:""},descriptions:{en:"Saved English fixture",es:"",pt:""},category_id:"CBT1",
      model:"Legacy Model",weight_g:"200",length_cm:"20",width_cm:"15",height_cm:"20"})};
  const priorFetch=window.fetch;
  window.fetch=(path,options)=>{
    const url=new URL(path,location.href);
    if(url.pathname==="/api/v1/products"){reads++;return Promise.resolve(Response.json({items:[record]}));}
    if(url.pathname==="/api/v1/products/own-fixture"){
      if(options.method==="PUT"){writes++;savedBody=JSON.parse(options.body);
        record={...record,...savedBody,revision:record.revision+1};
        return Promise.resolve(Response.json({product:record}));}
      reads++;return Promise.resolve(Response.json(record));
    }
    if(url.pathname.endsWith("/publication")){publishCalls++;throw Error("unexpected publication request");}
    return priorFetch(path,options);
  };
  setSiteTitleMode("platform_auto");
  const onDirtyChange=v=>{dirtyState=v;};
  const onRegisterSave=()=>{};
  const onRequestLeave=(action,dirty)=>{assert(!dirty,"layout switching must not prompt to leave");action();};
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave}))));
  await loaded(".product-card-tile button","Fixture Product");
  assert(document.querySelector(".workspace").dataset.workbenchView==="list"&&document.querySelector('[aria-label="工作台视图"] input[value="editor"]').disabled,"empty product selection exposed editor-only view");
  await click(".product-card-tile button","Fixture Product");
  await loaded("small","已保存基础型号（只读参考）：Legacy Model");
  assert(!document.querySelector(".collected-source-materials"),"non-collected product confused its editable description with source material");
  const grid=document.querySelector(".workspace[data-workbench-view]");
  const pane=grid.querySelector(".detail-pane"),list=grid.querySelector(".list-pane");
  const chooseView=view=>flushSync(()=>document.querySelector('[aria-label="工作台视图"] input[value="'+view+'"]').click());
  const title=pane.querySelector(".listing-active-title textarea");
  input(title,"Edited fixture product");
  assert(dirtyState,"editor dirty tracking lost");
  const readsBefore=reads;
  const stateBefore=title.value;
  chooseView("list");
  assert(getComputedStyle(pane).display==="none"&&getComputedStyle(list).display!=="none","full list did not hide detail");
  chooseView("editor");
  assert(getComputedStyle(pane).display!=="none"&&getComputedStyle(list).display==="none","full editor did not hide list");
  assert(pane.querySelector(".listing-active-title textarea")===title&&title.value===stateBefore&&dirtyState&&reads===readsBefore,
    "view switch remounted or refetched the unsaved editor");
  chooseView("split");
  grid.style.width="1000px";
  const splitter=grid.querySelector(".workspace-splitter");
  flushSync(()=>splitter.dispatchEvent(new KeyboardEvent("keydown",{key:"End",bubbles:true})));
  const fieldGrid=pane.querySelector(".listing-field-grid");
  assert(getComputedStyle(fieldGrid).gridTemplateColumns.trim().split(/\s+/).length===1,"narrow editor did not collapse attribute grid");
  chooseView("editor");
  assert(getComputedStyle(fieldGrid).gridTemplateColumns.trim().split(/\s+/).length===2,"wide editor did not restore two columns");
  grid.style.width="";
  const copyFields = pane.querySelectorAll(".listing-copy-pair textarea");
  assert(copyFields.length === 2, "missing product copy fields");
  const [headline, description] = Array.from(copyFields, field => field.getBoundingClientRect());
  assert(headline.width > 0 && headline.bottom <= description.top && headline.height < description.height &&
    Math.abs(headline.left - description.left) < 1 && Math.abs(headline.right - description.right) < 1,
    "title and description must stack with shared edges");
  for (const field of copyFields) {
    const action = field.closest("label").nextElementSibling.querySelector("button").getBoundingClientRect();
    const area = field.getBoundingClientRect();
    assert(action.bottom <= area.top || action.top >= area.bottom, "copy button covers textarea");
  }
  const waitFor=async(predicate,label)=>{
    for(let i=0;i<120;i++){if(predicate())return;await new Promise(resolve=>setTimeout(resolve,12));}
    throw Error("Product editor fixture timeout: "+label);
  };
  assert(!pane.querySelector(".listing-jumps"),"product editor retained redundant shortcuts");
  const productKey=(key,target=title,extra={})=>{
    const e=new KeyboardEvent("keydown",{key,bubbles:true,cancelable:true,...extra});
    flushSync(()=>target.dispatchEvent(e));
    flushSync(()=>target.dispatchEvent(new KeyboardEvent("keyup",{key,bubbles:true})));
    return e;
  };
  const editorTab=action=>pane.querySelector('[data-product-shortcut="'+action+'"]');
  assert(editorTab("basic").getAttribute("aria-keyshortcuts")==="F1"&&editorTab("images").getAttribute("aria-keyshortcuts")==="F2"&&editorTab("variants").getAttribute("aria-keyshortcuts")==="F3","main tab shortcut labels stale");
  assert(productKey("F2").defaultPrevented&&editorTab("images").getAttribute("aria-selected")==="true"&&document.activeElement===editorTab("images"),"F2 did not open/focus images");
  assert(productKey("F3",document.activeElement).defaultPrevented&&editorTab("variants").getAttribute("aria-selected")==="true"&&document.activeElement===editorTab("variants"),"F3 did not open/focus variants");
  assert(productKey("F1",document.activeElement).defaultPrevented&&editorTab("basic").getAttribute("aria-selected")==="true"&&document.activeElement===editorTab("basic"),"F1 did not reopen/focus basic");
  title.focus();
  assert(!productKey("Tab").defaultPrevented&&!productKey("Tab",title,{shiftKey:true}).defaultPrevented,"native focus traversal intercepted");
  const aiBeforeHidden=aiRequest;
  assert(productKey("F6").defaultPrevented&&aiRequest===aiBeforeHidden,"hidden translation invoked or browser default escaped");
  assert(!productKey("F4").defaultPrevented&&!productKey("F5",title,{ctrlKey:true}).defaultPrevented,"unassigned/modifier shortcuts intercepted");
  const externalInput=document.createElement("input");document.body.append(externalInput);
  assert(!productKey("F5",externalInput).defaultPrevented&&writes===0,"shortcut escaped active product detail");
  externalInput.remove();
  const saveBar=pane.querySelector(".workbench-save-bar");
  assert(getComputedStyle(saveBar).position==="sticky","save bar not sticky");
  title.focus();
  title.dispatchEvent(new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true,isComposing:true}));
  assert(writes===0,"IME save shortcut submitted");
  const nested=document.createElement("div");nested.setAttribute("role","dialog");
  const nestedInput=document.createElement("input");nested.append(nestedInput);title.parentElement.append(nested);
  const modalKey=new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true});
  flushSync(()=>nestedInput.dispatchEvent(modalKey));
  assert(productKey("F5",nestedInput).defaultPrevented&&writes===0,"nested product modal allowed browser refresh or save");
  nested.remove();
  assert(modalKey.defaultPrevented&&writes===0,"nested dialog shortcut invoked browser save or draft save");
  assert(productKey("F5",title,{isComposing:true}).defaultPrevented&&writes===0,"IME F5 dispatched or refreshed");
  input(title,"X".repeat(501));
  assert(saveBar.querySelector("button").disabled&&productKey("F5").defaultPrevented&&writes===0,"invalid dirty draft allowed F5 refresh or save");
  input(title,"Edited fixture product");
  assert(productKey("F5",title,{repeat:true}).defaultPrevented&&writes===0,"eligible repeat dispatched or refreshed");
  assert(saveBar.querySelector("kbd").textContent==="F5"&&productKey("F5").defaultPrevented,"F5 hint or save action missing");
  await loaded(".workspace-feedback","已保存到产品箱");
  assert(writes===1&&savedBody.expected_revision===7&&savedBody.title==="Edited fixture product"&&
    savedBody.description==="historical source text"&&savedBody.listing_fields.model==="Legacy Model"&&publishCalls===0,
    "shortcut did not preserve CAS, historical fields or save-only semantics");
  flushSync(()=>title.dispatchEvent(new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true,repeat:true})));
  assert(writes===1&&productKey("F5",title,{repeat:true}).defaultPrevented&&productKey("F5").defaultPrevented,"disabled/repeat shortcut submitted or allowed browser refresh");
  const note=Array.from(pane.querySelectorAll(".working-draft label")).find(label=>label.textContent.startsWith("内部整理备注")).querySelector("textarea");
  input(note,"Existing Ctrl-save fixture");
  flushSync(()=>note.dispatchEvent(new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true})));
  await waitFor(()=>writes===2&&savedBody.expected_revision===8,"existing Ctrl save");
  await loaded(".workspace-feedback","已保存到产品箱");
  assert(publishCalls===0,"keyboard save published a product");
  assert(localStorage.getItem("una-seller:workbench-split:products:view")==="editor","view mode not persisted");
  flushSync(()=>root.render(null));
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave}))));
  await loaded(".product-card-tile button","Edited fixture product");
  const restoredGrid=document.querySelector(".workspace");
  assert(restoredGrid.dataset.workbenchView==="list"&&localStorage.getItem("una-seller:workbench-split:products:view")==="editor",
    "empty selection overwrote persisted preference");
  await click(".product-card-tile button","Edited fixture product");
  await loaded(".workbench-save-bar","保存产品");
  assert(restoredGrid.dataset.workbenchView==="editor"&&getComputedStyle(restoredGrid.querySelector(".list-pane")).display==="none",
    "selection failed to restore editor preference");

  // F6 uses the real translation button and the saved revision, not unsaved text.
  flushSync(()=>setSiteTitleMode("localized"));
  const translationButton=()=>document.querySelector('[data-product-shortcut="translate"]');
  await waitFor(()=>translationButton()&&!translationButton().disabled,"localized translate shortcut");
  assert(translationButton().getAttribute("aria-keyshortcuts")==="F6"&&translationButton().parentElement.querySelector("kbd").textContent==="F6","translation hint missing");
  const translatedDescription=()=>document.querySelector(".working-draft textarea[placeholder='填写纯文本商品描述']");
  input(translatedDescription(),"Unsaved English fixture");
  aiRequest=null; aiMode="success";
  assert(translationButton().disabled&&productKey("F6",translatedDescription()).defaultPrevented&&!aiRequest,"F6 ignored save-first");
  input(translatedDescription(),"Saved English fixture");
  await waitFor(()=>!translationButton().disabled,"saved English restored");
  const translationKey=new KeyboardEvent("keydown",{key:"F6",bubbles:true,cancelable:true});
  flushSync(()=>translatedDescription().dispatchEvent(translationKey));
  assert(translationKey.defaultPrevented,"enabled F6 not consumed");
  await waitFor(()=>aiRequest?.operation==="translate","mock F6 translation");
  assert(aiRequest.own_product_id==="own-fixture"&&aiRequest.expected_revision===record.revision,"F6 escaped saved revision scope");
  await waitFor(()=>translationButton()&&!translationButton().disabled,"translation mock completed");
  flushSync(()=>setSiteTitleMode("platform_auto"));

  // A copy result can be outside the first page. It must open by identity,
  // and the one-shot location must not hijack subsequent filters or sorting.
  const copiedProduct={...record,id:"own-copy-target",title:"Copied outside first page",
    listing_fields:initialListingFields({...record.listing_fields,titles:{en:"Copied outside first page",es:"",pt:""}})};
  const previousProductFetch=window.fetch;
  window.fetch=(path,options)=>{
    const url=new URL(path,location.href);
    if(url.pathname==="/api/v1/products/own-copy-target")return Promise.resolve(Response.json(copiedProduct));
    return previousProductFetch(path,options);
  };
  flushSync(()=>root.render(null));
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave,
      initialSelectedId:"own-copy-target",onInitialSelectionHandled:()=>{}}))));
  await loaded(".workbench-save-bar","保存产品");
  const copiedTitle=()=>document.querySelector(".detail-pane .listing-active-title textarea");
  assert(copiedTitle()?.value==="Copied outside first page","off-page product identity not opened");
  await loaded(".product-card-tile button","Edited fixture product");
  flushSync(()=>document.querySelector('[aria-label="工作台视图"] input[value="split"]').click());
  const sorting=[...document.querySelectorAll(".product-list-filters label")].find(n=>n.textContent.includes("排序")).querySelector("select");
  input(sorting,"created_at_asc");
  for(let i=0;i<100&&copiedTitle();i++)await new Promise(resolve=>setTimeout(resolve,10));
  assert(!copiedTitle(),"one-shot copied-product selection hijacked sorting");
  window.fetch=previousProductFetch;

  // Exercise the production OwnProductsPage + CopyImageWall with transport-only
  // fixtures. Check real button state, PUT body, readback, and recovery.
  const assetA="6cbe41df-69cb-4594-9bad-a5473aa1a5fb",assetB="6cbe41df-69cb-4594-9bad-a5473aa1a5fc";
  const managedId="own-managed";
  let managedRecord={...record,id:managedId,title:"Managed copy",managed_copy_images:true,revision:7,
    listing_fields:initialListingFields({...record.listing_fields,titles:{en:"Managed copy",es:"",pt:""},
      variants:["sku-fixture","sku-other"].map((id,i)=>({variant_id:id,seller_sku:id,available_quantity:99,attributes:{Size:String(i)},
        price:"12",currency:"USD",image_urls:["https://asset-preview.invalid/main.png","https://asset-preview.invalid/secondary.png"]}))})};
  const ready=(position,id)=>({variant_key:"",position,state:"ready",asset_id:id,error_code:"",attempts:1,can_retry:false});
  const failed={variant_key:"",position:1,state:"failed",asset_id:null,error_code:"download_retry",attempts:2,can_retry:true};
  let imageSlots=[ready(0,assetA),failed,{...ready(0,assetB),variant_key:"sku-fixture"}];
  let imageMode="bad-request",imageWrites=[],imageReads=0,detailReads=0,signTokens=[],staleMarks=[],resolveImageWrite;
  const imageResponse=()=>({revision:managedRecord.revision,slots:imageSlots,source_review:[],review_confirmed:true,
    local_ready:false,publication_blocked:true,reasons:["images_not_ready"]});
  const beforeManagedFetch=window.fetch;
  const thumbs=[],usageRequests=[],signedPaths=[];
  const fixturePNG=width=>{const canvas=document.createElement("canvas");canvas.width=width;canvas.height=2;return canvas.toDataURL();};
  // Deterministic visibility under Chrome virtual time. Decode the signed original locally.
  const originalObserver=window.IntersectionObserver;
  window.IntersectionObserver=class {constructor(cb){this.cb=cb;} observe(){this.cb([{isIntersecting:true}]);} disconnect(){}};
  const srcDescriptor=Object.getOwnPropertyDescriptor(HTMLImageElement.prototype,"src");
  Object.defineProperty(HTMLImageElement.prototype,"src",{...srcDescriptor,set(value){
    srcDescriptor.set.call(this,value==="https://asset-preview.invalid/original.png"?fixturePNG(32):value);
  }});
  window.fetch=(path,options)=>{
    const url=new URL(path,location.href);
    if(url.pathname==="/api/v1/products")return Promise.resolve(Response.json({items:[managedRecord]}));
    if(url.pathname==="/api/v1/products/"+managedId){detailReads++;return Promise.resolve(Response.json(managedRecord));}
    if(url.pathname.endsWith("/thumbnail")){
      const id=url.pathname.split("/").at(-2),size=url.searchParams.get("size");
      assert(options.method==="POST"&&[assetA,assetB].includes(id)&&["200","600"].includes(size),"invalid thumbnail request");
      thumbs.push(id+"/"+size);
      return Promise.resolve(Response.json({data_url:fixturePNG((id===assetA?2:3)*(size==="600"?2:1))}));
    }
    if(url.pathname.endsWith("/media-assets/usage")){
      usageRequests.push(options.method);
      return Promise.resolve(Response.json({assets:2,bytes:3072,referenced_assets:2,referenced_bytes:3072,refs:imageSlots.length}));
    }
    if(url.pathname.endsWith("/signed-read")){
      signedPaths.push(url.pathname);
      signTokens.push(options.headers.Authorization);
      return Promise.resolve(options.headers.Authorization==="Bearer fixture-renewed"
        ?Response.json({url:"https://asset-preview.invalid/original.png",expires_in_seconds:60})
        :Response.json({error:"expired"},{status:401}));
    }
    if(url.pathname==="/api/v1/products/"+managedId+"/publication"&&options.method==="GET")return Promise.resolve(Response.json({targets:[],product_revision:managedRecord.revision,copy_issues:["images_not_ready","source_review_required"]}));
    if(url.pathname==="/api/v1/products/"+managedId+"/copy-images"){
      if(options.method==="GET"){imageReads++;return Promise.resolve(Response.json(imageResponse()));}
      const body=JSON.parse(options.body);imageWrites.push(body);
      if(imageMode==="bad-request")return Promise.resolve(Response.json({error:"该图片已重试"},{status:400}));
      if(imageMode==="conflict"){
        managedRecord={...managedRecord,revision:managedRecord.revision+1};
        return Promise.resolve(Response.json({error:"商品版本已变化"},{status:409}));
      }
      if(imageMode==="success"){
        return new Promise(resolve=>{resolveImageWrite=()=>{
          managedRecord={...managedRecord,revision:managedRecord.revision+1};
          imageSlots=imageSlots.map(s=>s===failed?{...s,state:"pending",error_code:"",attempts:0,can_retry:false}:s);
          resolve(Response.json(imageResponse()));
        };});
      }
      if(imageMode==="mismatch"){
        managedRecord={...managedRecord,revision:managedRecord.revision+1};
        const result=imageResponse();
        managedRecord={...managedRecord,revision:managedRecord.revision+1};
        return Promise.resolve(Response.json(result));
      }
      if(imageMode==="edit"){
        assert(body.expected_revision===managedRecord.revision&&body.action==="set_group","unfenced image edit");
        const group=imageSlots.filter(s=>s.variant_key===body.variant_key);
        imageSlots=[...imageSlots.filter(s=>s.variant_key!==body.variant_key),...body.slots.map((choice,i)=>({
          ...ready(i,choice.asset_id??group[choice.position].asset_id),variant_key:body.variant_key}))];
        managedRecord={...managedRecord,revision:managedRecord.revision+1,main_asset_id:imageSlots.find(s=>!s.variant_key).asset_id};
        return Promise.resolve(Response.json(imageResponse()));
      }
      throw Error("unexpected managed image write");
    }
    return beforeManagedFetch(path,options);
  };
  const signed=await getAssetSignedRead(assetA,new AbortController().signal);
  assert(signed==="https://asset-preview.invalid/original.png"&&signTokens.join(",")==="Bearer fixture,Bearer fixture-renewed","signed-read did not refresh expired auth once");
  const imageTaskStore={getEntries:()=>[{product_id:managedId,task_id:"managed-task"},{product_id:"other",task_id:"other-task"}],
    markStale:id=>staleMarks.push(id)};
  flushSync(()=>root.render(null));
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave,copyTaskStore:imageTaskStore}))));
  await click(".product-card-tile button","Managed copy");
  await click('[role="tab"]',"SKU 变体");
  assert(document.querySelectorAll(".listing-variant-card").length===2,"managed SKU fixture missing rows");
  assert(![...document.querySelectorAll("button")].some(n=>n.textContent.trim()==="批量复用副图"),"managed SKU exposed legacy bulk image reuse");
  assert(!document.querySelector(".listing-sku-image-strip"),"managed SKU exposed unverified legacy URL thumbnails");
  await click(".listing-variant-images-button","管理资产图片");
  assert(document.querySelector('[aria-controls="listing-images-panel"]').getAttribute("aria-selected")==="true",
    "managed SKU did not route to asset image management");
  assert(!document.querySelector('[aria-label="变体 1 图片选择"]'),"managed SKU opened legacy URL picker");
  const retryButton=()=>[...document.querySelectorAll("button")].find(n=>n.textContent==="重试此图");
  await loaded("button","重试此图");
  await waitFor(()=>retryButton()&&!retryButton().disabled,"initial actionable retry");
  await click("button","准备刊登");
  await waitFor(()=>document.body.textContent.includes("目标店铺图片审批"),"missing managed publication guidance");
  assert(document.body.textContent.includes("保存与刊登不会改动原商品")&&document.body.textContent.includes("来源资料需核实"),"copy preparation lost review context");
  const assetSelect=document.querySelector('[aria-label="选择已有图片资产"]');
  assert(assetSelect&&[...assetSelect.options].some(o=>o.value===assetB)&&![...assetSelect.options].some(o=>o.value===assetA),
    "asset picker exposed already occupied same-group asset");
  const managedNotes=()=>[...document.querySelectorAll("label")].find(n=>n.textContent.includes("内部整理备注"))?.querySelector("textarea");
  input(managedNotes(),"unsaved notes");
  assert(retryButton().disabled,"dirty ordinary draft did not block image write");
  flushSync(()=>retryButton().click());
  assert(imageWrites.length===0,"disabled image action wrote");
  input(managedNotes(),managedRecord.notes);
  await waitFor(()=>retryButton()&&!retryButton().disabled,"clean draft");
  const beforeReject=detailReads;
  await click("button","重试此图");
  await loaded('[role="alert"]',"该图片已重试");
  await waitFor(()=>retryButton()&&!retryButton().disabled,"400 unlocked editor");
  assert(imageWrites.length===1&&detailReads===beforeReject&&!managedNotes()?.disabled&&!document.body.textContent.includes("图片编辑结果待核实"),
    "400 incorrectly entered unknown or performed readback");
  imageMode="conflict";
  await click("button","重试此图");
  await loaded('[role="alert"]',"商品版本已变化");
  await waitFor(()=>!retryButton(),"conflict stale slots blocked");
  assert(!managedNotes()?.disabled&&!document.body.textContent.includes("图片编辑结果待核实"),"409 locked ordinary draft as unknown");
  const beforeConflictReload=detailReads;
  await click(".detail-toolbar button","重新加载");
  await waitFor(()=>detailReads>beforeConflictReload&&
    [...document.querySelectorAll('[role="tab"]')].some(n=>n.textContent.includes("基础与类目属性")&&n.getAttribute("aria-selected")==="true"),
    "conflict detail remounted");
  await click('[role="tab"]',"图片管理");
  await waitFor(()=>retryButton()&&!retryButton().disabled,"reload after conflict");
  imageMode="success";
  const beforeSuccess=detailReads;
  await click("button","重试此图");
  await waitFor(()=>typeof resolveImageWrite==="function","PUT pending");
  assert(imageWrites.at(-1).expected_revision===8&&imageWrites.at(-1).action==="retry"&&imageWrites.at(-1).position===1,
    "retry used stale CAS or wrong coordinate");
  assert(retryButton().disabled&&managedNotes()?.disabled,"in-flight image write did not block both editors");
  flushSync(()=>retryButton().click());
  assert(imageWrites.length===3,"in-flight action submitted twice");
  resolveImageWrite();
  await waitFor(()=>managedNotes()&&!managedNotes().disabled&&!retryButton()&&detailReads>beforeSuccess,"verified successful readback");
  assert(staleMarks.length===3&&staleMarks.every(id=>id==="managed-task"),"image write did not refresh exact task");
  imageMode="mismatch";
  const remove=()=>document.querySelector('[aria-label="删除第 1 张图片"]');
  await waitFor(()=>remove()&&!remove().disabled,"post-save gallery available");
  flushSync(()=>remove().click());
  await loaded('[role="alert"]',"图片编辑结果待核实");
  assert(imageWrites.at(-1).expected_revision===9&&managedNotes()?.disabled,"readback revision mismatch did not lock editor");
  await click(".detail-toolbar button","重新加载");
  await waitFor(()=>managedNotes()&&!managedNotes().disabled,"explicit reload clears unknown");
  assert(imageReads>=4&&imageWrites.length===4,"managed write/read sequence was not exercised");
  imageMode="edit";
  imageSlots=[ready(0,assetA),ready(1,assetB),{...ready(0,assetB),variant_key:"sku-fixture"}];
  managedRecord={...managedRecord,revision:12,main_asset_id:assetA};
  const reopenImages=async()=>{
    flushSync(()=>root.render(null));
    flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
      React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave,copyTaskStore:imageTaskStore}))));
    await click(".product-card-tile button","Managed copy");
    await click('[role="tab"]',"图片管理");
  };
  const galleryWidths=()=>[...document.querySelectorAll(".listing-gallery-wall img")].map(el=>el.naturalWidth).join();
  const chooseSku=()=>input(document.querySelector(".listing-gallery-toolbar label select"),"sku-fixture");
  await reopenImages();
  await waitFor(()=>galleryWidths()==="2,3","two decoded managed thumbnails");
  assert(signTokens.length===2&&thumbs.includes(assetA+"/600"),"thumbnail view requested signed originals or omitted detail");
  flushSync(()=>document.querySelector('[aria-label="预览第 2 张商品图片"]').click());
  await waitFor(()=>document.querySelector(".listing-gallery-dialog img")?.naturalWidth===32,"signed original decode");
  assert(signedPaths.at(-1).endsWith(assetB+"/signed-read"),"preview used wrong asset");
  input(document.querySelector(".listing-gallery-dialog-actions select"),"0");
  await click("button","应用顺序");
  await waitFor(()=>galleryWidths()==="3,2"&&managedRecord.main_asset_id===assetB,"saved new main image");
  assert(imageWrites.at(-1).slots.map(c=>c.position).join()==="1,0","unexpected main order");
  chooseSku();
  await waitFor(()=>galleryWidths()==="3","SKU before add");
  input(document.querySelector('[aria-label="选择已有图片资产"]'),assetA);
  await click("button","添加已有图片");
  await waitFor(()=>imageWrites.length===6&&galleryWidths()==="3,2","saved SKU image");
  assert(imageWrites.at(-1).variant_key==="sku-fixture"&&imageWrites.at(-1).slots[1].asset_id===assetA,"wrong SKU assignment");
  const beforeReopen=thumbs.length;
  await reopenImages();
  await waitFor(()=>galleryWidths()==="3,2","persisted main order");
  chooseSku();
  await waitFor(()=>galleryWidths()==="3,2","persisted SKU order");
  assert(thumbs.length===beforeReopen&&localThumbnailUsage().hits>0&&localThumbnailUsage().bytes>0,"reopen bypassed local cache");
  await click("button","图片用量");
  await loaded('[role="status"]',"原图 2 张（3.0 KiB）");
  assert(usageRequests.join()==="GET"&&document.body.textContent.includes("共 4 处引用")&&document.body.textContent.includes("缓存命中 "+localThumbnailUsage().hits+" 次"),"wrong image usage");
  flushSync(()=>root.render(null));
  window.rotateFixtureLogin();
  assert(localThumbnailUsage().hits===0&&localThumbnailUsage().bytes===0,"logout retained thumbnail usage");
  const firstReader=new AbortController(),secondReader=new AbortController(),previousCount=thumbs.length;
  const cancelled=getAssetThumbnail(assetA,200,firstReader.signal).then(()=>false,e=>e.name==="AbortError");
  const retained=getAssetThumbnail(assetA,200,secondReader.signal);
  firstReader.abort();
  assert(await cancelled&&await retained===fixturePNG(2)&&thumbs.length===previousCount+1,"session isolation or concurrent thumbnail sharing failed");
  assert(await getAssetThumbnail(assetA,200,secondReader.signal)===fixturePNG(2)&&localThumbnailUsage().hits===1,"shared thumbnail failed to populate local cache");
  // Independent collected product. Switch a saved link draft to managed assets only after the real confirmation.
  const copyFetch=window.fetch,previousDecision=window.answerConfirmation;
  window.answerConfirmation=undefined;
  const collectedId="own-collected",collectedPath="/api/v1/products/"+collectedId;
  const collectedCalls=[];
  let collected={...record,id:collectedId,title:"Collected image fixture",source_product_id:"source-collected",
    managed_copy_images:false,main_asset_id:null,revision:21,
    source_title:"Original captured title",category:"Travel Accessories",
    collected_source_materials:{provenance:"promotion_snapshot",description:"Raw captured description",bullet_points:["Raw point one","Raw point two","Raw point three","Raw point four","Raw point five"]},
    listing_fields:{...managedRecord.listing_fields,titles:{en:"Collected image fixture",es:"",pt:""},descriptions:{en:"Prepared description",es:"",pt:""},bullet_points:["Prepared point"],
      images:[{url:"https://asset-preview.invalid/main.png",type:"main"}],
      variants:[{...managedRecord.listing_fields.variants[0],image_urls:["https://asset-preview.invalid/secondary.png"]}]}};
  const importedWall={revision:22,slots:[ready(0,assetA),{...ready(0,assetB),variant_key:"sku-fixture"}],
    source_review:[],review_confirmed:true,local_ready:true,publication_blocked:true,reasons:[]};
  window.fetch=async (path,options)=>{
    const {pathname}=new URL(path,location.href);
    if(pathname==="/api/v1/products")return Response.json({items:[collected]});
    if(pathname===collectedPath){
      collectedCalls.push("detail-"+collected.revision);
      return Response.json(collected);
    }
    if(pathname===collectedPath+"/images/import"){
      collectedCalls.push("import");
      const body=JSON.parse(options.body);
      assert(options.method==="POST"&&body.expected_revision===21&&body.manual===false&&body.confirm===true&&
        Object.keys(body).length===3,"import must use the saved revision without sending source links");
      collected={...collected,managed_copy_images:true,main_asset_id:assetA,revision:22};
      return Response.json(importedWall);
    }
    if(pathname===collectedPath+"/copy-images"){
      assert(options.method==="GET"&&collected.managed_copy_images,"unexpected collected image request");
      collectedCalls.push("wall");
      return Response.json(importedWall);
    }
    return copyFetch(path,options);
  };
  const openCollected=async()=>{
    flushSync(()=>root.render(null));
    flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
      React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave}))));
    await click(".product-card-tile button","Collected image fixture");
    await click('[role="tab"]',"图片管理");
  };
  await openCollected();
  await click('[role="tab"]',"基础与类目属性");
  assert(!document.querySelector(".collected-source-materials"),"redundant read-only panel returned");
  const collectedDraft=()=>document.querySelector(".working-draft .listing-active-title textarea");
  assert(collectedDraft().value==="Collected image fixture","saved editable title overwritten");
  const savedPoints=document.querySelector(".working-draft textarea[placeholder='产品特点、适用场景等，仅录入真实信息']");
  assert(savedPoints.value==="Prepared point"&&savedPoints.closest("fieldset").textContent.includes("仅 AI 参考")&&
    !savedPoints.closest("fieldset").closest(".listing-language-tabs"),"saved points did not remain separate AI reference");
  assert(document.querySelector(".own-product-preview").textContent.includes("采集来源类目：Travel Accessories")&&
    !document.querySelector(".own-product-preview").textContent.includes(collected.source_title),"source metadata or duplicate title wrong");
  assert(!Array.from(document.querySelectorAll(".working-draft button")).some(button=>button.textContent==="导入采集原图"&&button.getClientRects().length),"image import visible in basic tab");
  await click('[role="tab"]',"图片管理");
  assert(collectedCalls.join()==="detail-21"&&!dirtyState,"source display changed or refetched the draft");
  await click(".working-draft button","导入采集原图");
  await loaded("dialog[open] .una-dialog-description","原采集图片保留");
  await click(".una-confirm-actions button","取消");
  await waitFor(()=>!document.querySelector("dialog[open]"),"cancel collected import");
  assert(collectedCalls.join()==="detail-21","cancelled import changed product");
  await click(".working-draft button","导入采集原图");
  await click(".una-confirm-actions button","确认导入采集原图");
  await waitFor(()=>galleryWidths()==="2"&&document.querySelector('[aria-label="选择已有图片资产"]'),"imported collected wall");
  assert(collectedCalls.join()==="detail-21,import,detail-22,wall","import did not verify detail and slots");
  assert(Array.from(document.querySelectorAll('.working-draft [role="status"]')).some(el=>el.textContent.includes("本地资料已就绪 · 请按目标店铺和站点核对图片刊登资格")),"wall confused local readiness with target publication approval");
  chooseSku();
  await waitFor(()=>galleryWidths()==="3","collected SKU asset after import");
  importedWall.publication_blocked=false;
  await openCollected();
  await waitFor(()=>galleryWidths()==="2"&&document.querySelector('[aria-label="选择已有图片资产"]'),"reopened collected main");
  assert(!document.querySelector(".working-draft").textContent.includes("导入采集原图")&&
    collectedCalls.join()==="detail-21,import,detail-22,wall,detail-22,wall","reopen did not restore managed state");
  assert(Array.from(document.querySelectorAll('.working-draft [role="status"]')).some(el=>el.textContent==="本地资料已就绪"),"unblocked wall kept the target eligibility prompt or claimed publication approval");
  chooseSku();
  await waitFor(()=>galleryWidths()==="3","reopened collected SKU");
  importedWall.publication_blocked=null;
  await openCollected();
  await waitFor(()=>Array.from(document.querySelectorAll('.working-draft [role="status"]')).some(el=>el.textContent==="本地资料已就绪 · 请按目标店铺和站点核对图片刊登资格"),"unknown target status lost the eligibility hint");
  collected={...collected,collected_source_materials:{provenance:"current_source",description:"Current source only",bullet_points:[]}};
  await openCollected();
  await click('[role="tab"]',"基础与类目属性");
  assert(!document.querySelector(".collected-source-materials")&&collectedDraft().value==="Collected image fixture"&&
    document.querySelector(".working-draft textarea[placeholder='填写纯文本商品描述']").value==="Prepared description","historical source overwrote prepared copy");
  window.answerConfirmation=previousDecision;
  window.IntersectionObserver=originalObserver;
  Object.defineProperty(HTMLImageElement.prototype,"src",srcDescriptor);
  window.fetch=beforeManagedFetch;

  const shortcutAccount="fixture-shortcuts-owner";
  flushSync(()=>root.render(React.createElement(ProductShortcutSettings,{owner:shortcutAccount})));
  const shortcutSetting=label=>Array.from(document.querySelectorAll('[aria-label="产品箱快捷键"] label')).find(node=>node.textContent.startsWith(label)).querySelector("select");
  input(shortcutSetting("保存产品"),"F1");
  assert(document.querySelector('[aria-label="产品箱快捷键"] [role=alert]')&&Array.from(document.querySelectorAll("button")).find(button=>button.textContent==="保存快捷键").disabled,"duplicate binding accepted");
  input(shortcutSetting("保存产品"),"F7");input(shortcutSetting("翻译详情"),"F8");
  await click("button","保存快捷键");
  assert(readProductShortcuts(shortcutAccount).save==="F7"&&readProductShortcuts(shortcutAccount).translate==="F8"&&readProductShortcuts("another-shortcut-owner").save==="F5","shortcut persistence crossed account");
  flushSync(()=>root.render(null));
  flushSync(()=>root.render(React.createElement(PublicationOwner.Provider,{value:shortcutAccount},
    React.createElement(OperationFeedbackContext.Provider,{value:feedback},React.createElement(OwnProductsPage,{onDirtyChange,onRegisterSave,onRequestLeave})))));
  await click(".product-card-tile button","Edited fixture product");
  await waitFor(()=>document.querySelector('[data-product-shortcut="save"]')?.getAttribute("aria-keyshortcuts")==="F7","custom save hint in detail");
  assert(document.querySelector(".workbench-save-bar kbd").textContent==="F7","configured save key not reflected");
  flushSync(()=>root.render(null));

  const showSource=(url,converted=false)=>flushSync(()=>root.render(React.createElement("div",null,
    React.createElement(SourceProductHeading,{title:"Original title",converted}),
    React.createElement(SourceProductLink,{url,label:"Amazon · 美国站"}))));
  const sourceLink=()=>document.querySelector("a.source-link");
  showSource("https://example.invalid/item/1");
  assert(sourceLink()?.textContent.trim()==="Amazon · 美国站" && sourceLink().href==="https://example.invalid/item/1" && sourceLink().target==="_blank" &&
    sourceLink().relList.contains("noopener") && sourceLink().relList.contains("noreferrer"),"source link missing or unsafe");
  assert(document.querySelector("h2.una-visually-hidden"),"accessible source heading missing");
  showSource("https://example.invalid/item/2",true);
  assert(document.querySelectorAll("a.source-link").length===1 && sourceLink().href.endsWith("/item/2") &&
    document.querySelector("h2:not(.una-visually-hidden)"),"stale or duplicate original product link");
  for(const url of ["","javascript:void(0)"]){showSource(url);assert(!sourceLink()&&document.body.textContent.includes("Amazon · 美国站"),"invalid link or missing site label")}
  // Real wall DOM and pointer lifecycle. Synthetic pointer capture is
  // explicitly shimmed here; actual geometry and React handlers are used.
  let wallImages,wallWrites=0,wallDisabled=false,setWallDisabled,setWallImages;
  const wallInitial=["a","b","c"].map((x,i)=>({url:"https://cdn.example/drag-"+x+".jpg",type:i?"additional":"main"}));
  function WallFixture(){
    const [images,setImages]=useState(wallInitial);
    const [disabled,setDisabled]=useState(false);
    setWallDisabled=setDisabled;setWallImages=setImages;wallImages=images;wallDisabled=disabled;
    return React.createElement("div",{style:{width:"440px",maxWidth:"100%"}},
      React.createElement(ListingGalleryWall,{images,disabled,active:true,onChange:next=>{wallWrites++;setImages(next);}}));
  }
  flushSync(()=>root.render(React.createElement(WallFixture)));
  const tile=i=>document.querySelector('[data-gallery-index="'+i+'"] .listing-gallery-thumb');
  const center=node=>{const rect=node.getBoundingClientRect();return {clientX:rect.left+rect.width/2,clientY:rect.top+rect.height/2};};
  const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms));
  const pointer=(node,type,coords,extra={})=>flushSync(()=>node.dispatchEvent(new PointerEvent(type,
    {bubbles:true,cancelable:true,pointerId:9,pointerType:"mouse",isPrimary:true,button:0,...coords,...extra})));
  const source=tile(2);
  source.scrollIntoView({block:"center"});
  let captured=false;
  source.setPointerCapture=()=>{captured=true;};source.hasPointerCapture=()=>captured;source.releasePointerCapture=()=>{captured=false;};
  pointer(source,"pointerdown",center(source),{buttons:1});
  await wait(320);
  assert(document.querySelector('[data-gallery-index="2"]').hasAttribute("data-drag-source"),"long press did not create placeholder");
  const targetPoint=center(tile(0));
  assert(document.elementFromPoint(targetPoint.clientX,targetPoint.clientY)?.closest("[data-gallery-index]")?.dataset.galleryIndex==="0","fixture target not hittable");
  pointer(source,"pointermove",targetPoint,{buttons:1});
  for(let i=0;i<30&&document.querySelector(".listing-gallery-hover");i++)await wait(12); // React continuous event commit
  assert(wallWrites===0,"drag mutated before release");
  assert(document.querySelector('[data-gallery-index="0"]').hasAttribute("data-drop-target"),"no target placeholder");
  pointer(source,"pointerup",center(tile(0)));
  assert(wallWrites===1&&wallImages[0].url===wallInitial[2].url&&wallImages[0].type==="main"&&
    !document.querySelector("[data-drag-source]")&&!captured,"drop did not reorder exactly once");
  flushSync(()=>source.dispatchEvent(new MouseEvent("click",{bubbles:true,detail:1})));
  assert(!document.querySelector("dialog[open]"),"drag leaked preview click");
  assert(tile(0)===source&&document.querySelector('[aria-live="polite"]').textContent.includes("第 1 张"),"reorder lost source identity or announcement");
  pointer(source,"pointerdown",center(source),{buttons:1});await wait(320);
  pointer(source,"pointercancel",center(source));
  assert(wallWrites===1&&!document.querySelector("[data-drag-source]"),"cancelled drag changed order");
  // Hover and leave with actual coordinates, no modal activation.
  const hoverTile=tile(0);hoverTile.scrollIntoView({block:"center"});
  pointer(hoverTile,"pointerover",center(hoverTile));await wait(1050);
  assert(document.querySelector(".listing-gallery-hover"),"1-second hover preview missing");
  pointer(hoverTile,"pointerout",center(hoverTile),{relatedTarget:document.body});
  for(let i=0;i<30&&document.querySelector(".listing-gallery-hover");i++)await wait(12); // React continuous event commit
  assert(!document.querySelector(".listing-gallery-hover"),"hover preview remained after leave");
  // Stale modal cannot edit a different image after external draft replacement.
  flushSync(()=>tile(0).click());
  assert(document.activeElement===document.querySelector("dialog[open] select"),"preview position control not focused");
  flushSync(()=>setWallImages([...wallImages].reverse()));
  assert(![...document.querySelectorAll("dialog[open] button")].some(n=>n.textContent==="应用顺序"),"stale preview retained mutating controls");
  await click("dialog[open] button","关闭");
  flushSync(()=>setWallDisabled(true));
  assert(document.querySelector(".listing-gallery-delete").disabled&&
    (await loaded(".listing-gallery-toolbar button","链接上传")).disabled,"disabled gallery allowed mutation");
  } else {
  let openedProduct=null;
  // Cross-site selections use exact coordinates. A lost POST may only replay the durable request.
  const beforeBatchFetch=window.fetch, batchOwner="batch-test";
  const batchStoreId=crypto.randomUUID(), batchId=crypto.randomUUID(), batchProduct=crypto.randomUUID();
  let taskStore=createCopyTaskStore(batchOwner), batchPosts=[], batchGets=0, cancelPosts=0, singlePosts=[], canOpen=false, paused=false, version=0, continuationPosts=0, child=null;
  const childId=crypto.randomUUID();
  const background=createBackgroundTaskStore();
  const renderBatch=(site,monitor=false,history=false)=>flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    monitor&&React.createElement(ListingSyncMonitor,{accountId:batchOwner,taskStore:background,copyTaskStore:taskStore}),
    history&&React.createElement(BackgroundTaskIsland,{accountId:batchOwner,store:background,onOpenListings:()=>{},copyDisabled:false,onOpenProduct:id=>{if(canOpen)openedProduct=id;}}),
    window.fixtureMode==="batch"&&React.createElement(CopyBatchActions,{store:taskStore,storeLabel:id=>id,openProduct:id=>{if(canOpen)openedProduct=id;}}),
    React.createElement(PublishedListingView,{key:site,mode:"listing",items:[{...published,id:site+"123"}],
      site,logistic:"remote",store:batchStoreId,selectedId:"",copyTaskStore:taskStore}))));
  window.fetch=async(path,options)=>{
    const route=new URL(path,location.href).pathname;
    if(route.endsWith("/listing-sync-tasks"))return Response.json({items:[]});
    if(route.endsWith("/copy-tasks")) {
      singlePosts.push(JSON.parse(options.body));
      return Response.json({id:crypto.randomUUID(),state:"queued",publication_blocked:true,product_id:null,image_count:0,
        pending_images:0,ready_images:0,failed_images:0,unresolved_images:0,review_count:0,updated_at:"2026-12-11T00:00:00Z"});
    }
    if(route.endsWith("/copy-batches/capabilities"))return Response.json({history:true,control:true,admit:true,execute:true,store_ids:[batchStoreId]});
    if(route.endsWith("/copy-batches")&&options.method==="GET") {
      const params=new URL(path,location.href).searchParams;
      const key=params.get("request_id");
      const parent={...parentSnapshot(),selections:null};
      if(key)return Response.json({items:child?.request_id===key?[child]:parent.request_id===key?[parent]:[]});
      if(params.get("active")==="true")return Response.json({items:[...(!cancelPosts?[parent]:[]),...(child?[{...child,selections:null}]:[])]});
      return Response.json({items:[parent]});
    }
    if(route.endsWith("/"+childId)&&child)return Response.json(child);
    if(route.endsWith("/"+batchId+"/continue")){
      const request=JSON.parse(options.body);continuationPosts++;
      assert(Object.keys(request).join()==="request_id","unsafe continuation body");
      const row=JSON.parse(batchPosts[0]).selections[2];
      child={id:childId,request_id:request.request_id,parent_batch_id:batchId,state:"copying",actions:["pause","cancel"],control_version:0,
         stats:{selection_count:1,completed_rows:0,completed_products:0,deduplicated_rows:0,active_rows:1,rejected_rows:0,needs_review_rows:0,cancelled_rows:0},selections:[{...row,state:"pending_identity"}]};
      throw new TypeError("lost continuation acknowledgement");
    }
    if(route.endsWith("/"+batchId+"/pause")||route.endsWith("/"+batchId+"/resume")){
      assert(JSON.parse(options.body).control_version===version,"control version mismatch");version++;
      paused=route.endsWith("/pause");return Response.json(parentSnapshot());
    }
    if(route.endsWith("/copy-batches")) {
      batchPosts.push(options.body);
      if(batchPosts.length===1)throw new TypeError("lost response");
    } else if(route.endsWith("/copy-batches/"+batchId+"/cancel")){assert(JSON.parse(options.body).control_version===version,"cancel version mismatch");version++;cancelPosts++;}
    else if(route.endsWith("/copy-batches/"+batchId))batchGets++;
    else throw Error("unexpected batch route: "+route);
    return Response.json(parentSnapshot());
  };
  function parentSnapshot() {
    const {request_id,selections}=JSON.parse(batchPosts[0]);
    return {id:batchId,request_id,control_version:version,actions:cancelPosts?(child?[]:["continue"]):[paused?"resume":"pause","cancel"],successor_id:child?.id,continuation_candidates:cancelPosts?1:0,display_state:paused?"paused":undefined,state:cancelPosts?"partial":"copying",cancelled_at:cancelPosts?"2026-12-11T00:00:00Z":undefined,
      stats:{selection_count:3,completed_rows:2,completed_products:1,deduplicated_rows:1,active_rows:cancelPosts?0:1,
        rejected_rows:0,needs_review_rows:0,cancelled_rows:cancelPosts?1:0},
      selections:[{...selections[1],state:"grouped",group_state:"completed",product_id:batchProduct},
        {...selections[0],state:"grouped",group_state:"completed",product_id:batchProduct},
        {...selections[2],state:cancelPosts?"cancelled":"pending_identity",reason_code:cancelPosts?"user_cancelled":"rate_limited",reason_message:cancelPosts?"用户已取消":"平台限流",continuation_eligible:!!cancelPosts}]};
  }
  if(window.fixtureMode==="off") {
    window.fetch=async()=>Response.json({items:[]});
    flushSync(()=>root.render(React.createElement(PublishedListingsPage,{copyTaskStore:taskStore})));
    assert(document.querySelector(".published-page")&&!document.querySelector(".copy-batch"),"disabled page exposed batch actions");
    renderBatch("MLB");
    assert(document.querySelector(".published-gallery-card")&&!document.querySelector('.published-gallery-card input[type="checkbox"]'),"disabled page exposed selection");
  } else {
  for(const site of ["MLB","MLM","MLC"]) {
    renderBatch(site);
    const check=document.querySelector('.published-gallery-card input[type="checkbox"]');
    check.focus();assert(document.activeElement===check,"batch selection not keyboard focusable");
    flushSync(()=>check.click());
  }
  const startBatch=await loaded(".copy-batch button:not(:disabled)","复制到产品库");
  startBatch.focus();flushSync(()=>startBatch.click());
  assert(document.activeElement.closest("dialog")&&document.querySelector("dialog").textContent.includes("MLB123"),"cross-site confirmation missing");
  await click("dialog button","确认复制");
  await loaded(".copy-batch [role=alert]","待确认");
  assert(batchPosts.length===1&&!createCopyTaskStore("different-account").getSnapshot().batch,"unknown batch leaked to account");
  taskStore=createCopyTaskStore(batchOwner);
  renderBatch("MLB");
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch strong","成功 2/3");
  assert(batchPosts.length===2&&batchPosts[0]===batchPosts[1]&&JSON.parse(batchPosts[0]).selections.map(r=>r.item_id).join()==="MLB123,MLM123,MLC123","replay changed coordinates");
  taskStore=createCopyTaskStore(batchOwner);
  renderBatch("MLB",true);
  await loaded(".copy-batch strong","进行中 1");
  assert(batchGets===1&&background.getSnapshot().tasks.some(task=>task.id.startsWith("copy-batch:")),"restart did not recover known batch through Ding");
  const noticeKey="una-seller:listing-sync:evidence-v2:"+batchOwner;
  const preCancelNotice=localStorage.getItem(noticeKey);
  assert(preCancelNotice&&JSON.parse(preCancelNotice).active.includes("copy-batch:"+parentSnapshot().request_id),"pre-cancellation notice evidence missing");
  renderBatch("MLB",true,true);
  flushSync(()=>document.querySelector(".background-task-trigger").click());
  await click(".copy-batch-history button:not(:disabled)",batchId);
  await click(".copy-batch-history button:not(:disabled)","暂停");
  await click(".copy-batch-history button:not(:disabled)","确认暂停");
  await loaded(".copy-batch-history [role=status]","已暂停");
  await click(".copy-batch-history button:not(:disabled)","继续");
  await click(".copy-batch-history button:not(:disabled)","确认继续");
  await click(".copy-batch-history button:not(:disabled)","取消");
  await click(".copy-batch-history button:not(:disabled)","确认取消");
  await loaded(".copy-batch-history [role=status]","已取消剩余任务");
  assert(cancelPosts===1&&batchPosts.length===2&&openedProduct===null,"control restarted or auto-opened batch");
  await loaded(".copy-batch-history li","用户已取消");
  assert(!document.querySelector(".copy-batch-history").textContent.includes("user_cancelled"),"raw cancellation code shown");
  canOpen=true;await click(".copy-batch-history button:not(:disabled)","查看产品库");
  assert(openedProduct===batchProduct,"wrong batch product opened");
  flushSync(()=>document.querySelector(".background-task-trigger").click());
  await click(".copy-batch-history button:not(:disabled)",batchId);
  await click(".copy-batch-history button:not(:disabled)","安全续接");
  await click(".copy-batch-history button:not(:disabled)","确认安全续接");
  await loaded(".copy-batch-history button","后继批次");
  assert(continuationPosts===1&&child.parent_batch_id===batchId&&child.selections.length===1,"continuation duplicated or lost parent");
  await click(".copy-batch-history button:not(:disabled)","后继批次");
  await loaded(".copy-batch-history button","上一批次");
  await click(".copy-batch-history button:not(:disabled)","上一批次");
  await loaded(".copy-batch-history button","后继批次");
  assert(continuationPosts===1&&singlePosts.length===0,"history jump submitted another copy");
  // The previous monitor may not yet have observed the cancelled parent.
  // Deliberately retain that actual historical notice to model the prior device.
  renderBatch("MLB",false,false);
  localStorage.setItem(noticeKey,preCancelNotice);
  // A clean device has neither copy requests nor persisted notice identities.
  // Clearing only the batch key can leave an intentionally stale parent card.
  for(const key of ["una-seller:copy-batch:v1:","una-seller:copy-tasks:v1:",
    "una-seller:listing-sync:evidence-v2:","una-seller:listing-sync:previous-active:",
    "una-seller:listing-sync:seen-terminal:","una-seller:listing-sync:seen-attention:"])
    localStorage.removeItem(key+encodeURIComponent(batchOwner));
  taskStore=createCopyTaskStore(batchOwner);
  const existingFetch=window.fetch;
  const other={...child,id:crypto.randomUUID(),request_id:crypto.randomUUID(),parent_batch_id:null};
  const pageCursors=[];
  window.fetch=async(path,options)=>{
    const u=new URL(path,location.href);
    if(u.pathname.endsWith("/copy-batches")&&u.searchParams.get("active")==="true") {
      assert(options.method==="GET","active discovery submitted a mutation");
      const cursor=u.searchParams.get("cursor")??"";
      pageCursors.push(cursor);
      return Response.json(cursor==="page2"?{items:[other]}:{items:[child],next_cursor:"page2"});
    }
    return existingFetch(path,options);
  };
  // Observe the first completed poll at publication, before the normal 2s
  // active-source refresh can advance the page counter on a slow runner.
  let discovery;
  const unsubscribeDiscovery=background.subscribe(()=>{
    const snapshot=background.getSnapshot();
    if(!discovery&&snapshot.freshness!=="loading") discovery={snapshot,cursors:[...pageCursors],
      recovered:[...taskStore.getRecoveredBatches().keys()],batch:taskStore.getSnapshot().batch};
  });
  renderBatch("MLB",true,false);
  for(let i=0;i<100&&!discovery;i++)await new Promise(resolve=>setTimeout(resolve,20));
  unsubscribeDiscovery();
  const discovered=discovery?.snapshot.tasks.filter(t=>t.id.startsWith("copy-batch:"))??[];
  assert(discovery?.snapshot.freshness==="fresh"&&JSON.stringify(discovery.cursors)===JSON.stringify(["","page2"])&&
    discovered.length===2&&discovery.recovered.length===2&&[child,other].every(item=>discovery.recovered.includes(item.id)&&
      discovered.some(t=>t.id==="copy-batch:"+item.request_id&&!t.stale))&&
    !discovery.batch&&!taskStore.getSnapshot().batch&&continuationPosts===1&&batchPosts.length===2&&singlePosts.length===0,
    "clean device did not recover all active pages; cursors="+JSON.stringify(discovery?.cursors??pageCursors)+
      " tasks="+JSON.stringify(discovered.map(t=>({id:t.id,stale:t.stale})))+" freshness="+discovery?.snapshot.freshness);
  renderBatch("MLB",false,false);
  assert(background.getSnapshot().tasks.length===0&&taskStore.getRecoveredBatches().size===0,"old session cache survives teardown");
  // Switch to another account while an old request is outstanding.
  let lateResolve, switchedReads=0;
  window.fetch=async(path,options)=>{
    const u=new URL(path,location.href);
    if(u.pathname.endsWith("/copy-batches")&&u.searchParams.get("active")==="true") {
      if(!lateResolve)return new Promise(resolve=>{lateResolve=resolve;});
      switchedReads++;
      return Response.json({items:[]});
    }
    return existingFetch(path,options);
  };
  renderBatch("MLB",true,false);
  for(let i=0;i<100&&!lateResolve;i++)await new Promise(resolve=>setTimeout(resolve,20));
  assert(lateResolve,"old session did not start discovery");
  const otherStore=createCopyTaskStore("different-account");
  flushSync(()=>root.render(React.createElement(OperationFeedbackContext.Provider,{value:feedback},
    React.createElement(ListingSyncMonitor,{accountId:"different-account",taskStore:background,copyTaskStore:otherStore}))));
  lateResolve(Response.json({items:[child]}));
  for(let i=0;i<100&&(!switchedReads||background.getSnapshot().freshness==="loading");i++)
    await new Promise(resolve=>setTimeout(resolve,20));
  assert(switchedReads===1&&background.getSnapshot().tasks.length===0&&otherStore.getRecoveredBatches().size===0&&
    taskStore.getRecoveredBatches().size===0,"old account response leaked into new account");
  renderBatch("MLB",false,false);
  // Same-account revocation must remove a confirmed local batch, not keep
  // it as incomplete or resurrect it from localStorage. Network failures
  // still retain the last confirmed view until access is definitively denied.
  const known={...parentSnapshot(),state:"copying",stats:{...parentSnapshot().stats,active_rows:1,cancelled_rows:0},
    selections:parentSnapshot().selections.map(row=>row.state==="cancelled"?{...row,state:"pending_identity"}:row)};
  const knownKey="una-seller:copy-batch:v1:"+batchOwner;
  localStorage.setItem(knownKey,JSON.stringify({...JSON.parse(batchPosts[0]),id:known.id}));
  taskStore=createCopyTaskStore(batchOwner);
  let visibility="allowed", exactReads=0;
  const knownTaskId="copy-batch:"+known.request_id;
  window.fetch=async(path,options)=>{
    const u=new URL(path,location.href);
    if(u.pathname.endsWith("/copy-batches")&&options.method==="GET") {
      if(visibility==="offline")throw new TypeError("temporary network failure");
      if(u.searchParams.get("request_id"))exactReads++;
      return Response.json({items:visibility==="revoked"?[]:[{...known,selections:null}]});
    }
    if(u.pathname.endsWith("/copy-batches/"+known.id)) {
      assert(options.method==="GET","revocation attempted a mutation");
      if(visibility==="offline")throw new TypeError("temporary network failure");
      if(visibility==="revoked")return Response.json({reason_code:"copy_batch_not_found"},{status:404});
      return Response.json(known);
    }
    return existingFetch(path,options);
  };
  const knownTask=()=>background.getSnapshot().tasks.find(t=>t.id===knownTaskId);
  const waitFor=async(predicate)=>{for(let i=0;i<350&&!predicate();i++)await new Promise(resolve=>setTimeout(resolve,20));};
  renderBatch("MLB",true,false);
  await waitFor(()=>!!knownTask()&&!!taskStore.getSnapshot().batch?.result);
  assert(knownTask()&&!knownTask().stale&&taskStore.getSnapshot().batch?.result,"confirmed local batch not recovered");
  visibility="offline";
  await waitFor(()=>knownTask()?.stale);
  assert(knownTask()?.stale&&taskStore.getSnapshot().batch?.result&&localStorage.getItem(knownKey),"network failure discarded confirmed batch");
  visibility="revoked";
  await waitFor(()=>!knownTask());
  assert(exactReads===1&&!knownTask()&&!taskStore.getSnapshot().batch&&!taskStore.getRecoveredBatches().size&&
    !localStorage.getItem(knownKey)&&batchPosts.length===2&&continuationPosts===1,"revoked batch survived or was replayed");
  renderBatch("MLB",false,false);
  assert(!createCopyTaskStore(batchOwner).getSnapshot().batch,"revoked batch resurrected on restart");

  // Lost acknowledgement: discovery knows the batch, but the local durable
  // request has no id. Hold the explicit recovery POST response across revoke.
  localStorage.setItem(knownKey,batchPosts[0]);
  taskStore=createCopyTaskStore(batchOwner);
  let resolveReplay, replayPosts=0, revokePending=false, pendingLookups=0;
  window.fetch=async(path,options)=>{
    const u=new URL(path,location.href);
    if(u.pathname.endsWith("/copy-batches")){
      if(options.method==="POST"){
        replayPosts++;
        assert(options.body===batchPosts[0],"recovery changed idempotency key");
        return new Promise(resolve=>{resolveReplay=resolve;});
      }
      assert(options.method==="GET","unexpected recovery method");
      if(u.searchParams.get("request_id"))pendingLookups++;
      return Response.json({items:revokePending?[]:[{...known,selections:null}]});
    }
    return existingFetch(path,options);
  };
  renderBatch("MLB",true,false);
  await waitFor(()=>taskStore.getRecoveredBatches().has(known.id));
  assert(taskStore.getRecoveredBatches().has(known.id)&&!taskStore.getSnapshot().batch?.id,"pending recovery setup failed");
  await click(".copy-batch button","恢复原请求");
  await waitFor(()=>!!resolveReplay);
  assert(replayPosts===1&&resolveReplay,"manual recovery not in flight");
  revokePending=true;
  await waitFor(()=>pendingLookups===1&&!taskStore.getRecoveredBatches().size&&!knownTask());
  assert(pendingLookups===1&&!taskStore.getRecoveredBatches().size&&!knownTask(),"pending revoke not observed");
  resolveReplay(Response.json(known));
  await loaded(".copy-batch [role=alert]","待确认");
  assert(!taskStore.getSnapshot().batch?.id&&!taskStore.getSnapshot().batch?.result&&localStorage.getItem(knownKey)===batchPosts[0]&&
    replayPosts===1&&!knownTask()&&!document.querySelector(".copy-batch").textContent.includes("成功 2/3"),"late replay resurrected denied batch or discarded key");
  renderBatch("MLB",false,false);
  // The legacy-only API cannot be reached by a pending desktop replay.
  let legacyPosts=0;
  window.fetch=async(path,options)=>{
    if(new URL(path,location.href).pathname.endsWith("/copy-batches/capabilities"))
      return Response.json({history:false,control:false,admit:false,execute:false,store_ids:[],reason_code:"copy_batch_legacy_isolated"});
    if(options?.method==="POST")legacyPosts++;
    return existingFetch(path,options);
  };
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch [role=alert]","仅供隔离测试");
  assert(legacyPosts===0&&localStorage.getItem(knownKey)===batchPosts[0]&&!taskStore.getSnapshot().batch?.id,"legacy replay submitted or discarded key");
  localStorage.removeItem(knownKey);

  // Explicitly unavailable history is not a failed listing-sync snapshot.
  // The isolated legacy API remains QA-only and advertises no desktop history.
  for(const reason of ["copy_batch_api_disabled","copy_batch_legacy_isolated"]){
    taskStore=createCopyTaskStore(batchOwner);
    let capReads=0, historyReads=0;
    window.fetch=async(path,options)=>{
      const u=new URL(path,location.href);
      if(u.pathname.endsWith("/copy-batches/capabilities")){
        capReads++;
        return Response.json({history:false,control:false,admit:false,execute:false,store_ids:[],reason_code:reason});
      }
      if(u.pathname.endsWith("/copy-batches")){
        historyReads++;
        return Response.json({reason_code:"copy_batch_unavailable"},{status:503});
      }
      return existingFetch(path,options);
    };
    renderBatch("MLB",true,false);
    await waitFor(()=>capReads===1&&background.getSnapshot().freshness!=="loading");
    assert(capReads===1&&historyReads===0&&background.getSnapshot().freshness==="fresh"&&!background.getSnapshot().tasks.length,"disabled history poisoned listing monitor");
    renderBatch("MLB",false,false);
  }
  window.fetch=existingFetch;
  // A restored raw batch may normalize to one coordinate. Persist the hand-off before the single POST.
  const fallbackId=crypto.randomUUID(),sole={store_id:batchStoreId,site_id:"MLB",logistic_type:"remote",item_id:"MLB999"};
  localStorage.setItem("una-seller:copy-batch:v1:fallback",JSON.stringify({request_id:fallbackId,selections:[sole,sole]}));
  taskStore=createCopyTaskStore("fallback");
  let smallPosts=0;
  const batchFetch=window.fetch;
  window.fetch=async(path,options)=>{
    if(new URL(path,location.href).pathname.endsWith("/copy-batches")) {
      smallPosts++;
      return Response.json({reason_code:"batch_selection_too_small",normalized_selection:sole},{status:400});
    }
    return batchFetch(path,options);
  };
  renderBatch("MLB");
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch strong","复制任务排队中");
  const fallbackRestart=createCopyTaskStore("fallback");
  assert(smallPosts===1&&singlePosts.length===1&&singlePosts[0].request_id===fallbackId&&singlePosts[0].item_id===sole.item_id&&
    !fallbackRestart.getSnapshot().batch&&fallbackRestart.getEntries()[0].request_id===fallbackId,"single fallback lost its recovery key");
  localStorage.setItem("una-seller:copy-batch:v1:rejected",batchPosts[0]);
  taskStore=createCopyTaskStore("rejected");
  window.fetch=async(path,options)=>new URL(path,location.href).pathname.endsWith("/capabilities")?existingFetch(path,options):Response.json({reason_code:"batch_anchor_unavailable"},{status:422});
  renderBatch("MLB");
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch strong","已选 3/100");
  assert(!taskStore.getSnapshot().batch,"definitively rejected recovery kept batch locked");
  await click(".copy-batch summary","查看或移除");
  await click(".copy-batch button","移除 MLM123");
  const selectedIds=()=>taskStore.getSnapshot().selected.map(r=>r.item_id).join();
  assert(selectedIds()==="MLB123,MLC123","off-screen removal changed wrong selections");
  const key="una-seller:copy-batch:v1:broken";
  localStorage.setItem(key,"{");
  taskStore=createCopyTaskStore("broken");
  renderBatch("MLB");
  const checkbox=()=>document.querySelector('.published-gallery-card input[type="checkbox"]');
  assert(checkbox().disabled,"corrupt record permitted submission");
  await click(".copy-batch button","重置本机");
  await loaded("dialog","核实产品库");
  assert(localStorage.getItem(key)==="{","reset before confirmation");
  localStorage.setItem(key,batchPosts[0]);
  await click("dialog button","已核实产品库");
  await loaded(".copy-batch [role=alert]","无法清除");
  assert(checkbox().disabled&&localStorage.getItem(key)===batchPosts[0],"reset removed another window's request");
  localStorage.setItem(key,"{");
  await click(".copy-batch button","重置本机");
  await click("dialog button","已核实产品库");
  assert(!checkbox().disabled&&localStorage.getItem(key)===null,"corrupt record still locked");
  localStorage.setItem(key,batchPosts[0]);
  taskStore=createCopyTaskStore("broken");
  let disabledPosts=0;
  window.fetch=async(path,options)=>{
    if(new URL(path,location.href).pathname.endsWith("/capabilities"))
      return Response.json({history:false,control:false,admit:false,execute:false,store_ids:[],reason_code:"copy_batch_api_disabled"});
    assert(options.body===batchPosts[0],"disabled recovery changed request");
    disabledPosts++;
    return Response.json({reason_code:"copy_batch_api_disabled"},{status:503});
  };
  renderBatch("MLB");
  for(let i=0;i<2;i++) {
    await click(".copy-batch button","恢复原请求");
    await loaded(".copy-batch [role=alert]","暂未启用");
    assert(localStorage.getItem(key)===batchPosts[0]&&checkbox().disabled,"503 lost original request");
  }
  window.fetch=async()=>{throw new TypeError("lost response")};
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch [role=alert]","待确认");
  assert(!document.querySelector(".copy-batch").textContent.includes("退出待确认批次")&&localStorage.getItem(key)===batchPosts[0],"stale 503 allowed reset");
  window.fetch=async(path,options)=>new URL(path,location.href).pathname.endsWith("/capabilities")?existingFetch(path,options):Response.json({reason_code:"invalid_copy_batch"},{status:400});
  await click(".copy-batch button","恢复原请求");
  await loaded(".copy-batch [role=alert]","批次无效");
  await click(".copy-batch button","退出待确认批次");
  await loaded("dialog","不会取消服务端任务");
  await click("dialog button","已核实产品库");
  assert(disabledPosts===2&&!checkbox().disabled&&!selectedIds()&&!localStorage.getItem(key),"503 exit failed");
  localStorage.setItem(key,batchPosts[0]);
  taskStore=createCopyTaskStore("broken");
  const {request_id,selections}=JSON.parse(batchPosts[0]);
  let reviewPosts=0;
  window.fetch=async(path,options)=>{
    if(new URL(path,location.href).pathname.endsWith("/capabilities"))return existingFetch(path,options);
    if(options?.method==="POST")reviewPosts++;
    return Response.json({id:batchId,request_id,state:"needs_review",
    stats:{selection_count:3,completed_rows:0,completed_products:0,deduplicated_rows:0,active_rows:0,
      rejected_rows:0,needs_review_rows:3,cancelled_rows:0},
    selections:[{...selections[0],state:"unresolved",reason_code:"identity_unknown"},
      {...selections[1],state:"needs_review",group_state:"needs_review",reason_code:"authorization_changed"},
      {...selections[2],state:"needs_review"}]});
  };
  renderBatch("MLB");
  await click(".copy-batch button","恢复原请求");
  await click(".copy-batch summary","查看最近批次");
  await loaded(".copy-batch details[open] li","核实产品库后新建批次");
  const detail=document.querySelector(".copy-batch details[open]").textContent;
  assert(detail.includes("原批次不会自动恢复")&&detail.includes("不要直接重复复制"),"batch recovery guidance missing");
  assert(!detail.includes("authorization_changed")&&!detail.includes("identity_unknown"),"raw diagnostics shown");
  const writesBeforeReselect=reviewPosts;
  assert(writesBeforeReselect===1,"fixture did not observe recovery POST");
  assert(!document.querySelector(".copy-batch").textContent.includes("重新选择失败项")&&!selectedIds(),"unknown rows offered independent retry");
  await new Promise(resolve=>setTimeout(resolve,0));
  assert(reviewPosts===writesBeforeReselect,"row review issued an extra batch POST");
  }
  window.fetch=beforeBatchFetch;
  }
  document.body.dataset.result = "pass";
} catch (error) { document.body.dataset.result = "fail"; document.body.append(error.message); }
`;

for(const [mode,title] of [
  ["editor","listing editor keeps official CBT data with partial translations and explicitly adopted AI copy"],
  ["batch","WB-06 batch copy selection, recovery, versioned control and safe continuation"],
  ["off","WB-06 batch copy disabled hides actions and checkboxes"],
])test(title, { timeout: 45_000 }, async () => {
  const profile = await mkdtemp(join(tmpdir(), "una-cbt-attrs-"));
  const server = await createServer({
    define:{"import.meta.env.VITE_COPY_BATCH_ENABLED":JSON.stringify(String(mode==="batch"))},
    server: { port: 0 },
    optimizeDeps: { include: ["react", "react-dom", "react-dom/client", "react/jsx-runtime"] },
    plugins: [{
      name: "cbt-attribute-fixture",
      enforce: "pre",
      resolveId(id) {
        if (id === "./auth") return "\0cbt-auth";
        if (id === "/cbt-fixture.js") return "\0cbt-fixture.js";
      },
      load(id) {
        if (id === "\0cbt-fixture.js") return "window.fixtureMode="+JSON.stringify(mode)+";\n"+fixture;
        if (id === "\0cbt-auth") return 'let session = new AbortController(); window.rotateFixtureLogin=()=>{session.abort();session=new AbortController();}; export const authLifetime = () => session.signal; export const getAccessToken = async (force = false) => force ? "fixture-renewed" : "fixture"; export const rejectSession = () => {};';
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url !== "/cbt-fixture") return next();
          res.setHeader("Content-Type", "text/html; charset=utf-8");
          res.end(await server.transformIndexHtml(req.url,
            '<!doctype html><html><head></head><body><main></main><script type="module" src="/cbt-fixture.js"></script></body></html>'));
        });
      },
    }],
  });
  try {
    await server.listen();
    const { port } = server.httpServer.address();
    const chrome = process.env.CHROME_BIN ?? (process.platform === "win32"
      ? "C:/Program Files/Google/Chrome/Application/chrome.exe" : "google-chrome");
    const { stdout } = await promisify(execFile)(chrome, [
      "--headless", "--no-sandbox", "--disable-background-networking", `--user-data-dir=${profile}`,
      "--dump-dom", "--virtual-time-budget=20000", `http://127.0.0.1:${port}/cbt-fixture`,
    ], { timeout: 30_000 });
    assert.ok(stdout.includes('data-result="pass"'), stdout.slice(-1800));
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
});


// Real compositor clock and trusted CDP mouse input; the legacy fixture above
// retains its deterministic virtual clock and synthetic pointer-capture shim.
const galleryFrameFixture = String.raw`
import React,{useState} from "react";
import {createRoot} from "react-dom/client";
import ListingGalleryWall from "/src/ListingGalleryWall.tsx";
import "/src/styles.css";
import "/src/workbench.css";
const initial=Array.from({length:60},(_,i)=>({url:"https://ds06b-fixture.invalid/"+(i===1?"bad":i)+".svg",type:i?"additional":"main"}));
let writes=0;
function Fixture(){
  const [images,setImages]=useState(initial);
  window.galleryState=()=>({writes,urls:images.map(x=>x.url),types:images.map(x=>x.type)});
  return React.createElement("div",{id:"gallery-scroll",style:{position:"fixed",top:80,left:40,width:460,height:330,overflowY:"auto",padding:8,background:"white"}},
    React.createElement(ListingGalleryWall,{images,active:true,disabled:false,onChange:next=>{writes++;setImages(next);}}));
}
createRoot(document.querySelector("main")).render(React.createElement(Fixture));
`;

test("DS-06B real-frame gallery auto-scroll, trusted pointer and image decoding",{timeout:60_000},async()=>{
  const profile=await mkdtemp(join(tmpdir(),"una-gallery-frames-"));
  const server=await createServer({
    server:{port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[{name:"ds06b-frames",enforce:"pre",
      resolveId(id){if(id==="/gallery-frame.js")return "\0gallery-frame.js";},
      load(id){if(id==="\0gallery-frame.js")return galleryFrameFixture;},
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url!=="/gallery-frames")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="/gallery-frame.js"></script></body></html>'));
      });}}]
  });
  const sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
  let browser,socket,diagnostics="",launchError;
  try{
    await server.listen();
    const port=server.httpServer.address().port;
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    browser=spawn(chrome,["--headless","--no-sandbox","--disable-background-networking",
      "--disable-background-timer-throttling","--disable-renderer-backgrounding","--window-size=1000,760",
      "--remote-debugging-port=0","--user-data-dir="+profile,"about:blank"],{stdio:["ignore","ignore","pipe"]});
    browser.stderr.on("data",chunk=>{diagnostics=(diagnostics+chunk).slice(-5000);});
    browser.on("error",error=>{launchError=error;});
    const until=async(fn,ms,message)=>{
      const end=Date.now()+ms;
      while(Date.now()<end){
        if(launchError)throw launchError;
        if(browser.exitCode!==null)throw new Error("Chrome exited: "+diagnostics);
        const value=await fn();if(value)return value;await sleep(25);
      }
      throw new Error(message+"\n"+diagnostics);
    };
    const debugPort=await until(async()=>{try{return (await readFile(join(profile,"DevToolsActivePort"),"utf8")).split("\n")[0];}catch{return null;}},10000,"CDP endpoint missing");
    const page=await until(async()=>{try{return (await (await fetch("http://127.0.0.1:"+debugPort+"/json/list")).json()).find(x=>x.type==="page");}catch{return null;}},5000,"CDP page missing");
    socket=new WebSocket(page.webSocketDebuggerUrl);
    await new Promise((resolve,reject)=>{socket.addEventListener("open",resolve,{once:true});socket.addEventListener("error",reject,{once:true});});
    let seq=0;const pending=new Map();
    const call=(method,params={})=>new Promise((resolve,reject)=>{const id=++seq;pending.set(id,{resolve,reject});socket.send(JSON.stringify({id,method,params}));});
    const svg=Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="640" height="480"><rect width="640" height="480" fill="navy"/></svg>').toString("base64");
    socket.addEventListener("message",event=>{
      const msg=JSON.parse(String(event.data));
      if(msg.id&&pending.has(msg.id)){
        const {resolve,reject}=pending.get(msg.id);pending.delete(msg.id);
        if(msg.error)reject(new Error(JSON.stringify(msg.error)));else resolve(msg.result);
      }else if(msg.method==="Fetch.requestPaused"){
        const bad=msg.params.request.url.endsWith("/bad.svg");
        void call("Fetch.fulfillRequest",{requestId:msg.params.requestId,responseCode:bad?404:200,
          responseHeaders:[{name:"Content-Type",value:"image/svg+xml"},{name:"Cache-Control",value:"no-store"}],body:bad?"":svg})
          .catch(error=>{diagnostics+="\n"+error.message;});
      }else if(msg.method==="Runtime.exceptionThrown")diagnostics=(diagnostics+"\n"+JSON.stringify(msg.params.exceptionDetails)).slice(-5000);
    });
    const evaluate=async expression=>{
      const res=await call("Runtime.evaluate",{expression,returnByValue:true});
      if(res.exceptionDetails)throw new Error(JSON.stringify(res.exceptionDetails));
      return res.result?.value;
    };
    const state=()=>evaluate("window.galleryState()");
    const point=i=>evaluate("(()=>{const r=document.querySelector('[data-gallery-index=\""+i+"\"] .listing-gallery-thumb').getBoundingClientRect();return {x:r.left+r.width/2,y:r.top+r.height/2}})()");
    const edges=()=>evaluate("(()=>{const n=document.querySelector('#gallery-scroll'),r=n.getBoundingClientRect();return {x:r.left+n.clientLeft+n.clientWidth/2,top:r.top+n.clientTop+8,bottom:r.top+n.clientTop+n.clientHeight-8}})()");
    const scroll=()=>evaluate("document.querySelector('#gallery-scroll').scrollTop");
    const mouse=(type,p,buttons=0)=>call("Input.dispatchMouseEvent",{type,...p,button:type==="mouseMoved"?"none":"left",buttons,clickCount:type==="mouseMoved"?0:1});
    const visible=()=>evaluate("(()=>{const n=document.querySelector('#gallery-scroll'),r=n.getBoundingClientRect();return [...n.querySelectorAll('.listing-gallery-thumb')].map(el=>{const q=el.getBoundingClientRect(),x=q.left+q.width/2,y=q.top+q.height/2;return {x,y,i:Number(el.closest('[data-gallery-index]').dataset.galleryIndex),hit:el.contains(document.elementFromPoint(x,y))}}).find(p=>p.hit&&p.y>r.top+60&&p.y<r.bottom-60)})()");
    await call("Runtime.enable");await call("Page.enable");
    await call("Fetch.enable",{patterns:[{urlPattern:"https://ds06b-fixture.invalid/*",requestStage:"Request"}]});
    await call("Page.navigate",{url:"http://127.0.0.1:"+port+"/gallery-frames"});
    await until(()=>evaluate("document.querySelector('[data-gallery-index=\"0\"] img')?.naturalWidth===640&&document.querySelector('[data-gallery-index=\"1\"] .image-fallback')?.textContent==='图片加载失败'"),8000,"real image success/failure branch missing");
    assert.equal(await evaluate("getComputedStyle(document.querySelector('.listing-gallery-thumb')).touchAction"),"pan-y pinch-zoom");
    const original=await state(),start=await point(0);
    assert.equal(await evaluate("document.elementFromPoint("+start.x+","+start.y+").closest('[data-gallery-index]')?.dataset.galleryIndex"),"0");
    await mouse("mouseMoved",start);await mouse("mousePressed",start,1);
    await until(()=>evaluate("!!document.querySelector('[data-gallery-index=\"0\"][data-drag-source]')"),3000,"trusted long press missing");
    const edge=await edges();
    await mouse("mouseMoved",{x:edge.x,y:edge.bottom},1);
    await until(async()=>await scroll()>380,5000,"downward edge scroll did not advance");
    assert.equal((await state()).writes,0,"scroll mutated draft before release");
    const dest=await visible();assert.ok(dest&&dest.i>0,"scrolled target not visible/hittable");
    await mouse("mouseMoved",{x:dest.x,y:dest.y},1);
    await until(()=>evaluate("!!document.querySelector('[data-gallery-index=\""+dest.i+"\"][data-drop-target]')"),2000,"scroll target not recomputed");
    await mouse("mouseReleased",{x:dest.x,y:dest.y});
    await until(async()=>(await state()).writes===1,2000,"release failed to commit exactly once");
    const moved=await state();
    assert.equal(moved.urls[dest.i],original.urls[0]);assert.equal(moved.types[0],"main");
    assert.equal(moved.types.filter(x=>x==="main").length,1);
    assert.equal(await evaluate("document.querySelector('[aria-live=\"polite\"]').textContent"),"图片已移至第 "+(dest.i+1)+" 张");
    assert.equal(await evaluate("!!document.querySelector('dialog[open]')"),false);
    const afterDrop=await scroll();await sleep(200);assert.equal(await scroll(),afterDrop,"auto-scroll continued after release");

    // Five consecutive real-Chromium upward-drag passes. The original
    // failure showed capture loss before the move reached React. The fix now
    // tolerates that event; assert the user-visible scroll/cancel contract,
    // not that Chromium must continue reproducing the old internal failure.
    await evaluate("(" + function installUpwardTrace() {
      const scroller = document.querySelector("#gallery-scroll");
      const wall = scroller.querySelector(".listing-gallery-wall");
      const events = [], frames = [];
      let pointer = null, anchor = null, last = null, frameId = null;
      const eventTypes = ["pointerdown", "pointermove", "pointerup", "pointercancel",
        "gotpointercapture", "lostpointercapture"];
      const index = node => node?.closest?.("[data-gallery-index]")?.dataset.galleryIndex ?? null;
      const hit = (x, y) => index(document.elementFromPoint(x, y));
      const observe = event => {
        if (event.type === "pointerdown") anchor = event.target.closest?.(".listing-gallery-thumb") ?? null;
        pointer = { id: event.pointerId, x: event.clientX, y: event.clientY };
        events.push({ t: performance.now(), type: event.type, trusted: event.isTrusted,
          buttons: event.buttons, pointerId: event.pointerId, x: event.clientX, y: event.clientY,
          target: index(event.target), hit: hit(event.clientX, event.clientY),
          captured: anchor?.hasPointerCapture(event.pointerId) ?? false, scrollTop: scroller.scrollTop });
        if (events.length > 80) events.shift();
      };
      for (const type of eventTypes) document.addEventListener(type, observe, true);
      const geometry = () => {
        const root = document.scrollingElement;
        let selected = root;
        const ancestors = [];
        for (let node = wall.parentElement; node && node !== root; node = node.parentElement) {
          const style = getComputedStyle(node);
          const rect = node.getBoundingClientRect();
          ancestors.push({ tag: node.tagName, id: node.id, overflowX: style.overflowX,
            overflowY: style.overflowY, scrollBehavior: style.scrollBehavior, scrollTop: node.scrollTop,
            scrollHeight: node.scrollHeight, clientHeight: node.clientHeight, rect: rect.toJSON() });
          if (selected === root && /^(auto|scroll|overlay)$/.test(style.overflowY) &&
              node.scrollHeight > node.clientHeight + 1) selected = node;
        }
        const rect = selected.getBoundingClientRect();
        let top = selected === root ? 0 : Math.max(0, rect.top + selected.clientTop);
        let bottom = selected === root ? innerHeight : Math.min(innerHeight, rect.top + selected.clientTop + selected.clientHeight);
        let left = selected === root ? 0 : Math.max(0, rect.left + selected.clientLeft);
        let right = selected === root ? innerWidth : Math.min(innerWidth, rect.left + selected.clientLeft + selected.clientWidth);
        for (let node = selected.parentElement; node && node !== root; node = node.parentElement) {
          const style = getComputedStyle(node), box = node.getBoundingClientRect();
          if (style.overflowY !== "visible") {
            top = Math.max(top, box.top + node.clientTop);
            bottom = Math.min(bottom, box.top + node.clientTop + node.clientHeight);
          }
          if (style.overflowX !== "visible") {
            left = Math.max(left, box.left + node.clientLeft);
            right = Math.min(right, box.left + node.clientLeft + node.clientWidth);
          }
        }
        const edge = Math.min(48, (bottom - top) / 2);
        const expectedEdgeSpeed = !pointer || bottom <= top || pointer.x < left || pointer.x > right ||
          pointer.y < top || pointer.y > bottom ? 0 :
          720 * (pointer.y < top + edge ? -(top + edge - pointer.y) / edge :
            pointer.y > bottom - edge ? (pointer.y - bottom + edge) / edge : 0);
        return { selected: selected.id || selected.tagName, top, bottom, left, right,
          expectedEdgeSpeed, ancestors, viewport: { width: innerWidth, height: innerHeight } };
      };
      const sample = now => {
        if (!last || now - last.t >= 100) {
          const scrollTop = scroller.scrollTop;
          const g = geometry();
          frames.push({ t: now, scrollTop, delta: last ? scrollTop - last.scrollTop : 0,
            measuredSpeed: last ? 1000 * (scrollTop - last.scrollTop) / (now - last.t) : 0,
            pointer, captured: pointer ? anchor?.hasPointerCapture(pointer.id) ?? false : false,
            anchorConnected: anchor?.isConnected ?? false,
            source: index(document.querySelector("[data-drag-source]")),
            target: index(document.querySelector("[data-drop-target]")),
            active: index(document.activeElement), selected: g.selected,
            bounds: [g.left, g.top, g.right, g.bottom], expectedEdgeSpeed: g.expectedEdgeSpeed });
          if (frames.length > 80) frames.shift();
          last = { t: now, scrollTop };
        }
        frameId = requestAnimationFrame(sample);
      };
      frameId = requestAnimationFrame(sample);
      window.ds06bUpwardTrace = () => ({ events, frames, geometry: geometry(),
        writes: window.galleryState().writes, scrollTop: scroller.scrollTop });
      window.ds06bStopUpwardTrace = () => {
        cancelAnimationFrame(frameId);
        for (const type of eventTypes) document.removeEventListener(type, observe, true);
      };
    }.toString() + ")()");
    let completedUpwardPasses=0;
    for(let attempt=0;attempt<5;attempt++){
      await evaluate("(()=>{const n=document.querySelector('#gallery-scroll');n.scrollTop=n.scrollHeight;return n.scrollTop})()");
      await sleep(80);
      const second=await visible();assert.ok(second,"upward pass "+(attempt+1)+" has no visible source");
      const baseline=await scroll();
      assert.ok(baseline>100,"upward pass "+(attempt+1)+" has insufficient scroll range");
      await mouse("mouseMoved",{x:second.x,y:second.y});
      await mouse("mousePressed",{x:second.x,y:second.y},1);
      await until(()=>evaluate("!!document.querySelector('[data-drag-source]')"),3000,"upward pass "+(attempt+1)+" long press missing");
      const connected=await evaluate("document.querySelector('[data-drag-source] .listing-gallery-thumb').isConnected");
      assert.equal(connected,true,"upward pass "+(attempt+1)+" source detached");
      await mouse("mouseMoved",{x:edge.x,y:edge.top},1);
      try{
        await until(async()=>await scroll()<baseline-100,4000,"upward edge scroll failed on Chromium pass "+(attempt+1));
      }catch(error){
        const traceResult=await evaluate("window.ds06bUpwardTrace()").catch(e=>({diagnosticError:String(e)}));
        throw new Error(String(error.message)+"\\nDS06B_UPWARD_TRACE "+JSON.stringify({attempt:attempt+1,baseline,second,edge,trace:traceResult}),{cause:error});
      }
      assert.equal((await state()).writes,1,"upward pass "+(attempt+1)+" mutated draft");
      await call("Input.dispatchKeyEvent",{type:"keyDown",key:"Escape",code:"Escape",windowsVirtualKeyCode:27});
      await call("Input.dispatchKeyEvent",{type:"keyUp",key:"Escape",code:"Escape",windowsVirtualKeyCode:27});
      await until(()=>evaluate("!document.querySelector('[data-drag-source]')"),2000,"upward pass "+(attempt+1)+" Escape failed to cancel");
      await mouse("mouseReleased",{x:edge.x,y:edge.top});
      const cancelledScroll=await scroll();await sleep(200);
      assert.equal(await scroll(),cancelledScroll,"upward pass "+(attempt+1)+" scroll continued after cancellation");
      assert.equal((await state()).writes,1,"upward pass "+(attempt+1)+" cancellation committed a write");
      completedUpwardPasses++;
    }
    assert.equal(completedUpwardPasses,5,"fewer than five consecutive real-Chromium upward-drag passes completed");
    await evaluate("window.ds06bStopUpwardTrace()");

    // The original resource really decodes in the enlarged hover view.
    await evaluate("document.querySelector('#gallery-scroll').scrollTop=0");
    await sleep(100);
    const hover=await point(1); // original index 2 after moving index 0; successful SVG
    await mouse("mouseMoved",{x:900,y:650});
    await mouse("mouseMoved",hover);
    await until(()=>evaluate("document.querySelector('.listing-gallery-hover img')?.naturalWidth===640"),4000,"original-link hover image did not decode");
    await mouse("mouseMoved",{x:900,y:650});
    await until(()=>evaluate("!document.querySelector('.listing-gallery-hover')"),2000,"hover failed to disappear");
    // Browser touch input pans the same scroll container; it does not start
    // mouse-only reorder or change the draft. This is not native Tauri QA.
    await call("Emulation.setTouchEmulationEnabled",{enabled:true,maxTouchPoints:1});
    const touchStart=await point(1);
    const touch=(type,y)=>call("Input.dispatchTouchEvent",{type,touchPoints:type==="touchEnd"?[]:[{x:touchStart.x,y,id:1}]});
    const beforeTouch=await scroll();
    await touch("touchStart",touchStart.y);
    for(let i=1;i<=5;i++){await sleep(35);await touch("touchMove",touchStart.y-i*18);}
    await touch("touchEnd",touchStart.y-90);
    await until(async()=>await scroll()>beforeTouch+25,2000,"touch pan was swallowed by image wall");
    assert.equal((await state()).writes,1);
    assert.equal(await evaluate("!!document.querySelector('[data-drag-source]')"),false);
    await call("Emulation.setTouchEmulationEnabled",{enabled:false});
  }finally{
    socket?.close();
    if(browser&&browser.exitCode===null){
      const exited=new Promise(resolve=>browser.once("exit",resolve));
      browser.kill();await Promise.race([exited,sleep(3000)]);
      if(browser.exitCode===null)browser.kill("SIGKILL");
    }
    await server.close();
    await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});
  }
});


const skuFrameFixture = String.raw`
import React from "react";
import {createRoot} from "react-dom/client";
import {flushSync} from "react-dom";
import OwnProductsPage from "/src/OwnProductsPage.tsx";
import {initialListingFields} from "/src/listingFields.ts";
import {createFeedback} from "/src/operationFeedback.ts";
import {OperationFeedbackContext} from "/src/operationFeedbackContext.ts";
import {setSiteTitleMode} from "/src/titleModePreference.ts";
import "/src/styles.css";
import "/src/workbench.css";
const img=n=>"https://ds06c-fixture.invalid/"+n+".svg";
const size=Number(new URL(location.href).searchParams.get("size")||100);
const variants=Array.from({length:size},(_,i)=>({
  variant_id:"fixture-"+(i+1),seller_sku:"SKU-"+(i+1),available_quantity:i===0?null:i===1?0:99,
  attributes:{Color:"Black",Size:String(i+1)},price:"12.34",currency:"BRL",
  purchase_cost_cny:"20.25",target_net_proceeds_usd:"8.50",pricing:{mode:i%2?"manual":"auto"},
  category_attributes:[{category_id:"CBT1055",id:"COLOR",value:"Black",value_id:"52049"},
    {category_id:"CBT1055",id:"INTERNAL_MEMORY",value:String(i+1),unit_id:"GB"}],
  image_urls:[img("main-"+i),...Array.from({length:5},(_,n)=>img("secondary-"+n))]
}));
let record={id:"own-sku-fixture",source_product_id:null,source_platform:"meli",source_site:"MLB",
  source_url:"https://example.com/product",source_title:"SKU fixture",title:"SKU fixture",description:"",notes:"",
  price:"12",currency:"USD",main_image_url:null,created_at:"2026-12-07T01:00:00Z",
  updated_at:"2026-12-07T01:00:00Z",category:null,bullet_points:[],images:[],variants:[],revision:7,
  listing_fields:initialListingFields({titles:{en:"SKU fixture",es:"",pt:""},category_id:"CBT1055",variants})};
let reads=0,writes=0,savedBody=null,publishCalls=0;
window.fetch=(path,options={})=>{
  const url=new URL(path,location.href);
  if(url.pathname==="/api/v1/products"){reads++;return Promise.resolve(Response.json({items:[record]}));}
  if(url.pathname==="/api/v1/products/own-sku-fixture"){
    if(options.method==="PUT"){writes++;savedBody=JSON.parse(options.body);
      record={...record,...savedBody,revision:record.revision+1};
      return Promise.resolve(Response.json({product:record}));}
    reads++;return Promise.resolve(Response.json(record));
  }
  if(url.pathname.endsWith("/publication")){publishCalls++;throw Error("unexpected publication");}
  if(url.searchParams.get("category_id")==="CBT1055")return Promise.resolve(Response.json({category_id:"CBT1055",technical_specs_verified:true,
    path:[{id:"CBT1055",name:"Fixture"}],technical_requirements:["INTERNAL_MEMORY"],
    attributes:[{id:"COLOR",name:"Color",hierarchy:"CHILD_PK",value_type:"string",tags:{required:true,allow_variations:true},values:[{id:"52049",name:"Black"},...Array.from({length:10},(_,i)=>({id:"fixture-color-"+i,name:"Fixture Color "+i}))]},
    {id:"INTERNAL_MEMORY",name:"Internal memory",hierarchy:"CHILD_PK",value_type:"number_unit",allowed_units:[{id:"GB",name:"GB"}]}]}));
  throw Error("unexpected fixture fetch "+url.pathname);
};
setSiteTitleMode("platform_auto");
localStorage.removeItem("una-seller:workbench-split:products");
localStorage.removeItem("una-seller:workbench-split:products:view");
let dirty=false;
const feedback=createFeedback(()=>{});
const root=createRoot(document.querySelector("main"));
let commits=[];
let typingStarted=0,typingSelector="",typingInputEvents=[],typingListener=null;
flushSync(()=>root.render(React.createElement(React.Profiler,{id:"product-box",onRender:(id,phase,actualDuration,baseDuration)=>commits.push({phase,actualDuration,baseDuration})},React.createElement(OperationFeedbackContext.Provider,{value:feedback},
  React.createElement(OwnProductsPage,{onDirtyChange:v=>{dirty=v;},onRegisterSave:()=>{},onRequestLeave:(action,isDirty)=>{if(isDirty)throw Error("unexpected dirty navigation");action();}})))));
const q=s=>document.querySelector(s);
const find=(selector,text)=>[...document.querySelectorAll(selector)].find(n=>n.textContent.trim()===text);
const check=(ok,message)=>{if(!ok)throw Error(message);};
const click=(selector,text)=>{const el=find(selector,text);check(el&&!el.disabled,"missing or disabled: "+text);flushSync(()=>el.click());};
const input=(selector,value)=>{const el=q(selector);check(el&&!el.disabled,"missing input "+selector);flushSync(()=>{
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,value);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement?"change":"input",{bubbles:true}));
});};
const typeText=async(selector,value,commitOnBlur=true)=>{
  const el=q(selector);check(el&&!el.disabled,"missing input "+selector);el.focus();
  commits=[];globalThis.__ds06cRowCommits=[];
  const started=performance.now(),keyMs=[];
  const send=async(next,inputType,data)=>{
    const start=performance.now();
    flushSync(()=>{
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el),"value").set.call(el,next);
      el.dispatchEvent(new InputEvent("input",{bubbles:true,inputType,data}));
    });
    keyMs.push(performance.now()-start);
    check(el.value===next,"controlled SKU input lost typed value after "+inputType);
    await new Promise(resolve=>setTimeout(resolve,8));
  };
  await send("","deleteContentBackward",null);
  let current="";
  for(const char of value){current+=char;await send(current,"insertText",char);}
  await frame();
  const renders=commits.slice();
  const result={commitMs:keyMs.reduce((sum,n)=>sum+n,0),frameMs:performance.now()-started,
    reactCommits:renders.length,reactMs:import.meta.env.PROD?null:renders.reduce((sum,r)=>sum+r.actualDuration,0),keyMs,rowCommits:globalThis.__ds06cRowCommits.slice()};
  if(commitOnBlur){el.blur();await frame();
    check(el.value===value,"SKU text changed on blur before commit");}
  return result;
};
const frame=()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)));
const measure=async(fn)=>{commits=[];const start=performance.now();fn();const commitMs=performance.now()-start;await frame();const renders=commits.slice();return {commitMs,frameMs:performance.now()-start,reactCommits:renders.length,reactMs:import.meta.env.PROD?null:renders.reduce((sum,r)=>sum+r.actualDuration,0)};};
const rowInput=(i,name)=>'input[aria-label="变体 '+i+' '+name+'"]';
window.skuFixture={
  open:()=>click(".product-card-tile button","SKU fixture"), // actual card includes metadata; called via its aria-label instead below
  openProduct:()=>flushSync(()=>q('[aria-label="打开产品箱商品 SKU fixture"]').click()),
  openTab:()=>measure(()=>click('[role="tab"]',"SKU 变体")),
  state:()=>({reads,writes,publishCalls,dirty,savedBody,original:variants,production:import.meta.env.PROD}),
  scrollGeometry:async()=>{
    const pane=q(".detail-pane"),cards=[...pane.querySelectorAll(".listing-variant-card")];
    check(cards.length===size&&pane.clientHeight>0,"SKU scroll fixture missing");
    const measureHeight=()=>({height:pane.scrollHeight,client:pane.clientHeight,top:pane.scrollTop});
    const read=async()=>{
      pane.scrollTop=0;await frame();const top=measureHeight();
      pane.scrollTop=Math.round((top.height-top.client)/2);await frame();const middle=measureHeight();
      pane.scrollTop=pane.scrollHeight;await frame();const bottom=measureHeight();
      const bounds=pane.getBoundingClientRect(),last=cards.at(-1).getBoundingClientRect();
      const lastReachable=last.bottom<=bounds.bottom+2&&last.bottom>=bounds.top;
      pane.scrollTop=0;await frame();const restored=measureHeight();
      return {top,middle,bottom,restored,lastReachable};
    };
    const visibility=cards.map(card=>getComputedStyle(card).contentVisibility);
    const natural=await read();
    const styles=cards.map(card=>[card.style.contentVisibility,card.style.containIntrinsicSize]);
    try{
      cards.forEach(card=>{card.style.contentVisibility="visible";card.style.containIntrinsicSize="none";});
      await frame();
      const visible=await read();
      return {size,visibility:[...new Set(visibility)],natural,visible};
    }finally{
      cards.forEach((card,i)=>{card.style.contentVisibility=styles[i][0];card.style.containIntrinsicSize=styles[i][1];});
      pane.scrollTop=0;await frame();
    }
  },
  layout:async(width,ratio)=>{
    const grid=q(".workspace"),pane=q(".detail-pane"),list=q(".list-pane"),splitter=q(".workspace-splitter");
    grid.style.width=width+"px";
    flushSync(()=>splitter.dispatchEvent(new KeyboardEvent("keydown",{key:"Home",bubbles:true})));
    if(ratio===50)flushSync(()=>splitter.dispatchEvent(new KeyboardEvent("keydown",{key:"ArrowRight",bubbles:true})));
    if(ratio===70)flushSync(()=>splitter.dispatchEvent(new KeyboardEvent("keydown",{key:"End",bubbles:true})));
    await frame();
    const bounds=pane.getBoundingClientRect(),row=q(".listing-sku-values"),r=row.getBoundingClientRect();
    const cards=[...pane.querySelectorAll(".listing-variant-card")];
    const overflow=[];
    for(const card of cards){
      const cr=card.getBoundingClientRect();
      for(const control of card.querySelectorAll(".listing-sku-values input,.listing-sku-values button,.listing-variant-official input,.listing-variant-official select")){
        if(control.closest(".sku-details[hidden]"))continue;
        const b=control.getBoundingClientRect();
        if(b.width<=0||b.left<cr.left-2||b.right>cr.right+2||b.left<bounds.left-2||b.right>bounds.right+2)overflow.push({label:control.getAttribute("aria-label")||control.textContent, left:b.left,right:b.right,cardLeft:cr.left,cardRight:cr.right});
      }
    }
    const cells=[...row.children].map(x=>x.getBoundingClientRect());
    const overlap=cells.some((a,i)=>cells.slice(i+1).some(b=>Math.min(a.right,b.right)-Math.max(a.left,b.left)>1&&Math.min(a.bottom,b.bottom)-Math.max(a.top,b.top)>1));
    return {width,ratio,actualRatio:Number(splitter.getAttribute("aria-valuenow")),leftPx:Math.round(list.getBoundingClientRect().width),rightPx:Math.round(bounds.width),
      gridWidth:Math.round(grid.getBoundingClientRect().width),paneClient:pane.clientWidth,paneScroll:pane.scrollWidth,rowWidth:Math.round(r.width),
      columns:getComputedStyle(row).gridTemplateColumns.split(/\s+/).length,cards:cards.length,overflowCount:overflow.length,overflow:overflow.slice(0,6),overlap,
      addDisabled:find("button","+ 添加变体").disabled,mainSlots:pane.querySelectorAll(".listing-sku-main-slot").length,
      secondaryCount:row.querySelectorAll(".listing-sku-secondary-slots img").length,more:row.querySelector(".listing-sku-secondary-slots>span")?.textContent};
  },
  edit:async(i,amount)=>typeText(rowInput(i,"采购成本（¥）"),String(amount)),
  restorePurchase:async(i)=>{
    const selector=rowInput(i,"采购成本（¥）");
    const target=String(variants[i-1].purchase_cost_cny??"");
    await typeText(selector,target);
    check(q(selector).value===target,"restored purchase cost input value mismatch");
    return dirty;
  },
  stock:async()=>{
    const open=await measure(()=>click("button","批量改库存"));
    const select=await measure(()=>click("button","全选 SKU"));
    flushSync(()=>q('input[aria-label="批量选择变体 1"]').click());
    const preview=await measure(()=>input('input[aria-label="批量修改值"]',"37"));
    const count=q('[aria-label="批量修改预览"]').children.length;
    check(q(rowInput(2,"可售库存")).value==="0","stock preview changed draft");
    const apply=await measure(()=>click("button","应用批量修改"));
    check(q(rowInput(1,"可售库存")).value===""&&q(rowInput(2,"可售库存")).value==="37"&&q(rowInput(100,"可售库存")).value==="37","stock batch target mismatch");
    return {open,select,preview,apply,count};
  },
  sku:async()=>{
    const open=await measure(()=>click("button","批量改编码"));
    input(".listing-sku-batch select","sequence");
    input('input[aria-label="批量修改值"]',"NEW-");
    const select=await measure(()=>click("button","全选 SKU"));
    const count=q('[aria-label="批量修改预览"]').children.length;
    check(q(rowInput(100,"SKU")).value==="SKU-100","code preview changed draft");
    const apply=await measure(()=>click("button","应用批量修改"));
    check(q(rowInput(1,"SKU")).value==="NEW-1"&&q(rowInput(100,"SKU")).value==="NEW-100","SKU sequence failed");
    return {open,select,apply,count};
  },
  benchmarkStock:async(amount)=>{
    const before=Array.from({length:size},(_,i)=>q(rowInput(i+1,"可售库存")).value);
    const open=await measure(()=>click("button","批量改库存"));
    const select=await measure(()=>click("button","全选 SKU"));
    flushSync(()=>q('input[aria-label="批量选择变体 1"]').click());
    const preview=await measure(()=>input('input[aria-label="批量修改值"]',String(amount)));
    check(q('[aria-label="批量修改预览"]').children.length===size-1,"benchmark preview count");
    check(before.every((v,i)=>q(rowInput(i+1,"可售库存")).value===v),"benchmark preview mutation");
    const apply=await measure(()=>click("button","应用批量修改"));
    check(q(rowInput(1,"可售库存")).value===before[0]&&Array.from({length:size-1},(_,i)=>q(rowInput(i+2,"可售库存")).value).every(v=>v===String(amount)),"benchmark applied incorrect rows");
    return {open,select,preview,apply};
  },
  benchmarkTrial:async(amount)=>window.skuFixture.benchmarkStock(amount),
  typingTarget:()=>{
    const selector=rowInput(Math.max(1,Math.ceil(size/2)),"采购成本（¥）");
    return {selector,next:q(selector).value==="22.25"?"23.25":"22.25"};
  },
  prepareTyping:selector=>{
    const el=q(selector);check(el&&!el.disabled,"missing CDP typing target "+selector);
    if(typingListener)el.removeEventListener("input",typingListener);
    typingSelector=selector;typingStarted=performance.now();typingInputEvents=[];
    typingListener=event=>typingInputEvents.push({inputType:event.inputType??"",data:event.data??null});
    el.addEventListener("input",typingListener);
    commits=[];globalThis.__ds06cRowCommits=[];el.focus();el.select();
    return true;
  },
  finishTyping:async(value,keyMs)=>{
    const el=q(typingSelector);check(el&&el.value===value,"CDP multi-key SKU typing did not survive");
    await frame();
    const renders=commits.slice();
    const result={commitMs:keyMs.reduce((sum,n)=>sum+n,0),frameMs:performance.now()-typingStarted,
      reactCommits:renders.length,reactMs:import.meta.env.PROD?null:renders.reduce((sum,r)=>sum+r.actualDuration,0),
      keyMs,inputEvents:typingInputEvents.slice(),rowCommits:globalThis.__ds06cRowCommits.slice()};
    check(result.inputEvents.length===value.length+1,"unexpected native input event count "+result.inputEvents.length);
    check(result.inputEvents[0].inputType==="deleteContentBackward","clear action was not a real Backspace input event");
    el.removeEventListener("input",typingListener);typingListener=null;
    el.blur();await frame();
    check(el.value===value,"SKU text changed on blur before commit");
    return result;
  },
  benchmarkSingleRowEdit:async()=>{
    const index=Math.max(1,Math.ceil(size/2));
    const selector=rowInput(index,"采购成本（¥）");
    const next=q(selector).value==="21.25"?"22.25":"21.25";
    const result=await typeText(selector,next);
    check(q(selector).value===next,"single-row edit did not update the selected SKU");
    return result;
  },
  benchmarkSequencePreview:async(prefix)=>{
    click("button","批量改编码");
    click("button","全选 SKU");
    input(".listing-sku-batch select","sequence");
    const result=await measure(()=>input('input[aria-label="批量修改值"]',prefix));
    check(q('[aria-label="批量修改预览"]').children.length===size,"sequence preview count");
    check(Array.from({length:size},(_,i)=>q(rowInput(i+1,"SKU")).value).every((sku,i)=>sku==="SKU-"+(i+1)),"sequence preview changed draft");
    click("button","取消批量修改");
    return result;
  },
  benchmarkSpecSearch:async()=>{
    const selector='input[aria-label="搜索规格 COLOR"]';
    if(q(selector).value!=="")input(selector,"");
    const result=await measure(()=>input(selector,"Fixture Color 9"));
    for(const row of [1,size]){
      const options=[...q('select[aria-label="变体 '+row+' Color"]').options].map(option=>option.textContent);
      check(options.some(value=>value==="Fixture Color 9"),"spec search did not update row "+row);
      check(!options.some(value=>value==="Fixture Color 3"),"spec search did not filter row "+row);
      check(q('select[aria-label="变体 '+row+' Color"]').value==="52049","spec search lost selected official value at row "+row);
    }
    input(selector,"");
    await frame();
    return result;
  },
  save:async()=>{
    const selector=rowInput(Math.max(1,Math.ceil(size/2)),"采购成本（¥）");
    const next=q(selector).value==="23.25"?"24.25":"23.25";
    await typeText(selector,next,false);
    flushSync(()=>q(selector).dispatchEvent(new KeyboardEvent("keydown",{key:"s",ctrlKey:true,bubbles:true,cancelable:true})));
  },
  count:()=>document.querySelectorAll(".listing-variant-card").length
};
`;

// The shipping-performance gate runs against Vite's minified production build.
// Dev-mode React Profiler measurements remain visible diagnostics only.
// The relative allowance is calibrated from paired same-runner measurements;
// frameMs is reported separately because double-rAF timing is vsync-quantized.
function ds06cMedianLimit(baseline){
  assert.ok(Number.isFinite(baseline)&&baseline>0,"invalid baseline median");
  return baseline+Math.max(1,baseline*0.2);
}
function assertDs06cMedianGate(size,action,metric,baseline,optimized){
  const limit=ds06cMedianLimit(baseline);
  assert.ok(Number.isFinite(optimized)&&optimized>=0&&optimized<=limit,
    "DS-06C performance regression: "+size+" SKU "+action+" "+metric+
    " baseline="+baseline+" optimized="+optimized+" limit="+limit);
}
test("DS-06C median gate rejects observed regressed samples and invalid measurements",()=>{
  // Real logged observations: isolated run 47980054359 (20 SKU select)
  // and 47981237970 (20 SKU apply, diagnostic rather than gated).
  assert.throws(()=>assertDs06cMedianGate(20,"select","reactMs",5.4,11.2),/performance regression/);
  assert.throws(()=>assertDs06cMedianGate(20,"apply","commitMs",6.6,25),/performance regression/);
  assert.doesNotThrow(()=>assertDs06cMedianGate(20,"preview","commitMs",6,1.6));
  assert.throws(()=>assertDs06cMedianGate(20,"preview","commitMs",0,1),/invalid baseline/);
  assert.throws(()=>assertDs06cMedianGate(20,"preview","commitMs",6,NaN),/performance regression/);
});
// Actual Vite config, ordinary production React and default minification.
// Fixture-only multi-entry build in memory: never overwrite release dist.
async function ds06cProductionServer(plugin){
  const previous=process.env.NODE_ENV;
  let result;
  try{
    process.env.NODE_ENV="production";
    result=await build({mode:"production",publicDir:false,plugins:[plugin],
      build:{write:false,rollupOptions:{input:{optimized:"/sku-frame.js",baseline:"/sku-frame-baseline.js"}}}});
  }finally{
    if(previous===undefined)delete process.env.NODE_ENV;else process.env.NODE_ENV=previous;
  }
  const outputs=(Array.isArray(result)?result:[result]).flatMap(r=>r.output??[]);
  const files=new Map(outputs.map(o=>["/"+o.fileName,o.type==="chunk"?o.code:o.source]));
  const entry=Object.fromEntries(outputs.filter(o=>o.type==="chunk"&&o.isEntry).map(o=>[o.name,"/"+o.fileName]));
  const css=outputs.filter(o=>o.type==="asset"&&o.fileName.endsWith(".css")).map(o=>"/"+o.fileName);
  assert.ok(entry.baseline&&entry.optimized&&entry.baseline!==entry.optimized,"production entries not isolated");
  assert.ok(css.length>0,"production CSS was not emitted");
  console.log("DS06C_PRODUCTION_BUILD "+JSON.stringify({entry,css,assets:files.size,mode:"production",minify:"Vite default"}));
  const httpServer=createHttpServer((req,res)=>{
    const url=new URL(req.url,"http://127.0.0.1");
    if(url.pathname==="/sku-frames"){
      const script=entry[url.searchParams.get("impl")==="baseline"?"baseline":"optimized"];
      res.setHeader("Content-Type","text/html; charset=utf-8");
      res.end('<!doctype html><html><head>'+css.map(href=>'<link rel="stylesheet" href="'+href+'">').join("")+'</head><body><main></main><script type="module" src="'+script+'"></script></body></html>');
      return;
    }
    if(!files.has(url.pathname)){res.statusCode=404;res.end();return;}
    res.setHeader("Content-Type",url.pathname.endsWith(".css")?"text/css; charset=utf-8":url.pathname.endsWith(".js")?"text/javascript; charset=utf-8":"application/octet-stream");
    res.end(files.get(url.pathname));
  });
  return {httpServer,listen:()=>new Promise((resolve,reject)=>{
    httpServer.once("error",reject);httpServer.listen(0,"127.0.0.1",resolve);
  }),close:()=>new Promise((resolve,reject)=>httpServer.close(error=>error?reject(error):resolve()))};
}
for(const production of [false,true])test(production?
  "DS-06C Vite production-build paired SKU performance":
  "DS-06C real-clock product-box split layout and paired SKU performance",{timeout:300_000},async()=>{
  const readBaseline=async(name,expected)=>{
    const bytes=await readFile(new URL("./fixtures/ds06c-"+name+".txt",import.meta.url));
    const actual=createHash("sha1").update("blob "+bytes.length+"\0").update(bytes).digest("hex");
    assert.equal(actual,expected,"fixed DS-06C baseline source changed");
    return bytes.toString("utf8");
  };
  const baselineSource=await readBaseline("editor",DS06C_BASELINE_BLOBS.editor);
  const baselineUx=await readBaseline("ux",DS06C_BASELINE_BLOBS.ux);
  const baselineParent=await readBaseline("parent",DS06C_BASELINE_BLOBS.parent);
  const plugin={name:"ds06c-frames",enforce:"pre",
      resolveId(id){if(id==="./auth")return "\0sku-auth";if(id==="/sku-frame.js")return "\0sku-frame.js";if(id==="/sku-frame-baseline.js")return "\0sku-frame-baseline.js";},
      async load(id){
        if(!production&&id.endsWith("/ListingFieldsEditor.tsx")){
          // Load raw TSX before Vite/React transform plugins rewrite it.
          const code=await readFile(new URL("../src/ListingFieldsEditor.tsx",import.meta.url),"utf8");
          const start='return <div className="listing-variant-card-fields listing-sku-values">';
          const end='  </div>;\n});\ntype Props={store:ProductDraftStore';
          assert.ok(code.includes(start)&&code.includes(end),"row profiler raw-source insertion points missing");
          return 'import { Profiler as RowProfiler } from "react";\n'+code.replace(start,'return <RowProfiler id={"sku-"+uid} onRender={()=>globalThis.__ds06cRowCommits?.push(index+1)}><div className="listing-variant-card-fields listing-sku-values">').replace(end,'  </div></RowProfiler>;\n});\ntype Props={store:ProductDraftStore');
        }
        if(id==="\0sku-auth")return 'const lifetime=new AbortController().signal; export const authLifetime=()=>lifetime; export const getAccessToken=async()=>"fixture"; export const rejectSession=()=>{}';if(id==="\0sku-frame.js")return skuFrameFixture;if(id==="\0sku-frame-baseline.js")return skuFrameFixture.replace('import OwnProductsPage from "/src/OwnProductsPage.tsx";','import OwnProductsPage from "/src/OwnProductsPage.tsx?ds06c-baseline";');},
      transform(code,id){
        if(id.endsWith("/OwnProductsPage.tsx?ds06c-baseline"))return baselineParent.replace('from "./ListingFieldsEditor"','from "./ListingFieldsEditor.tsx?ds06c-baseline"')+'\nObject.assign(globalThis,{__ds06cParentBaseline:"'+DS06C_BASELINE_BLOBS.parent+'"});';
        if(id.endsWith("/ListingFieldsEditor.tsx?ds06c-baseline")){
          assert.ok(baselineSource.includes('from "./editorUx"'));
          return baselineSource.replace('from "./editorUx"','from "./editorUx.ts?ds06c-baseline"')+
            '\nObject.assign(globalThis,{__ds06cEditorBaseline:"'+DS06C_BASELINE_BLOBS.editor+'"});';
        }
        if(id.endsWith("/editorUx.ts?ds06c-baseline"))return baselineUx+
          '\nObject.assign(globalThis,{__ds06cUxBaseline:"'+DS06C_BASELINE_BLOBS.ux+'"});';
      },
      configureServer(server){server.middlewares.use(async(req,res,next)=>{
        if(req.url.split("?")[0]!=="/sku-frames")return next();
        res.setHeader("Content-Type","text/html; charset=utf-8");
        const script=new URL(req.url,"http://localhost").searchParams.get("impl")==="baseline"?"/sku-frame-baseline.js":"/sku-frame.js";
        res.end(await server.transformIndexHtml(req.url,'<!doctype html><html><head></head><body><main></main><script type="module" src="'+script+'"></script></body></html>'));
      });}};
  const server=production?await ds06cProductionServer(plugin):await createServer({
    server:{port:0},optimizeDeps:{include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
    plugins:[plugin]
  });
  const profile=await mkdtemp(join(tmpdir(),"una-sku-frames-"));
  const sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
  let browser,socket,diagnostics="",launchError;
  try{
    await server.listen();
    const port=server.httpServer.address().port;
    const chrome=process.env.CHROME_BIN??(process.platform==="win32"?"C:/Program Files/Google/Chrome/Application/chrome.exe":"google-chrome");
    browser=spawn(chrome,["--headless","--no-sandbox","--disable-background-networking",
      "--disable-background-timer-throttling","--disable-renderer-backgrounding","--window-size=1440,1000",
      "--remote-debugging-port=0","--user-data-dir="+profile,"about:blank"],{stdio:["ignore","ignore","pipe"]});
    browser.stderr.on("data",chunk=>{diagnostics=(diagnostics+chunk).slice(-5000);});
    browser.on("error",error=>{launchError=error;});
    const until=async(fn,ms,message)=>{
      const end=Date.now()+ms;
      while(Date.now()<end){
        if(launchError)throw launchError;
        if(browser.exitCode!==null)throw new Error("Chrome exited: "+diagnostics);
        const value=await fn();if(value)return value;await sleep(25);
      }
      throw new Error(message+"\n"+diagnostics);
    };
    const debugPort=await until(async()=>{try{return (await readFile(join(profile,"DevToolsActivePort"),"utf8")).split("\n")[0];}catch{return null;}},10000,"CDP endpoint missing");
    const page=await until(async()=>{try{return (await (await fetch("http://127.0.0.1:"+debugPort+"/json/list")).json()).find(x=>x.type==="page");}catch{return null;}},5000,"CDP page missing");
    socket=new WebSocket(page.webSocketDebuggerUrl);
    await new Promise((resolve,reject)=>{socket.addEventListener("open",resolve,{once:true});socket.addEventListener("error",reject,{once:true});});
    let seq=0;const pending=new Map();
    const call=(method,params={})=>new Promise((resolve,reject)=>{const id=++seq;pending.set(id,{resolve,reject});socket.send(JSON.stringify({id,method,params}));});
    const svg=Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="640" height="480"><rect width="640" height="480" fill="navy"/></svg>').toString("base64");
    socket.addEventListener("message",event=>{
      const msg=JSON.parse(String(event.data));
      if(msg.id&&pending.has(msg.id)){
        const {resolve,reject}=pending.get(msg.id);pending.delete(msg.id);
        if(msg.error)reject(new Error(JSON.stringify(msg.error)));else resolve(msg.result);
      }else if(msg.method==="Fetch.requestPaused"){
        const bad=msg.params.request.url.endsWith("/bad.svg");
        void call("Fetch.fulfillRequest",{requestId:msg.params.requestId,responseCode:bad?404:200,
          responseHeaders:[{name:"Content-Type",value:"image/svg+xml"},{name:"Cache-Control",value:"no-store"}],body:bad?"":svg})
          .catch(error=>{diagnostics+="\n"+error.message;});
      }else if(msg.method==="Runtime.exceptionThrown")diagnostics=(diagnostics+"\n"+JSON.stringify(msg.params.exceptionDetails)).slice(-5000);
    });
    const evaluate=async expression=>{
      const res=await call("Runtime.evaluate",{expression,returnByValue:true,awaitPromise:true});
      if(res.exceptionDetails)throw new Error(JSON.stringify(res.exceptionDetails));
      return res.result?.value;
    };
    const benchmarkSingleRowTyping=async()=>{
      const target=await evaluate("window.skuFixture.typingTarget()");
      await evaluate("window.skuFixture.prepareTyping("+JSON.stringify(target.selector)+")");
      const keyMs=[];
      const send=async(action)=>{
        const before=await evaluate("performance.now()");
        if(action==="backspace"){
          await call("Input.dispatchKeyEvent",{type:"keyDown",key:"Backspace",code:"Backspace",windowsVirtualKeyCode:8});
          await call("Input.dispatchKeyEvent",{type:"keyUp",key:"Backspace",code:"Backspace",windowsVirtualKeyCode:8});
        }else{
          await call("Input.insertText",{text:action});
        }
        const after=await evaluate("performance.now()");
        keyMs.push(after-before);
        return await evaluate("document.querySelector("+JSON.stringify(target.selector)+").value");
      };
      assert.equal(await send("backspace"),"","CDP Backspace did not clear selected SKU input");
      let expected="";
      for(const char of target.next){
        expected+=char;
        assert.equal(await send(char),expected,"CDP insertText did not preserve typed SKU input");
      }
      return evaluate("window.skuFixture.finishTyping("+JSON.stringify(target.next)+","+JSON.stringify(keyMs)+")");
    };

    await call("Runtime.enable");await call("Page.enable");await call("Performance.enable");
    await call("Fetch.enable",{patterns:[{urlPattern:"https://ds06c-fixture.invalid/*",requestStage:"Request"}]});
    await call("Emulation.setDeviceMetricsOverride",{width:1440,height:1000,deviceScaleFactor:1,mobile:false});
    await call("Page.navigate",{url:"http://127.0.0.1:"+port+"/sku-frames"});
    await until(()=>evaluate("!!document.querySelector('[aria-label=\"打开产品箱商品 SKU fixture\"]')"),8000,"product fixture missing");
    await evaluate("window.skuFixture.openProduct()");
    await until(()=>evaluate("window.skuFixture.count()===100&&!!document.querySelector('select[aria-label=\"变体 100 Color\"]')"),10000,"100 SKU or official rules missing");
    assert.equal(await evaluate("window.skuFixture.state().production"),production,"incorrect runtime mode");
    const opened=await evaluate("window.skuFixture.openTab()");
    await evaluate('document.querySelector(".sku-combination").click()');
    assert.equal(await evaluate('document.querySelector(".sku-details").hidden'),false);
    const layouts=[];
    for(const width of [1440,1320,1000]){
      for(const ratio of [30,50,70]){
        const m=await evaluate("window.skuFixture.layout("+width+","+ratio+")");
        layouts.push(m);
        console.log("DS06C_LAYOUT "+JSON.stringify(m));
        assert.equal(m.actualRatio,ratio);
        assert.equal(m.cards,100);assert.equal(m.mainSlots,100);assert.equal(m.secondaryCount,3);assert.equal(m.more,"+2");
        assert.equal(m.addDisabled,true,"101st SKU enabled");
        assert.ok(m.rightPx>=298&&m.leftPx>=273,"minimum pane width violated");
        assert.equal(m.overflowCount,0,"SKU controls escaped card/pane: "+JSON.stringify(m));
        assert.equal(m.overlap,false,"SKU cells overlap: "+JSON.stringify(m));
        assert.ok(m.paneScroll<=m.paneClient+2,"unexpected horizontal pane overflow: "+JSON.stringify(m));
      }
    }
    const before=await evaluate("window.skuFixture.state()");
    assert.equal(before.dirty,false,"product fixture must start clean");
    await evaluate("window.skuFixture.edit(50,'21.25')");
    assert.equal((await evaluate("window.skuFixture.state()")).dirty,true,"single SKU edit did not mark draft dirty");
    await evaluate("window.skuFixture.edit(49,'21.25')");
    assert.equal(await evaluate("window.skuFixture.restorePurchase(50)"),true,"restoring one SKU must retain another dirty SKU");
    assert.equal(await evaluate("window.skuFixture.restorePurchase(49)"),false,"restoring the final dirty SKU must clear dirty state");
    const edit=[];
    for(const i of [1,50,100])edit.push({index:i,...await evaluate("window.skuFixture.edit("+i+",'21.25')")});
    const stock=await evaluate("window.skuFixture.stock()");
    const sku=await evaluate("window.skuFixture.sku()");
    const middle=await evaluate("window.skuFixture.state()");
    assert.equal(middle.writes,0);assert.equal(middle.reads,before.reads);assert.equal(middle.publishCalls,0);assert.equal(middle.dirty,true);
    assert.equal(stock.count,99);assert.equal(sku.count,100);
    await evaluate("window.skuFixture.save()");
    await until(()=>evaluate("window.skuFixture.state().writes===1&&document.body.textContent.includes('已保存到产品箱')"),8000,"fixture CAS save missing");
    const final=await evaluate("window.skuFixture.state()");
    assert.equal(final.savedBody.expected_revision,7);assert.equal(final.publishCalls,0);
    const rows=final.savedBody.listing_fields.variants;
    assert.equal(rows.length,100);
    for(let i=0;i<100;i++){
      const original=final.original[i],actual=rows[i];
      assert.deepEqual(actual,{...original,seller_sku:"NEW-"+(i+1),available_quantity:i===0?null:37,purchase_cost_cny:i===49?"23.25":[0,99].includes(i)?"21.25":original.purchase_cost_cny},"unexpected row mutation at "+i);
    }
    console.log((production?"DS06C_PROD_PERF ":"DS06C_PERF ")+JSON.stringify({clock:"real Chromium performance.now / double RAF",production,opened,edit,stock,sku,rows:rows.length,reads:final.reads,writes:final.writes}));
    // Paired performance run: same browser, runner, fixture and viewport.
    // Each implementation gets 21 measured samples per size in ABBA order:
    // A=baseline, B=optimized, B=optimized, A=baseline (10/10/11/11).
    // commitMs/reactMs are primary unquantized metrics; frameMs is context only.
    // Spec-search measurements run after the batch suite so their state churn
    // cannot contaminate open/select/preview/apply/sequence timings.
    const paired={};
    const tabOpenSamples={baseline:[],optimized:[]};
    const sessions=[["baseline",10],["optimized",10],["optimized",11],["baseline",11]];
    const summarize=(samples,action,metric)=>{
      assert.equal(samples.length,21,"incomplete performance sample set");
      assert.ok(samples.every(sample=>(production?sample[action].reactCommits===0&&sample[action].reactMs===null:
         (["singleRowEdit","singleRowTyping"].includes(action)?sample[action].reactCommits>=0:sample[action].reactCommits>0))&&
         Number.isFinite(sample[action][metric])&&sample[action][metric]>=0),"invalid performance sample "+action+" "+metric);
      const values=samples.map(sample=>sample[action][metric]).sort((a,b)=>a-b);
      const percentile=q=>values[Math.ceil(values.length*q)-1];
      return {n:values.length,median:values[Math.floor(values.length/2)],p90:percentile(.9),max:values.at(-1),samples:samples.map(sample=>sample[action][metric])};
    };
    for(const size of [10,20,50,100]){
      const measurements={baseline:[],optimized:[]};
      const searchMeasurements={baseline:[],optimized:[]};
      for(const [impl,count] of sessions){
        await call("Page.navigate",{url:"http://127.0.0.1:"+port+"/sku-frames?size="+size+"&impl="+impl});
        await until(()=>evaluate("new URL(location.href).searchParams.get('impl')==='"+impl+"'&&!!document.querySelector('[aria-label=\"打开产品箱商品 SKU fixture\"]')"),10000,"paired product missing "+size+" "+impl);
        const identity=await evaluate("({editor:globalThis.__ds06cEditorBaseline??null,ux:globalThis.__ds06cUxBaseline??null,parent:globalThis.__ds06cParentBaseline??null})");
        assert.deepEqual(identity,impl==="baseline"?DS06C_BASELINE_BLOBS:{editor:null,ux:null,parent:null},"paired implementation identity mismatch");
        assert.equal(await evaluate("window.skuFixture.state().production"),production,"incorrect paired runtime mode");
        await evaluate("window.skuFixture.openProduct()");
        await until(()=>evaluate("window.skuFixture.count()==="+size+"&&!!document.querySelector('select[aria-label=\"变体 "+size+" Color\"]')"),12000,"paired SKU rules missing "+size+" "+impl);
        // Both implementations now share exact natural card heights.
        const tabOpen=await evaluate("window.skuFixture.openTab()");
        if(production&&size===100)tabOpenSamples[impl].push(tabOpen);
        const geometry=await evaluate("window.skuFixture.layout(1000,70)");
        assert.equal(geometry.overflowCount,0);
        // Independent functional regression, excluded from the timing samples.
        // Measure default vs explicitly visible on the same card layout, not
        // against the old editor's different geometry.
        if(impl==="optimized"){
          for(const [width,ratio] of [[1320,30],[1000,70]]){
            await evaluate("window.skuFixture.layout("+width+","+ratio+")");
            const g=await evaluate("window.skuFixture.scrollGeometry()");
            console.log("DS06C_SCROLL_GEOMETRY "+JSON.stringify({production,width,ratio,...g}));
            assert.deepEqual(g.visibility,["visible"],"SKU cards must not use estimated offscreen height");
            const expected=g.visible.top.height;
            assert.ok(expected>g.visible.top.client,"SKU fixture is not scrollable");
            for(const run of [g.natural,g.visible]){
              for(const phase of ["top","middle","bottom","restored"])
                assert.ok(Math.abs(run[phase].height-expected)<=1,"SKU scroll height changed at "+phase+": "+JSON.stringify(g));
              assert.ok(Math.abs(run.middle.top-Math.round((expected-run.middle.client)/2))<=1,"SKU middle anchor shifted");
              assert.ok(Math.abs(run.bottom.top-(expected-run.bottom.client))<=1,"SKU bottom was not reachable");
              assert.ok(run.lastReachable,"last SKU is not reachable at bottom");
              assert.equal(run.restored.top,0,"SKU scroll could not return to top");
            }
          }
        }
        // Warm every measured path once; warm-up is excluded from all statistics.
        await benchmarkSingleRowTyping();
        await evaluate("window.skuFixture.benchmarkTrial(36)");
        await evaluate("window.skuFixture.benchmarkSequencePreview('WARM-')");
        await evaluate("window.skuFixture.benchmarkSingleRowEdit()");
        await evaluate("window.skuFixture.benchmarkSpecSearch()");
        for(let i=0;i<count;i++){
          const singleRowTyping=await benchmarkSingleRowTyping();
          const trial=await evaluate("window.skuFixture.benchmarkTrial("+(i%2===0?37:38)+")");
          const sequencePreview=await evaluate("window.skuFixture.benchmarkSequencePreview('SEQ-')");
          const singleRowEdit=await evaluate("window.skuFixture.benchmarkSingleRowEdit()");
          measurements[impl].push({...trial,sequencePreview,singleRowEdit,singleRowTyping});
        }
        // Separate 21-sample search run after batch timings; each query starts
        // and ends empty and verifies first + last SKU plus selected official value.
        for(let i=0;i<count;i++)searchMeasurements[impl].push({specSearch:await evaluate("window.skuFixture.benchmarkSpecSearch()")});
        // Separate diagnostics: not included in the 21 samples or median gate.
        if((size===10||size===20)&&count===10){
          const counters=async()=>Object.fromEntries((await call("Performance.getMetrics")).metrics.map(x=>[x.name,x.value]));
          await call("Profiler.enable");await call("Profiler.setSamplingInterval",{interval:1000});
          const beforeMetrics=await counters();
          await call("Profiler.start");
          const diagnosticTrials=[];
          for(const amount of [41,42,43])diagnosticTrials.push(await evaluate("window.skuFixture.benchmarkTrial("+amount+")"));
          const {profile:cpu}=await call("Profiler.stop");
          await call("Profiler.disable");
          const afterMetrics=await counters();
          const names=["ScriptDuration","LayoutDuration","RecalcStyleDuration","TaskDuration","LayoutCount","RecalcStyleCount","JSHeapUsedSize"];
          const deltas=Object.fromEntries(names.filter(n=>Number.isFinite(beforeMetrics[n])&&Number.isFinite(afterMetrics[n])).map(n=>[n,afterMetrics[n]-beforeMetrics[n]]));
          const nodes=new Map(cpu.nodes.map(node=>[node.id,node.callFrame]));
          const self=new Map();
          for(let i=0;i<(cpu.samples??[]).length;i++){
            const f=nodes.get(cpu.samples[i]);if(!f)continue;
            const name=f.functionName+" @ "+f.url.split("/").slice(-2).join("/");
            self.set(name,(self.get(name)??0)+(cpu.timeDeltas?.[i]??0));
          }
          console.log("DS06C_DIAGNOSTIC "+JSON.stringify({production,size,impl,trials:diagnosticTrials,deltas,
            durationUnit:"seconds for CDP Duration counters, microseconds for CPU self time, bytes for heap",
            top:[...self].sort((a,b)=>b[1]-a[1]).slice(0,25)}));
        }
        if(!production){
          assert.ok(measurements.baseline.every(sample=>sample.singleRowEdit.reactCommits>0),
            "fixed baseline must commit React for a single-row edit");
          assert.ok(measurements.optimized.every(sample=>sample.singleRowEdit.rowCommits.length>0&&sample.singleRowEdit.rowCommits.every(row=>row===Math.max(1,Math.ceil(size/2)))),
            "single-row edit must commit only the selected subscribed SKU main-fields subtree");
          assert.ok(measurements.baseline.every(sample=>sample.singleRowTyping.reactCommits>=5),
            "fixed baseline must commit React for individual typed characters");
          assert.ok(measurements.optimized.every(sample=>sample.singleRowTyping.rowCommits.length>=5&&sample.singleRowTyping.rowCommits.every(row=>row===Math.max(1,Math.ceil(size/2)))),
            "multi-key typing must update the selected SKU without committing other main-fields subtrees");
        }
        const state=await evaluate("window.skuFixture.state()");
        assert.equal(state.writes,0);assert.equal(state.reads,2);assert.equal(state.publishCalls,0);
      }
      const report=(samples,actions)=>Object.fromEntries(actions.map(action=>[
        action,Object.fromEntries((production?["commitMs","frameMs"]:["commitMs","reactMs","frameMs"]).map(metric=>[metric,summarize(samples,action,metric)]))
      ]));
      paired[size]={
        baseline:report(measurements.baseline,["open","select","preview","apply","sequencePreview","singleRowEdit","singleRowTyping"]),
        optimized:report(measurements.optimized,["open","select","preview","apply","sequencePreview","singleRowEdit","singleRowTyping"]),
        specSearch:{baseline:report(searchMeasurements.baseline,["specSearch"]).specSearch,
          optimized:report(searchMeasurements.optimized,["specSearch"]).specSearch}
      };
      console.log((production?"DS06C_PROD_PAIRED_21 ":"DS06C_DEV_INSTRUMENTED_RAW_21 ")+JSON.stringify({size,comparativeTimingValid:production,baseline:paired[size].baseline,optimized:paired[size].optimized,specSearch:paired[size].specSearch}));
    }
    if(production){
      const tabMedian=values=>{const sorted=values.slice().sort((a,b)=>a-b),middle=Math.floor(sorted.length/2);return sorted.length%2?sorted[middle]:(sorted[middle-1]+sorted[middle])/2;};
      console.log("DS06C_TAB_OPEN_100_EXPLORATORY "+JSON.stringify({
        comparableForAcceptance:false,reason:"two samples per implementation only",
        baseline:tabOpenSamples.baseline,optimized:tabOpenSamples.optimized,
        baselineFrameMedian:tabMedian(tabOpenSamples.baseline.map(x=>x.frameMs)),
        optimizedFrameMedian:tabMedian(tabOpenSamples.optimized.map(x=>x.frameMs)),
        baselineCommitMedian:tabMedian(tabOpenSamples.baseline.map(x=>x.commitMs)),
        optimizedCommitMedian:tabMedian(tabOpenSamples.optimized.map(x=>x.commitMs))
      }));
      // Gate the minified production runtime used by the desktop app. Development
      // React instrumentation remains diagnostic and must not block shipping code.
      const observations=[];
      for(const size of [10,20,50,100])for(const action of ["open","select","preview","apply","sequencePreview","singleRowEdit","singleRowTyping","specSearch"]){
        const b=action==="specSearch"?paired[size].specSearch.baseline:paired[size].baseline[action];
        const o=action==="specSearch"?paired[size].specSearch.optimized:paired[size].optimized[action];
        const baseline=b.commitMs.median,optimized=o.commitMs.median;
        const limit=ds06cMedianLimit(baseline);
        observations.push({size,action,baseline,optimized,limit,pass:optimized<=limit,
          baselineP90:b.commitMs.p90,optimizedP90:o.commitMs.p90});
      }
      console.log("DS06C_PROD_MEDIAN_GATE "+JSON.stringify(observations));
      for(const item of observations)
        assert.ok(item.pass,"DS-06C production performance regression: "+JSON.stringify(item));
      return;
    }
    // Only the optimized development entry has per-row Profiler boundaries.
    // Raw timing output is useful for debugging, but not a valid A/B comparison.
    // Do not report regression ratios, tolerance verdicts, or acceptance from it.
    console.log("DS06C_DEV_PROBE_SCOPE "+JSON.stringify({
      comparativeTimingValid:false,reason:"optimized-only row profiler boundaries",
      acceptedEvidence:"target-row commit identity and functional assertions only"
    }));
  }finally{
    socket?.close();
    if(browser&&browser.exitCode===null){
      const exited=new Promise(resolve=>browser.once("exit",resolve));
      browser.kill();await Promise.race([exited,sleep(3000)]);
      if(browser.exitCode===null)browser.kill("SIGKILL");
    }
    await server.close();
    await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});
  }
});
