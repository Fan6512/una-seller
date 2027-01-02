import { useConfirmation } from "./uiInteractions";
import { Button } from "./ui";
import Icon from "./Icon";
import CategoryAttributesForm, { choicesFor, enumOnly, requiredAttribute, unitsFor, variantRuleEditable } from "./CategoryAttributesForm";
import AICopyPanel from "./AICopyPanel";
import type { ProductShortcuts } from "./productEditorShortcuts";
import type { CategoryAttributeValue, ListingFields, ListingVariant } from "./listingFields";
import type { ProductDraftStore, SkuUid } from "./productDraftStore";
import { pricingReason, detectTitleLanguage, listingTextCount, localizedTitleLimit, preferredTitle } from "./listingFields";
import { getCBTCategorySuggestions, type AICopyProduct, type CBTCategorySuggestion, type CBTCategoryRules, type CBTAttributeRule } from "./collections";
import { memo, useCallback, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { buildVariantCombinationPreview } from "./variantCombinationPreview";
import { toggleVariantImage, renameVariantAttribute, planSecondaryImageReuse, planVariantBatch, type VariantBatchKind, type VariantSkuMode } from "./editorUx";
import { Tooltip } from "./uiInteractions";
import ListingGalleryWall from "./ListingGalleryWall";
import LocalBackgroundEditor from "./LocalBackgroundEditor";
import { useOperationFeedback } from "./operationFeedbackContext";
import { useTitlePreference } from "./titleModePreference";
import "./listingEditorTabs.css";
import { packagePresentation, modelUsesOfficialEntry } from "./workbenchPresentation";

const EMPTY_GALLERY:NonNullable<ListingFields["images"]> = [];
const PACKAGE_ATTRIBUTE_IDS = ["PACKAGE_WEIGHT","PACKAGE_LENGTH","PACKAGE_WIDTH","PACKAGE_HEIGHT"] as const;
const isPackageAttribute = (id: string) => (PACKAGE_ATTRIBUTE_IDS as readonly string[]).includes(id);

const VARIANT_GLOSSARY:Record<string,string>={Color:"颜色",Colour:"颜色",Size:"尺寸",Style:"款式",Material:"材质",Voltage:"电压",
    Capacity:"容量",Black:"黑色",White:"白色",Red:"红色",Blue:"蓝色",Green:"绿色",Yellow:"黄色",
    Pink:"粉色",Purple:"紫色",Gray:"灰色",Grey:"灰色",Brown:"棕色",Orange:"橙色",
    Beige:"米色","Navy Blue":"藏青色",Silver:"银色",Gold:"金色",Khaki:"卡其色",Burgundy:"酒红色"};
const COMMON_COLORS=[
  ["黑","Black","#202124"],["蓝","Blue","#2670db"],["棕","Brown","#915837"],["灰","Gray","#93979e"],["绿","Green","#269657"],
  ["金","Gold","#d6aa3b"],["橙","Orange","#ff9024"],["粉红","Pink","#ffabc8"],["紫","Purple","#9154c9"],["红","Red","#e34444"],
  ["银","Silver","#c8cbd1"],["白","White","#fff"],["黄","Yellow","#ffda32"],["米黄","Beige","#eee1c6"],["透明","Clear","transparent"]
] as const;
const netBatchField="净回款（$） · 改为手动";
const batchLabels={sku:"批量改编码",stock:"批量改库存",cost:"批量改采购成本",net:"批量改净回款（$）"};
const newVariant=(category_attributes:CategoryAttributeValue[]):ListingVariant=>({
  seller_sku:"",variant_id:"",available_quantity:99,attributes:{},price:"",currency:"",image_urls:[],
  pricing:{mode:"auto"},purchase_cost_cny:"",target_net_proceeds_usd:"",category_attributes
});
type VariantSpecData=Pick<ListingVariant,"attributes"|"category_attributes">;
type VariantSpecChoice=ReturnType<typeof choicesFor>[number];
type VariantSpecFieldProps={
  rule:CBTAttributeRule;field:NonNullable<ListingVariant["category_attributes"]>[number]|undefined;issue:string;
  choices:ReturnType<typeof choicesFor>;units:ReturnType<typeof unitsFor>;candidate:VariantSpecChoice|undefined;
  label:string;customPlaceholder?:string;index:number;disabled:boolean;required:boolean;supported:boolean;hasChoices:boolean;enumOnly:boolean;search:string;
  bilingual:(name:string)=>string;normalize:(value:string)=>string;
  onSetOfficialSpec:(index:number,rule:CBTAttributeRule,entered:string,valueId?:string,unitId?:string)=>void;
};
const MemoVariantSpecField=memo(function MemoVariantSpecField({rule,field,issue,choices,units,candidate,label,customPlaceholder,index,disabled,required,supported,hasChoices,enumOnly,search,bilingual,normalize,onSetOfficialSpec}:VariantSpecFieldProps){
  return <div className="listing-variant-official">
    <strong>{bilingual(rule.name||rule.id)}{required&&" · 必填"}</strong>
    {supported?<>
      {hasChoices&&<select disabled={disabled} aria-label={label} value={field?.value_id??""}
        aria-required={required} aria-invalid={Boolean(issue)}
        onChange={e=>{const option=choices.find(option=>String(option.id)===e.target.value);onSetOfficialSpec(index,rule,option?.name??"",option?String(option.id):undefined);}}>
        <option value="">请选择官方值</option>
        {field?.value_id&&!choices.some(option=>String(option.id)===field.value_id)&&<option value={field.value_id} disabled>{field.value}（待核实）</option>}
        {choices.filter(option=>String(option.id)===field?.value_id||normalize(bilingual(option.name)).includes(normalize(search)))
          .map(option=><option key={String(option.id)} value={String(option.id)}>{bilingual(option.name)}</option>)}
      </select>}
      {!enumOnly&&<input disabled={disabled} aria-label={hasChoices?label+" 自定义值":label}
        aria-required={required} aria-invalid={Boolean(issue)}
        value={field?.value??""} placeholder={customPlaceholder??(rule.value_type==="string"?"English":"数字")}
        inputMode={rule.value_type==="string"?"text":"decimal"}
        maxLength={Math.min(rule.value_max_length||500,500)} onChange={e=>onSetOfficialSpec(index,rule,e.target.value,undefined,field?.unit_id)}/>}
      {rule.value_type==="number_unit"&&<select disabled={disabled} aria-label={label+" unit"} value={field?.unit_id??""}
        onChange={e=>onSetOfficialSpec(index,rule,field?.value??"",undefined,e.target.value||undefined)}>
        <option value="">单位</option>
        {field?.unit_id&&!units.some(unit=>unit.id===field.unit_id)&&<option value={field.unit_id} disabled>{field.unit_id}（待核实）</option>}
        {units.map(unit=><option key={unit.id} value={unit.id}>{unit.name}</option>)}
      </select>}
    </>:<small>特殊属性，保留历史值：{field?.value??"—"}</small>}
    {candidate&&<button type="button" disabled={disabled}
      onClick={()=>onSetOfficialSpec(index,rule,candidate.name,String(candidate.id))}>匹配 {bilingual(candidate.name)}</button>}
    {issue&&<small className="listing-validation">{issue} · 可保存工作稿，刊登前修正</small>}
  </div>;
});
type VariantRawSpecsProps={
  attributes:ListingVariant["attributes"];categoryAttributes:ListingVariant["category_attributes"];
  index:number;duplicate:boolean;categoryId:string;childRuleIds:ReadonlySet<string>;disabled:boolean;
  updateVariant:(index:number,patch:Partial<ListingVariant>)=>void;
};
const MemoVariantRawSpecs=memo(function MemoVariantRawSpecs({attributes,categoryAttributes,index,duplicate,categoryId,childRuleIds,disabled,updateVariant}:VariantRawSpecsProps){
  return <div className="listing-variant-spec">
    <strong>原始规格（参考）</strong>
    {duplicate&&<small className="listing-validation">重复官方规格组合 · 可保存工作稿，刊登前修正</small>}
    {(categoryAttributes??[]).filter(attribute=>attribute.category_id!==categoryId||!childRuleIds.has(attribute.id)).map(attribute=><div key={attribute.category_id+":"+attribute.id}>
      <small>历史规格：{attribute.category_id} · {attribute.id} · {attribute.value}</small>
      <button type="button" disabled={disabled} onClick={()=>updateVariant(index,{category_attributes:(categoryAttributes??[]).filter(item=>item.category_id!==attribute.category_id||item.id!==attribute.id)})}>删除历史规格</button>
    </div>)}
    {Object.entries(attributes).map(([key,val],j)=><div className="listing-variant-attribute" key={j}>
      <input disabled={disabled} aria-label={"变体 "+(index+1)+" 属性 "+(j+1)+" 名称"} value={key} placeholder="Color / Size"
        onChange={e=>updateVariant(index,{attributes:renameVariantAttribute(attributes,key,e.target.value)})}/>
      <input disabled={disabled} aria-label={"变体 "+(index+1)+" 属性 "+(j+1)+" 值"} value={val} placeholder="Black / M"
        onChange={e=>updateVariant(index,{attributes:{...attributes,[key]:e.target.value}})}/>
      <button type="button" disabled={disabled} onClick={()=>{
        const next={...attributes};delete next[key];updateVariant(index,{attributes:next});
      }} aria-label={"删除变体 "+(index+1)+" 属性 "+(j+1)}><Icon name="close" size={14}/></button>
    </div>)}
    <button type="button" disabled={disabled||Object.keys(attributes).length>=12}
      onClick={()=>{
        let j=1;while(Object.prototype.hasOwnProperty.call(attributes,"属性"+j))j++;
        updateVariant(index,{attributes:{...attributes,["属性"+j]:""}});
      }}>+ 属性</button>
  </div>;
});
const MemoVariantSpecs=memo(function MemoVariantSpecs({attributes,categoryAttributes,index,duplicate,render}:{
  attributes:ListingVariant["attributes"];categoryAttributes:ListingVariant["category_attributes"];index:number;duplicate:boolean;
  render:(v:VariantSpecData,i:number,duplicate:boolean)=>ReactNode;
}){
  return render({attributes,category_attributes:categoryAttributes},index,duplicate);
});
const SkuPricingHint=memo(function SkuPricingHint({text,index,mode}:{text:string;index:number;mode:"auto"|"manual"}){
  return <Tooltip<HTMLButtonElement> text={text}>
    {binding=><button {...binding} type="button" aria-label={"变体 "+(index+1)+" 定价依据"}>{mode==="auto"?"自动":"手动"}</button>}
  </Tooltip>;
});
type VariantMainFieldsProps={
  store:ProductDraftStore;uid:SkuUid;index:number;disabled:boolean;purchasePlaceholder:string;
  imageExpanded:boolean;managedImages:boolean;onToggleImages:(index:number)=>void;
};
const MemoVariantMainFields=memo(function MemoVariantMainFields({store,uid,index,disabled,purchasePlaceholder,imageExpanded,managedImages,onToggleImages}:VariantMainFieldsProps){
  const subscribe=useCallback((listener:()=>void)=>store.subscribeSku(uid,listener),[store,uid]);
  const getSnapshot=useCallback(()=>store.getSku(uid),[store,uid]);
  const v=useSyncExternalStore(subscribe,getSnapshot);
  if(!v)return null;
  const updateVariant=(_index:number,patch:Partial<ListingVariant>)=>store.updateSku(uid,row=>({...row,...patch}));
  return <div className="listing-variant-card-fields listing-sku-values">
    <label className="listing-field"><span>SKU 编码</span><input disabled={disabled} aria-label={"变体 "+(index+1)+" SKU"} value={v.seller_sku}
      maxLength={120} onChange={e=>updateVariant(index,{seller_sku:e.target.value})} onCompositionEnd={e=>updateVariant(index,{seller_sku:e.currentTarget.value})} placeholder="未填写"/></label>
    <label className="listing-field"><span>采购成本（¥）</span><input disabled={disabled} aria-label={"变体 "+(index+1)+" 采购成本（¥）"} value={v.purchase_cost_cny??""}
      inputMode="decimal" maxLength={21} onChange={e=>updateVariant(index,{purchase_cost_cny:e.target.value})} placeholder={purchasePlaceholder}/></label>
    <div className="listing-field listing-sku-net">
      <label className="listing-field"><span>净回款（$）</span><input disabled={disabled} aria-label={"变体 "+(index+1)+" 净回款（$）"} value={v.target_net_proceeds_usd??""}
        inputMode="decimal" maxLength={21} onChange={e=>updateVariant(index,{target_net_proceeds_usd:e.target.value,pricing:{mode:"manual"}})} placeholder="保存后计算"/></label>
      <div className="listing-sku-pricing-actions"><SkuPricingHint index={index} mode={v.pricing?.mode ?? (v.target_net_proceeds_usd ? "manual" : "auto")} text={v.pricing?.basis?
        "服务器定价依据：（采购 ¥"+v.pricing.basis.purchase_cny+" + 包裹费 ¥"+v.pricing.basis.packing_fee_per_package_cny+"）×（1 + "+(v.pricing.basis.tier?.profit_rate_percent??"—")+"%）÷ 汇率 "+(v.pricing.basis.fx.rate??"—")+"；"+(v.pricing.basis.cost_source==="sku"?"SKU 独立成本":"继承商品成本")+"；最终美元保留4位。":
        "服务器保存时计算；（采购成本 + 单包裹费）×（1 + 利润率）÷ 汇率。"+pricingReason(v.pricing?.reason)}/><button type="button" disabled={disabled} onClick={()=>updateVariant(index,{target_net_proceeds_usd:"",pricing:{mode:"auto",restore_auto:true}})} title="恢复此 SKU 自动计算" aria-label={"变体 "+(index+1)+" 恢复自动计算"}><span>恢复此 SKU 自动计算</span></button></div>
      {v.pricing?.reason&&v.pricing.reason!=="ready"&&v.pricing.reason!=="manual"&&<small role="status">{pricingReason(v.pricing.reason)}</small>}
    </div>
    <label className="listing-field"><span>可售库存</span><input type="number" min={0} step={1} max={2147483647} disabled={disabled} aria-label={"变体 "+(index+1)+" 可售库存"}
      value={v.available_quantity??""} onChange={event=>updateVariant(index,{available_quantity:event.target.value===""?null:Number(event.target.value)})} placeholder="待填写"/></label>
    <div className="listing-field listing-sku-images"><span>图片</span>
      <button type="button" className="listing-variant-images-button" aria-expanded={managedImages?false:imageExpanded}
        aria-label={managedImages?"管理资产图片":"变体 "+(index+1)+" 选择图片（"+v.image_urls.length+" 张）"} disabled={disabled}
        onClick={()=>onToggleImages(index)}>
        {!managedImages&&<span className="listing-sku-image-strip">
          <span className="listing-sku-main-slot">{v.image_urls[0]?<img src={v.image_urls[0]} alt="主图" loading="lazy" referrerPolicy="no-referrer"/>:"主图"}</span>
          <span className="listing-sku-secondary-slots">{v.image_urls.slice(1,4).map((url,j)=><img key={j} src={url} alt={"副图 "+(j+1)} loading="lazy" referrerPolicy="no-referrer"/>)}{v.image_urls.length>4&&<span>+{v.image_urls.length-4}</span>}</span>
        </span>}<span className={!managedImages&&v.image_urls.length?"sku-image-caption":""}>{managedImages?"管理资产图片":imageExpanded?"收起图片":"选择图片"}{managedImages?"":" ("+v.image_urls.length+")"}</span>
      </button>
    </div>
  </div>;
});
type Props={store:ProductDraftStore;disabled?:boolean;aiProduct?:AICopyProduct;aiSaved?:Partial<ListingFields>;productBox?:boolean;productShortcuts?:ProductShortcuts;imageSetup?:ReactNode;renderManagedImages?:(active:boolean)=>ReactNode};
function ListingFieldsEditor({store,disabled=false,aiProduct,aiSaved,productBox=false,productShortcuts,imageSetup,renderManagedImages}:Props) {
  const ask = useConfirmation(store);
  const managedImages=Boolean(renderManagedImages);
  const feedback=useOperationFeedback();
  const imageFeedbackScope=useId();
  const titleSection = useRef<HTMLFieldSetElement>(null);
  const categorySection = useRef<HTMLFieldSetElement>(null);
  const pricingSection = useRef<HTMLFieldSetElement>(null);
  const packageSection = useRef<HTMLFieldSetElement>(null);
  const pointsSection = useRef<HTMLFieldSetElement>(null);
  const [activeTab,setActiveTab]=useState<"basic"|"images"|"variants">("basic");
  const value:ListingFields=useSyncExternalStore(store.subscribeBase,store.getBaseSnapshot).listing_fields;
  const skuIds=useSyncExternalStore(store.subscribeSkuIds,store.getSkuIds);
  const changeBase=(patch:Partial<Omit<ListingFields,"variants">>)=>store.updateBase(current=>{
    const listing_fields={...current.listing_fields,...patch};
    return {...current,title:preferredTitle(listing_fields.titles),listing_fields};
  });
  const set=<K extends Exclude<keyof ListingFields,"variants">>(key:K,val:ListingFields[K])=>changeBase({[key]:val});
  const [categoryRules,setCategoryRules]=useState<CBTCategoryRules|null>(null);
  const [suggestions,setSuggestions]=useState<CBTCategorySuggestion[]>([]);
  const [predicting,setPredicting]=useState(false);
  const [predictMessage,setPredictMessage]=useState("");
  const predictionRequest = useRef<AbortController|null>(null);
  const [copyMessage,setCopyMessage]=useState("");
  const [activeLanguage,setActiveLanguage]=useState<"en"|"es"|"pt">("en");
  const preference=useTitlePreference();
  const siteTitleMode=preference.mode;
  const platformAuto=siteTitleMode==="platform_auto";
  const [imageUid,setImageUid]=useState<SkuUid|null>(null);
  const variantImageIndex=imageUid===null?null:skuIds.indexOf(imageUid);
  const setVariantImageIndex=(index:number|null)=>setImageUid(index===null?null:skuIds[index]??null);
  const [variantImageUrlDraft,setVariantImageUrlDraft]=useState("");
  const [reuseMode,setReuseMode]=useState<"bulk"|"single"|null>(null);
  const [reuseSource,setReuseSource]=useState("");
  const [reuseIds,setReuseIds]=useState<readonly SkuUid[]|null>(null);
  const [reuseTargets,setReuseTargets]=useState<number[]>([]);
  const [reuseMessage,setReuseMessage]=useState("");
  useEffect(()=>()=>predictionRequest.current?.abort(),[]);
  const chosenTitle=preferredTitle(value.titles);
  const legacyPurchase = Boolean(value.purchase_price && value.purchase_currency !== "CNY");
  const setLocalizedTitle=(lang:"en"|"es"|"pt",title:string)=>{
    predictionRequest.current?.abort();
    setPredicting(false);
    setSuggestions([]);
    const current=store.getSnapshot().listing_fields;
    const titles={...current.titles,[lang]:title};
    // Invalidate the category selected for the old English title, keeping its attribute history.
    if(lang==="en" && title.normalize("NFC")!==current.titles.en.normalize("NFC") && current.category_id) {
      changeBase({titles,category_id:"",category_path:""});
      setPredictMessage("英文标题已修改，请重新选择或手动填写 CBT 类目。");
    } else {
      set("titles",titles);
      setPredictMessage("");
    }
  };
  const setLocalizedDescription=(lang:"en"|"es"|"pt", text:string, sourceDigest?:string)=>{
    const current=store.getSnapshot().listing_fields;
    const descriptions={en:"",es:"",pt:"",...current.descriptions,[lang]:text};
    if(lang!=="en") {
      changeBase({descriptions,description_translation:{
        ...current.description_translation,[`${lang}_source_digest`]:sourceDigest??"",
      }});
    } else {
      set("descriptions",descriptions);
    }
  };
  const copyListingText=async(text:string,label:string)=>{
    if(!text)return;
    try {
      if(!navigator.clipboard?.writeText)throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(text);
      setCopyMessage("已复制"+label);
    }catch{
      setCopyMessage("复制未完成，请手动选择文本");
    }
  };
  const predict=async()=>{
    const english=value.titles.en.trim();
    if(!english || english.split(/\s+/u).length<2)return;
    predictionRequest.current?.abort();
    const controller=new AbortController();
    predictionRequest.current=controller;
    setPredicting(true);setPredictMessage("");setSuggestions([]);
    try{
      const result=await getCBTCategorySuggestions(english,controller.signal);
      if(controller.signal.aborted)return;
      setSuggestions(result.items);
      setPredictMessage(result.items.length?"请核对分类并点击确认候选；不会自动选中。":"官方未返回候选，请手动填写 CBT 类目。");
    }catch(e){
      if(!controller.signal.aborted)
        setPredictMessage(e instanceof Error?e.message:"暂时无法获取官方 CBT 分类推荐，请手动填写。");
    }finally{
      if(predictionRequest.current===controller) {
        predictionRequest.current=null;
        setPredicting(false);
      }
    }
  };
  const images=value.images??EMPTY_GALLERY;
  const variants=useSyncExternalStore(store.subscribe,store.getSkuOverview);
  const [selected,setSelected]=useState<SkuUid[]>([]);
  useEffect(()=>setSelected([]),[skuIds]);
  const [batch,setBatch]=useState<{kind:VariantBatchKind;snapshot:ListingVariant[];targets:number[];raw:string;mode:VariantSkuMode}|null>(null);
  const batchCurrent=useSyncExternalStore(store.subscribe,()=>Boolean(batch&&batch.snapshot===store.getSnapshot().listing_fields.variants));
  const batchPlan=batch&&batchCurrent?planVariantBatch(batch.snapshot,batch.targets,batch.kind,batch.raw,batch.mode):null;
  const openBatch=(kind:VariantBatchKind)=>{
    const current=store.getSnapshot().listing_fields.variants??[];
    if(!disabled&&current.length)setBatch({kind,snapshot:current,targets:skuIds.flatMap((id,i)=>selected.includes(id)?[i]:[]),raw:kind==="stock"?"99":"",mode:"prefix"});
  };
  const closeBatch=useCallback(()=>setBatch(null),[]);
  useEffect(()=>{if(activeTab!=="variants"||disabled)setBatch(null);},[activeTab,disabled]);
  const activeRules=categoryRules?.category_id===value.category_id?categoryRules:null;
  const modelRule=activeRules?.attributes.find(rule=>rule?.id==="MODEL");
  const officialModel=modelUsesOfficialEntry(activeRules,variants.length>0);
  const packaging=packagePresentation(value);
  const packageRequired=(id:string)=>{
    const rule=activeRules?.attributes.find(item=>item.id===id);
    return Boolean(rule&&requiredAttribute(rule,activeRules?.technical_requirements));
  };
  const modelRequired=Boolean(activeRules&&(activeRules.technical_requirements?.includes("MODEL")||
    (modelRule&&requiredAttribute(modelRule,activeRules.technical_requirements))));
  const modelHint=!activeRules?"选择类目后核实":
    officialModel&&modelRequired?"官方 MODEL 必填，请在官方属性或变体规格填写":
    !officialModel&&(modelRule||modelRequired)?"官方 MODEL 暂无可编辑入口；基础型号仅供参考，刊登前核实":
    !activeRules.technical_specs_verified?"官方要求待核实":
    "当前已读取规则未标记 MODEL 必填";
  const childRules=useMemo(()=>(activeRules?.attributes??[]).filter(r=>r?.hierarchy==="CHILD_PK"&&!isPackageAttribute(r.id)&&/^[A-Z][A-Z0-9_]{0,79}$/.test(r.id)),[activeRules]);
  const childRuleChoices=useMemo(()=>new Map(childRules.map(rule=>[rule,choicesFor(rule)])),[childRules]);
  const childRuleUnits=useMemo(()=>new Map(childRules.map(rule=>[rule,unitsFor(rule)])),[childRules]);
  // These are display-only hints; never change the platform option's value or ID.
  const translations=useMemo(()=>({...VARIANT_GLOSSARY,...activeRules?.translations_zh}),[activeRules]);
  const [specSearch,setSpecSearch]=useState<Record<string,string>>({});
  useEffect(()=>setSpecSearch({}),[value.category_id]);
  const bilingual=useCallback((name:string)=>Object.hasOwn(translations,name)&&translations[name]!==name?name+"（"+translations[name]+"）":name,[translations]);
  const supported=variantRuleEditable;
  const hasChoices=useCallback((rule:CBTAttributeRule)=>supported(rule)&&rule.value_type!=="number_unit"&&(childRuleChoices.get(rule)?.length??0)>0,[supported,childRuleChoices]);
  const languages=[
    {key:"en" as const,label:"英语 EN",full:"英文标题（源标题 / CBT 分类推荐）",target:"建议 45–55 字符"},
    {key:"es" as const,label:"西语 MX",full:"墨西哥西语标题",target:"不超过 60 字符"},
    {key:"pt" as const,label:"葡语 BR",full:"巴西葡语标题",target:"不超过 60 字符"},
  ];
  const selectedLanguage=languages.find(item=>item.key===activeLanguage)!;
  const field=(label:string,key:Exclude<keyof ListingFields,"variants">,placeholder="",maxLength=120)=>
    <label className="listing-field">{label}
      <input aria-required={label.includes("· 必填")} value={String(value[key]??"")} onChange={e=>set(key,e.target.value)}
        placeholder={placeholder} maxLength={maxLength} disabled={disabled} />
    </label>;
  const updateVariant=useCallback((index:number,patch:Partial<ListingVariant>)=>{
    const uid=skuIds[index];
    if(uid)store.updateSku(uid,row=>({...row,...patch}));
  },[store,skuIds]);
  const toggleVariantImages=useCallback((index:number)=>{
    if(managedImages){setActiveTab("images");return;}
    const uid=skuIds[index];
    setImageUid(current=>current===uid?null:uid??null);
    setVariantImageUrlDraft("");
    setReuseMode(null);
    setReuseMessage("");
    closeBatch();
  },[closeBatch,skuIds,managedImages]);
  const removeVariant=useCallback(async (index:number)=>{
    const uid=skuIds[index];
    if(!uid||!await ask("确认删除第 "+(index+1)+" 个 SKU 及其草稿数据？", "删除 SKU", true)||!store.removeSku(uid))return;
    setImageUid(null);setReuseMode(null);setReuseMessage("");closeBatch();
  },[store,skuIds,closeBatch,ask]);
  const categoryId=value.category_id;
  const childRuleIds=useMemo(()=>new Set(childRules.map(rule=>rule.id)),[childRules]);
  const firstChildRuleById=useMemo(()=>{
    const map=new Map<string,CBTAttributeRule>();
    for(const rule of childRules)if(!map.has(rule.id))map.set(rule.id,rule);
    return map;
  },[childRules]);
  const variantLabels=useMemo(()=>variants.map((v,i)=>{
    // Prefer confirmed specs from the current category, never another category's history.
    const specs=(v.category_attributes??[]).filter(a=>a.category_id===categoryId&&a.value.trim()&&
      (!activeRules||childRuleIds.has(a.id)));
    let ordered=specs;
    if(activeRules){
      const byId=new Map<string,typeof specs>();
      for(const spec of specs){
        const bucket=byId.get(spec.id)??[];
        bucket.push(spec);byId.set(spec.id,bucket);
      }
      ordered=childRules.flatMap(rule=>byId.get(rule.id)??[]);
    }
    const official=ordered.map(a=>{
      const rule=firstChildRuleById.get(a.id);
      const unit=rule&&a.unit_id?unitsFor(rule).find(u=>u.id===a.unit_id)?.name:undefined;
      return bilingual(a.value.trim())+(a.unit_id?" "+bilingual(unit||a.unit_id):"");
    }).join(" / ");
    const raw=Object.values(v.attributes??{}).filter(s=>typeof s==="string").map(s=>s.trim()).filter(Boolean).map(bilingual).join(" / ");
    const spec=official||raw;
    return "变体 "+(i+1)+" · "+([spec,(v.seller_sku??"").trim()].filter(Boolean).join(" · ")||"未命名");
  }),[variants,categoryId,activeRules,childRules,childRuleIds,firstChildRuleById,bilingual]);
  const beginReuse=useCallback((mode:"bulk"|"single",target?:number)=>{
    if(managedImages)return;
    const current=store.getSnapshot().listing_fields.variants??[];
    const unselected=mode==="bulk"?current.findIndex((v,i)=>!selected.includes(skuIds[i])&&v.image_urls.length>1):-1;
    const index=unselected>=0?unselected:current.findIndex((v,i)=>i!==target&&v.image_urls.length>1);
    setReuseIds(store.getSkuIds());setReuseMode(mode);setReuseSource(index<0?"":String(index));
    setReuseTargets(mode==="single"&&target!==undefined?[target]:current.map((_,i)=>i).filter(i=>i!==index&&(!selected.length||selected.includes(skuIds[i]))));
    setReuseMessage("");
  },[store,managedImages,selected,skuIds]);
  const applyReuse=async ()=>{
    if(managedImages||disabled||reuseSource==="")return;
    if(reuseIds!==store.getSkuIds()){setReuseMessage("SKU 已变化，请重新选择。");return;}
    const sourceIndex=Number(reuseSource);
    const currentVariants=store.getSnapshot().listing_fields.variants??[];
    const source=currentVariants[sourceIndex];
    if(!source)return;
    const plans=new Map(reuseTargets.filter(i=>i!==sourceIndex&&currentVariants[i]).map(i=>[i,planSecondaryImageReuse(source.image_urls,currentVariants[i].image_urls)] as const));
    const changed=[...plans].filter(([,p])=>p.changed);
    if(changed.some(([i])=>currentVariants[i].image_urls.length>1)&&!await ask("将覆盖 "+changed.filter(([i])=>currentVariants[i].image_urls.length>1).length+" 个变体已有副图，保留主图。是否继续？", "覆盖副图", true))return;
    if(changed.length&&!store.applySkuPlan(currentVariants,currentVariants.map((v,i)=>plans.get(i)?.changed?{...v,image_urls:plans.get(i)!.urls}:v))){setReuseMessage("SKU 已变化，请重新选择。");return;}
    if (reuseMode === "bulk" && plans.size) {
      const batch = feedback.batch({ scope: imageFeedbackScope, key: "reuse-secondary-images" }, "批量复用副图", plans.size);
      for (const [index, plan] of plans) {
        batch.record(String(index), plan.changed ? "success" : "skipped");
      }
      batch.finish("副图复用结果");
    }
    const skipped=[...plans].filter(([,p])=>p.error).map(([i,p])=>variantLabels[i]+"："+p.error);
    // Bulk counts are shown once in Ding. Keep specific corrective details
    // inline, and retain the single-variant flow's existing result.
    setReuseMessage(reuseMode==="bulk" ? skipped.join("；") :
      "已更新 "+changed.length+" 个变体；未变更 "+(plans.size-changed.length)+" 个。"+(skipped.length?" "+skipped.join("；"):""));
  };
  const reusePanel=!managedImages&&reuseMode&&<div className="listing-variant-image-picker" aria-label="复用副图">
    <strong>{reuseMode==="bulk"?"批量复用副图":"复用副图"}</strong>
    <label>来源变体
      <select disabled={disabled} value={reuseSource} onChange={e=>{
        setReuseSource(e.target.value);
        if(reuseMode==="bulk")setReuseTargets(reuseTargets.filter(i=>String(i)!==e.target.value));
        setReuseMessage("");
      }}>
        <option value="">请选择</option>
        {variants.map((v,i)=>(reuseMode!=="single"||!reuseTargets.includes(i))&&<option key={i} value={i} disabled={v.image_urls.length<2}>{variantLabels[i]}（{Math.max(0,v.image_urls.length-1)} 张副图）</option>)}
      </select>
    </label>
    {reuseMode==="bulk"&&<>
      <button type="button" disabled={disabled} onClick={()=>setReuseTargets(variants.map((_,i)=>i).filter(i=>String(i)!==reuseSource))}>全选其他变体</button>
      <button type="button" disabled={disabled} onClick={()=>setReuseTargets([])}>清空选择</button>
      {variants.map((v,i)=>String(i)!==reuseSource&&<label key={i}>
        <input type="checkbox" disabled={disabled} checked={reuseTargets.includes(i)} onChange={e=>setReuseTargets(old=>e.target.checked?[...old,i]:old.filter(x=>x!==i))}/>
        {variantLabels[i]}{v.image_urls.length?"":"（尚无主图，将跳过）"}
      </label>)}
    </>}
    <small>仅复用来源第 2 张起的副图，目标主图不变。</small>
    <button type="button" disabled={disabled||reuseIds!==skuIds||reuseSource===""||!reuseTargets.some(i=>String(i)!==reuseSource)} onClick={applyReuse}>应用复用副图</button>
    <button type="button" onClick={()=>{setReuseMode(null);setReuseMessage("");}}>关闭</button>
    {reuseMessage&&<p role="status">{reuseMessage}</p>}
  </div>;
  const setOfficialSpec=useCallback((index:number,rule:CBTAttributeRule,entered:string,valueId?:string,unitId?:string)=>{
    const current=store.getSnapshot().listing_fields;
    const uid=skuIds[index];
    const variant=uid?store.getSku(uid):undefined;
    if(!variant)return;
    const history=(variant.category_attributes??[]).filter(a=>a.category_id!==current.category_id||a.id!==rule.id);
    if(entered||unitId)history.push({category_id:current.category_id,id:rule.id,value:entered,value_id:valueId,unit_id:unitId});
    updateVariant(index,{category_attributes:history});
  },[store,skuIds,updateVariant]);
  const normalize=useCallback((s:string)=>s.trim().normalize("NFC").toLowerCase(),[]);
  const exactMatch=useCallback((rule:CBTAttributeRule,variant:VariantSpecData)=>{
    const names=[rule.id,rule.name,translations[rule.name]].filter(Boolean).map(normalize);
    const raw=Object.entries(variant.attributes).filter(([name])=>names.includes(normalize(name)));
    if(raw.length!==1)return undefined;
    const matches=(childRuleChoices.get(rule)??[]).filter(v=>[v.name,translations[v.name]].filter(Boolean).map(normalize).includes(normalize(raw[0][1])));
    return matches.length===1?matches[0]:undefined;
  },[translations,normalize,childRuleChoices]);
  const currentSpec=useCallback((variant:VariantSpecData,rule:CBTAttributeRule)=>
    variant.category_attributes?.find(a=>a.category_id===categoryId&&a.id===rule.id),[categoryId]);
  const mandatory=useCallback((rule:CBTAttributeRule)=>requiredAttribute(rule,activeRules?.technical_requirements),[activeRules]);
  const familyRuleMask=useMemo(()=>childRules.map(rule=>supported(rule)&&
    (mandatory(rule)||variants.some(v=>currentSpec(v,rule)?.value.trim()))?"1":"0").join(""),
    [childRules,variants,mandatory,currentSpec]);
  const familyChildRules=useMemo(()=>childRules.filter((_,i)=>familyRuleMask[i]==="1"),[childRules,familyRuleMask]);
  const specIssue=useCallback((field:ReturnType<typeof currentSpec>,rule:CBTAttributeRule)=>{
    if(!supported(rule))return "特殊规格，刊登前人工核实";
    if(!field?.value.trim())return mandatory(rule)||field?.unit_id?"待填写规格值":
      familyChildRules.includes(rule)?"请核对家族规格项是否一致":"";
    if(Array.from(field.value).length>Math.min(rule.value_max_length||500,500))return "超过官方长度上限";
    if((enumOnly(rule)||field.value_id)&&!(childRuleChoices.get(rule)??[]).some(o=>String(o.id)===field.value_id&&o.name===field.value))return "待核实官方选项";
    if(!field.value_id&&/\p{Script=Han}/u.test(field.value))return "请填写英文规格";
    if((rule.value_type==="number"||rule.value_type==="number_unit")&&!/^-?\d+(?:\.\d+)?$/.test(field.value))return "请输入数字";
    if(rule.value_type==="number_unit"&&!unitsFor(rule).some(u=>u.id===field.unit_id))return "请选择官方单位";
    if(rule.value_type!=="number_unit"&&field.unit_id)return "当前字段不接受单位";
    return "";
  },[supported,mandatory,familyChildRules,childRuleChoices]);
  const specKey=useCallback((r:CBTAttributeRule,f:CategoryAttributeValue)=>{
    let canonical=normalize(f.value);
    if(r.value_type==="number"||r.value_type==="number_unit") {
      canonical=canonical.replace(/^(-?)0+(?=\d)/,"$1").replace(/(\.\d*?)0+$/,"$1").replace(/\.$/,"");
      if(canonical==="-0")canonical="0";
    }
    const matches=(childRuleChoices.get(r)??[]).filter(o=>normalize(o.name)===canonical);
    const id=r.value_type==="number_unit"?"":f.value_id||(matches.length===1?String(matches[0].id):"");
    return JSON.stringify([r.id,id?"id:"+id:"value:"+canonical,f.unit_id??""]);
  },[normalize,childRuleChoices]);
  const completeKeys=useMemo(()=>variants.map(v=>familyChildRules.length&&familyChildRules.every(r=>!specIssue(currentSpec(v,r),r))?
    JSON.stringify(familyChildRules.map(r=>specKey(r,currentSpec(v,r)!))):""),[variants,familyChildRules,specIssue,currentSpec,specKey]);
  const [axisOrder,setAxisOrder]=useState<string[]>([]);
  const [pendingSpecs,setPendingSpecs]=useState<CategoryAttributeValue[]>([]);
  const [option,setOption]=useState<CategoryAttributeValue|null>(null);
  const [collapsedColor,setCollapsedColor]=useState<CategoryAttributeValue|null>(null);
  useEffect(()=>{setAxisOrder([]);setPendingSpecs([]);setOption(null);setCollapsedColor(null);},[categoryId,store]);
  const optionRule=option&&firstChildRuleById.get(option.id);
  const colorOpen=!!optionRule&&(optionRule.value_type==="string"||optionRule.value_type==="list")&&
    (/^colou?r$/i.test(optionRule.id)||/^colou?r$/i.test(optionRule.name?.trim()??""));
  const colorEditor=useRef<HTMLDivElement>(null);
  useEffect(()=>{
    if(!colorOpen)return;
    const dismiss=(event:MouseEvent)=>{
      if(event.target instanceof Element && event.target.closest("dialog")?.querySelector(".una-confirm-actions"))return;
      if(colorEditor.current&&!event.composedPath().includes(colorEditor.current)){
        setCollapsedColor(option?.value?option:null);
        setOption(null);
      }
    };
    document.addEventListener("click",dismiss,true);
    return ()=>document.removeEventListener("click",dismiss,true);
  },[colorOpen,option]);
  const axes=useMemo(()=>{
    const ids=new Set([...axisOrder,...familyChildRules.map(r=>r.id)]);
    for(const field of pendingSpecs)if(field.category_id===categoryId)ids.add(field.id);
    return [...ids].map(id=>firstChildRuleById.get(id)).filter((r):r is CBTAttributeRule=>!!r&&supported(r));
  },[axisOrder,familyChildRules,firstChildRuleById,supported,pendingSpecs,categoryId]);
  const matrix=useMemo(()=>{
    const columns=axes.map(rule=>{
      const values=new Map<string,CategoryAttributeValue>();
      for(const v of variants){
        const f=currentSpec(v,rule);
        if(f?.value.trim())values.set(specKey(rule,f),f);
      }
      for(const f of pendingSpecs)if(f.id===rule.id&&f.category_id===categoryId)values.set(specKey(rule,f),f);
      return {rule,values};
    });
    const retained=variants.map((v,index)=>({index,fields:v.category_attributes}));
    const added:ListingVariant[]=[];
    const filled=new Set<string>();
    const result=(error="")=>({columns,retained,added,error,filled:[...filled]});
    if(!columns.length)return result();
    if(columns.length>12)return result("最多支持 12 个规格属性");
    if(columns.some(c=>!c.values.size))return result("请为每个规格添加选项");
    if(columns.reduce((n,c)=>n*c.values.size,1)>100)return result("组合超过 100 个 SKU，请减少选项");
    if(columns.some(c=>[...c.values.values()].some(f=>specIssue(f,c.rule))))return result("请先在列表核对已有规格");
    const used=new Set<string>();
    for(const row of retained){
      const keys:string[]=[];
      for(const {rule,values} of columns){
        let field=currentSpec(variants[row.index],rule);
        if(!field){
          if(values.size!==1)return result("已有 SKU 缺少 "+bilingual(rule.name)+"，请在列表逐行指定或先添加唯一选项");
          field=[...values.values()][0];
          row.fields=[...row.fields??[],field];
          filled.add(bilingual(rule.name)+" = "+field.value+(field.unit_id??""));
        }
        if(specIssue(field,rule)||(row.fields?.length??0)>12)return result("请先核对第 "+(row.index+1)+" 行规格和历史属性");
        keys.push(specKey(rule,field));
      }
      const key=JSON.stringify(keys);
      if(used.has(key))return result("已有 SKU 的规格组合重复，请先逐行核对");
      used.add(key);
    }
    let combinations:CategoryAttributeValue[][]=[[]];
    for(const {values} of columns)combinations=combinations.flatMap(row=>[...values.values()].map(f=>[...row,f]));
    for(const fields of combinations){
      if(!used.has(JSON.stringify(fields.map((f,i)=>specKey(columns[i].rule,f)))))added.push(newVariant(fields));
    }
    return result();
  },[axes,variants,pendingSpecs,currentSpec,categoryId,specKey,specIssue,bilingual]);
  const [matrixError,setMatrixError]=useState("");
  const applyMatrix=(retained:typeof matrix.retained,added:ListingVariant[])=>{
    if(disabled||store.getBaseSnapshot().listing_fields.category_id!==categoryId||!store.applySkuMatrix(variants,retained,added)){
      setMatrixError("草稿已变化，请重新核对规格。");return false;
    }
    setMatrixError("");
    setPendingSpecs([]);setImageUid(null);setReuseMode(null);setReuseMessage("");closeBatch();return true;
  };
  const removeSpec=async (rule:CBTAttributeRule,key?:string)=>{
    const matches=(f:CategoryAttributeValue)=>f.category_id===categoryId&&f.id===rule.id&&(!key||specKey(rule,f)===key);
    const affected=variants.flatMap((v,i)=>v.category_attributes?.some(matches)?[i]:[]);
    if(affected.length){
      const prompt=key?"将删除以下 "+affected.length+" 个 SKU 及其草稿数据：\n"+affected.map(i=>variantLabels[i]).join("\n"):
        "将从 "+affected.length+" 个 SKU 移除 "+bilingual(rule.name)+"，保留各行及其他数据。";
      if(!await ask(prompt+"\n确认继续？", "移除规格", true))return;
      if(!applyMatrix(variants.flatMap((v,index)=>key&&affected.includes(index)?[]:[{index,fields:key?v.category_attributes:v.category_attributes?.filter(f=>!matches(f))}]),[]))return;
    }
    setPendingSpecs(pendingSpecs.filter(f=>!matches(f)));
    if(key&&colorOpen&&option?.id===rule.id&&!mandatory(rule))setAxisOrder(axes.map(r=>r.id));
    if(!key){
      setAxisOrder(axes.map(r=>r.id).filter(id=>id!==rule.id));
      setOption(null);
      setCollapsedColor(old=>old?.id===rule.id?null:old);
    }
  };
  const completeCounts=useMemo(()=>{
    const counts=new Map<string,number>();
    for(const key of completeKeys)if(typeof key==="string"&&key)counts.set(key,(counts.get(key)??0)+1);
    return counts;
  },[completeKeys]);
  const combinationRows=useMemo(()=>buildVariantCombinationPreview(variants.map((variant,index)=>{
    const key=typeof completeKeys[index]==="string"?completeKeys[index]:"";
    const combination=familyChildRules.map(rule=>{
      const field=currentSpec(variant,rule);
      if(!field?.value.trim())return "";
      const unit=rule.value_type==="number_unit"&&field.unit_id
        ?unitsFor(rule).find(option=>option.id===field.unit_id)?.name:undefined;
      return bilingual(field.value.trim())+(unit?" "+bilingual(unit):"");
    }).filter(Boolean).join(" / ");
    return {sku:variant.seller_sku.trim()||"SKU "+(index+1),combination:combination||"待补全",key,complete:Boolean(key)};
  })),[variants,completeKeys,familyChildRules,currentSpec,bilingual]);
  const renderVariantSpecs=useCallback((v:VariantSpecData,i:number,duplicate:boolean):ReactNode=>(
    <div className="listing-variant-card-specs">
      {childRules.map(rule=>{
        const field=currentSpec(v,rule);
        const issue=specIssue(field,rule);
        const choices=childRuleChoices.get(rule)??[];
        const candidate=hasChoices(rule)&&!field?.value?exactMatch(rule,v):undefined;
        const label="变体 "+(i+1)+" "+(rule.name||rule.id);
        return <MemoVariantSpecField key={rule.id} rule={rule} field={field} issue={issue} choices={choices}
          units={childRuleUnits.get(rule)??[]} candidate={candidate} label={label} index={i} disabled={disabled}
          required={mandatory(rule)} supported={supported(rule)} hasChoices={hasChoices(rule)} enumOnly={enumOnly(rule)}
          search={specSearch[rule.id]??""} bilingual={bilingual} normalize={normalize} onSetOfficialSpec={setOfficialSpec}/>;
      })}
      <MemoVariantRawSpecs attributes={v.attributes} categoryAttributes={v.category_attributes} index={i}
        duplicate={duplicate} categoryId={categoryId} childRuleIds={childRuleIds} disabled={disabled} updateVariant={updateVariant}/>
    </div>
  ),[childRules,childRuleChoices,childRuleUnits,currentSpec,specIssue,hasChoices,exactMatch,bilingual,mandatory,supported,normalize,specSearch,setOfficialSpec,categoryId,childRuleIds,disabled,updateVariant]);
  // These controls have separate identities across modes and languages so an
  // already focused Spanish/Portuguese textarea cannot become the English input.
  const renderTitle=(lang:"en"|"es"|"pt",label:string)=>{
    const language=languages.find(item=>item.key===lang)!;
    const count=listingTextCount(value.titles[lang]);
    return <>
      <label className="listing-field listing-active-title">
        <span>{label}</span>
        <textarea data-motion-entry="content" key={siteTitleMode+":"+lang} rows={3} disabled={disabled}
          value={value.titles[lang]}
          onChange={e=>setLocalizedTitle(lang,e.target.value)}
          placeholder="填写商品标题"/>
      </label>
      <div className="localized-title-actions">
        <small className={"localized-title-count "+(count>localizedTitleLimit?"title-over-limit":"")}>
          {count} 字符（含空格及符号） · {language.target}
          {lang==="en"&&count>localizedTitleLimit?" · 已超过 60 字符":""}
        </small>
        <button type="button" disabled={!value.titles[lang]} onClick={()=>void copyListingText(value.titles[lang],"标题")}>
          复制{lang==="en"?"英文":lang==="es"?"西语":"葡语"}标题
        </button>
      </div>
    </>;
  };
  const languageTabs=<div className="listing-language-tabs" role="group"
    aria-label="标题与详情语言">
    {languages.map(item=><button key={item.key} type="button"
      aria-pressed={activeLanguage===item.key} onClick={()=>setActiveLanguage(item.key)}>
      {item.label} <small>{listingTextCount(value.titles[item.key])}</small>
    </button>)}
  </div>;
  const renderDescription=(lang:"en"|"es"|"pt")=><>
    <label className="listing-field">{languages.find(item=>item.key===lang)!.label}商品描述
      <textarea data-motion-entry="content" key={siteTitleMode+":description:"+lang} rows={5} disabled={disabled} value={value.descriptions?.[lang]??""}
        onChange={e=>setLocalizedDescription(lang,e.target.value)} placeholder="填写纯文本商品描述"/>
    </label>
    <div className="localized-title-actions">
      <small>{listingTextCount(value.descriptions?.[lang]??"")} / 20000 字符</small>
      <button type="button" disabled={!value.descriptions?.[lang]}
        onClick={()=>void copyListingText(value.descriptions?.[lang]??"","详情")}>复制详情</button>
    </div>
  </>;
  // Batch preview/selection does not touch the draft or row controls.
  const [expanded,setExpanded]=useState<SkuUid[]>([]);
  const selectingBatch=!!batch;
  const variantCards=useMemo(()=>(
    <div className="listing-variant-list">
        {variants.map((v,i)=><article id={"listing-variant-"+i} className="listing-variant-card" key={skuIds[i]} aria-label={"变体 "+(i+1)}>
          <div className="listing-variant-card-heading">
            <input type="checkbox" disabled={disabled||selectingBatch} aria-label={"选择变体 "+(i+1)} checked={selected.includes(skuIds[i])}
              onChange={e=>setSelected(e.target.checked?[...selected,skuIds[i]]:selected.filter(id=>id!==skuIds[i]))}/>
            <button type="button" className="sku-combination" aria-expanded={expanded.includes(skuIds[i])} title={variantLabels[i]+" · 点击编辑规格，移除请使用上方规格选项"}
              onClick={()=>setExpanded(old=>old.includes(skuIds[i])?old.filter(id=>id!==skuIds[i]):[...old,skuIds[i]])}>
              {axes.map(r=>{const f=currentSpec(v,r);return f?.value.trim()?f.value+(childRuleUnits.get(r)?.find(u=>u.id===f.unit_id)?.name??f.unit_id??""):"";}).filter(Boolean).join("_")||Object.values(v.attributes).filter(Boolean).join("_")||"设置规格 "+(i+1)}
              {combinationRows[i]?.status==="duplicate"?" · 重复":axes.length&&!completeKeys[i]?" · 待补全":""} {expanded.includes(skuIds[i])?"⌃":"⌄"}
            </button>
          </div>
          <MemoVariantMainFields store={store} uid={skuIds[i]} index={i} disabled={disabled}
            purchasePlaceholder={legacyPurchase?"核实商品人民币成本":value.purchase_price?"继承 ¥"+value.purchase_price:"继承商品成本"}
            imageExpanded={!managedImages&&variantImageIndex===i} managedImages={managedImages}
            onToggleImages={toggleVariantImages}/>
          {!managedImages&&variantImageIndex===i&&<section className="listing-variant-image-picker" aria-label={"变体 "+(i+1)+" 图片选择"}>
        <div className="listing-variant-image-picker-head">
          <strong>{variantLabels[i]} · 选择图片</strong>
          <button type="button" disabled={disabled||!v.image_urls.length||!variants.some((other,j)=>j!==i&&other.image_urls.length>1)}
            onClick={()=>beginReuse("single",i)}>复用副图</button>
          <button type="button" onClick={()=>{setVariantImageIndex(null);setReuseMode(null);setReuseMessage("");}}>完成</button>
        </div>
        {reuseMode==="single"&&reusePanel}
        <div className="listing-variant-url-row">
          <label>变体主图
            <select disabled={disabled||v.image_urls.length===0}
              value={v.image_urls[0]??""}
              onChange={e=>updateVariant(i,{image_urls:[e.target.value,...v.image_urls.filter(url=>url!==e.target.value)]})}>
              {!v.image_urls.length&&<option value="">请先选择图片</option>}
              {v.image_urls.map((url,i)=><option key={url} value={url}>已选图片 {i+1}{i===0?"（主图）":""}</option>)}
            </select>
          </label>
          {v.image_urls[0]&&<img width={64} height={64} style={{objectFit:"contain"}} src={v.image_urls[0]} alt="当前变体主图" referrerPolicy="no-referrer"/>}
        </div>
        <div className="listing-variant-image-options">
          {Array.from(new Set([...v.image_urls,...images.map(im=>im.url),...variants.flatMap(other=>other.image_urls)]))
            .filter(url=>url.trim()!=="").map(url=><label key={url}>
              <input type="checkbox" disabled={disabled||(v.image_urls.length>=30&&
                !v.image_urls.includes(url))} checked={v.image_urls.includes(url)}
                onChange={e=>updateVariant(i,{
                  image_urls:toggleVariantImage(v.image_urls,url,e.target.checked)
                })}/>
              <img src={url} alt="可选变体图片" loading="lazy" referrerPolicy="no-referrer"/>
              <small>{v.image_urls[0]===url?"主图":v.image_urls.includes(url)?"副图":"未选"}</small>
            </label>)}
        </div>
        <div className="listing-variant-url-row">
          <input disabled={disabled} aria-label="追加变体图片 URL" placeholder="https://..." value={variantImageUrlDraft}
            onChange={e=>setVariantImageUrlDraft(e.target.value)}/>
          <button type="button" disabled={disabled||v.image_urls.length>=30||
            variantImageUrlDraft.trim().length>2000||!/^https:\/\/\S+$/i.test(variantImageUrlDraft.trim())}
            onClick={()=>{
              updateVariant(i,{image_urls:toggleVariantImage(
                v.image_urls,variantImageUrlDraft.trim(),true)});
              setVariantImageUrlDraft("");
            }}>添加链接</button>
        </div>
      </section>}
          <div className="sku-details" hidden={!expanded.includes(skuIds[i])}>
          <MemoVariantSpecs attributes={v.attributes} categoryAttributes={v.category_attributes} index={i}
            duplicate={typeof completeKeys[i]==="string"&&(completeCounts.get(completeKeys[i] as string)??0)>1} render={renderVariantSpecs}/>
          </div>
        </article>)}
      </div>
  ),[expanded,selected,selectingBatch,axes,currentSpec,childRuleUnits,combinationRows,store,skuIds,variants,images,legacyPurchase,value.purchase_price,disabled,managedImages,variantImageIndex,variantImageUrlDraft,reuseMode,reusePanel,renderVariantSpecs,variantLabels,completeKeys,completeCounts,updateVariant,toggleVariantImages,beginReuse]);
  return <section className="listing-fields">
    <div className="listing-editor-navigation">
    <div className="listing-editor-tabs" role="tablist" aria-label="商品编辑分区">
      <button type="button" role="tab" aria-selected={activeTab === "basic"} aria-controls="listing-basic-panel"
        data-product-shortcut={productShortcuts?"basic":undefined} data-shortcut-hint={productShortcuts?.basic}
        aria-keyshortcuts={productShortcuts?.basic} onClick={() => setActiveTab("basic")}>基础与类目属性</button>
      <button type="button" role="tab" aria-selected={activeTab === "images"} aria-controls="listing-images-panel"
        data-product-shortcut={productShortcuts?"images":undefined} data-shortcut-hint={productShortcuts?.images}
        aria-keyshortcuts={productShortcuts?.images} onClick={() => setActiveTab("images")}>图片管理</button>
      <button type="button" role="tab" aria-selected={activeTab === "variants"} aria-controls="listing-variants-panel"
        data-product-shortcut={productShortcuts?"variants":undefined} data-shortcut-hint={productShortcuts?.variants}
        aria-keyshortcuts={productShortcuts?.variants} onClick={() => setActiveTab("variants")}>SKU 变体</button>
    </div>
    {!productBox&&activeTab === "basic" && <nav aria-label="定位商品字段" className="listing-jumps">
      {([["文案", titleSection], ["类目", categorySection], ["定价", pricingSection],
        ["包装", packageSection], ["卖点", pointsSection]] as const).map(([label, section]) =>
        <Button key={label} variant="ghost" size="compact" onClick={event => {
          const target = section.current!;
          const bar = event.currentTarget.closest(".listing-editor-navigation")!;
          target.style.scrollMarginTop = (bar.clientHeight + 8) + "px";
          target.scrollIntoView({block:"start"});
          target.focus({preventScroll:true});
        }}>{label}</Button>)}
    </nav>}
    </div>
    <div id="listing-basic-panel" className="listing-editor-tab-panel" role="tabpanel" hidden={activeTab !== "basic"}>
    {preference.phase!=="ready"&&<p className="listing-fields-note" role="status">
      {preference.phase==="loading"?"正在读取云端标题偏好，暂按当前编辑样式显示。":preference.phase==="saving"?"正在确认云端标题偏好，暂按当前编辑样式显示。":"云端标题偏好未核实，暂按当前编辑样式显示；可在刊登与标题偏好设置中重新读取。"}
    </p>}
    {platformAuto ? <>
      <fieldset key="platform-auto-title" ref={titleSection} tabIndex={-1} className="listing-editor-panel">
        <legend>UP 英文主标题</legend>
        <p className="listing-fields-note">平台自动生成模式：仅编辑英文标题和详情。已保存的西语、葡语标题与详情会原样保留。</p>
        <div className="listing-copy-pair"><div>{renderTitle("en","英文主标题（UP Family Name 参考）")}</div></div>
        {!value.titles.en.trim()&&<p className="listing-fields-note">尚未填写英文主标题。未来使用 UP 自动生成模式刊登前须填写英文标题；现有工作稿仍可按原规则保存。</p>}
      </fieldset>
      <fieldset key="platform-auto-description" className="listing-editor-panel">
        <legend>英文商品详情</legend>
        <div className="listing-copy-pair"><div>{renderDescription("en")}</div></div>
      </fieldset>
    </> : <fieldset key="localized-title-description" ref={titleSection} tabIndex={-1} className="listing-editor-panel">
      <legend>多语言标题与描述</legend>
      <p className="listing-fields-note">站点标题能否提交取决于 CBT 账号与官方接口。</p>
      {languageTabs}
      <div className="listing-copy-pair">
        <div>{renderTitle(activeLanguage,selectedLanguage.full)}</div>
        <div>{renderDescription(activeLanguage)}</div>
      </div>
    </fieldset>}
    {copyMessage&&<p className="listing-fields-note" role="status">{copyMessage}</p>}
    {!chosenTitle&&<p className="listing-validation">至少需要一个语言标题，才能保存。</p>}
    {aiProduct&&<AICopyPanel product={aiProduct} value={value} saved={aiSaved} disabled={disabled} englishOnly={platformAuto} translateShortcut={productShortcuts?.translate} onAdoptPoints={async points=>{
      if(value.bullet_points.some(text=>text.trim()) &&
        JSON.stringify(value.bullet_points)!==JSON.stringify(points) &&
        !await ask("采纳 AI 卖点会替换当前全部商品卖点，是否继续？", "替换卖点"))return;
      set("bullet_points",points);
    }} onAdopt={async (field,lang,text,sourceDigest)=>{
      if(platformAuto&&lang!=="en")return;
      if(field==="descriptions"){
        setLocalizedDescription(lang,text,sourceDigest);
        return;
      }
      if(lang==="en"&&value.category_id&&text!==value.titles.en.normalize("NFC")&&!await ask(
        "采纳新的英文标题会清空当前 CBT 类目及路径，但已填写属性会保留为历史参考。"
      , "采纳英文标题"))return;
      setLocalizedTitle(lang,text);
    }}/>}
    <h4 className="listing-editor-section-title">基础信息</h4>
    <fieldset ref={categorySection} tabIndex={-1}><legend>分类建议与基本属性</legend>
      <div className="category-predict-row">
        <button type="button" disabled={disabled||predicting||!value.titles.en.trim()||value.titles.en.trim().split(/\s+/).length<2}
          onClick={()=>void predict()}>{predicting?"查询中…":"根据英文标题推荐 CBT 类目"}</button>
        <small>来源语言识别：{detectTitleLanguage(chosenTitle)==="uncertain"?"不确定":detectTitleLanguage(chosenTitle)==="en"?"英语":detectTitleLanguage(chosenTitle)==="es"?"西语":"葡语"}（可手动调整）</small>
      </div>
      {predictMessage&&<p className="listing-fields-note" role="status">{predictMessage}</p>}
      {suggestions.length>0&&<div className="category-suggestion-list">
        {suggestions.map(item => {
          const names = item.path?.length ? item.path.map(node => node.name) : [item.category_name];
          const official = names.join(" / ");
          const translated = item.path_zh?.length === names.length ? item.path_zh.join(" / ") : official;
          return <button key={item.category_id} type="button" disabled={disabled}
            onClick={() => {
              changeBase({ category_id: item.category_id,
                category_path: official.length <= 400 ? official : item.category_name});
              setSuggestions([]);
              setPredictMessage("");
            }}>
            <strong>{translated}</strong>{translated !== official && <span>{official}</span>}
            {item.domain_name && <small>{item.domain_name}</small>}
          </button>;
        })}
      </div>}
      <div className="listing-field-grid">
        {field("CBT 分类名称 / 路径（可手动修改）","category_path","整理完标题后再填写或选择官方推荐",400)}
        <label className="listing-field">CBT 通用分类 ID
          <input value={value.category_id} maxLength={60} disabled={disabled} placeholder="例如 CBT12345"
            onChange={event => {
              predictionRequest.current?.abort();
              setPredicting(false);
              setSuggestions([]);
              setPredictMessage("");
              changeBase({category_id:event.target.value.trim().toUpperCase(),category_path:""});
            }}/>
        </label>
        {field("品牌","brand","无品牌请留空")}
        {officialModel?<div className="listing-field listing-model-reference">
          <small>{modelHint}</small>
          {value.model&&<small>已保存基础型号（只读参考）：{value.model}</small>}
        </div>:<label className="listing-field">型号（基础参考）
          <input disabled={disabled} value={value.model} maxLength={120} onChange={e=>set("model",e.target.value)} placeholder="如有实际型号可填写"/>
          <small>{modelHint}</small>
        </label>}
        {field("主商品 SKU（内部编码）","seller_sku","例如：FLOOR-001")}
        {variants.length===0&&<label className="listing-field">可售库存<input type="number" min={0} step={1} max={2147483647} disabled={disabled}
          value={value.available_quantity??""} onChange={event=>set("available_quantity",event.target.value===""?null:Number(event.target.value))} placeholder="待填写"/></label>}
        {field("条码 GTIN / EAN（有则填）","gtin","不编造条码",50)}
      </div>
    </fieldset>

    <CategoryAttributesForm category={value.category_id} values={(value.category_attributes ?? []).filter(field=>!isPackageAttribute(field.id))}
      onChange={fields => set("category_attributes",fields.filter(field=>!isPackageAttribute(field.id)))} disabled={disabled}
      onRules={setCategoryRules} hasVariants={variants.length>0} managedAttributeIDs={PACKAGE_ATTRIBUTE_IDS} packageSummary={packaging.summary}/>

    <fieldset ref={pricingSection} tabIndex={-1} className="listing-editor-plain" aria-label="采购成本与目标净回款">
      <legend>采购成本与目标净回款</legend>
      <div className="listing-field-grid">
      <label className="listing-field">采购成本（¥）
        <input value={legacyPurchase ? "" : value.purchase_price} disabled={disabled}
          placeholder={legacyPurchase ? "核实后输入人民币金额" : "人民币金额"}
          onChange={event=>changeBase({purchase_price:event.target.value,purchase_currency:"CNY"})}/>
      </label>
      <label className="listing-field">目标净回款（USD）<input disabled={disabled} value={value.target_net_proceeds_usd??""} inputMode="decimal" maxLength={21}
        onChange={e=>changeBase({target_net_proceeds_usd:e.target.value,pricing:{mode:"manual"}})} placeholder="自动值保存后计算"/></label>
      <div className="listing-pricing-mode"><span>{(value.pricing?.mode ?? (value.target_net_proceeds_usd ? "manual" : "auto"))==="auto"?"自动":"手动"} · {pricingReason(value.pricing?.reason)}</span>
        <Button variant="outline" size="compact" disabled={disabled} onClick={()=>changeBase({target_net_proceeds_usd:"",pricing:{mode:"auto",restore_auto:true}})}>恢复自动计算</Button></div>
      </div>
      <small className="listing-fields-note">自动值由服务器在保存时计算；直接输入切为手动。单次报价仅计一次包裹费，不可把多个商品报价相加当作订单包裹成本。订单结算金额和利润另行计算。
        {aiProduct?.own_product_id ? " 产品箱普通编辑保留快照；点击恢复自动并保存才按最新设置重算。" : " 采集箱自动值在重新读取和保存时使用最新设置；手动值保持。"}</small>
      {value.pricing?.basis && <details><summary>查看定价依据</summary><p>
        采购 ¥{value.pricing.basis.purchase_cny}；利润率 {value.pricing.basis.tier?.profit_rate_percent??"—"}%；
        单包裹费 ¥{value.pricing.basis.packing_fee_per_package_cny}；汇率 {value.pricing.basis.fx.rate??"—"}（{value.pricing.basis.fx.source??"—"} / {value.pricing.basis.fx.observation_day??"手动"}）；
计算时间 {value.pricing.basis.calculated_at}
      </p></details>}
      {legacyPurchase && <small className="listing-currency-legacy" role="status">
        历史采购成本 {value.purchase_price}（{value.purchase_currency || "币种未确认"}）。核实实际人民币金额后再填写。
      </small>}
    </fieldset>

    <fieldset ref={packageSection} tabIndex={-1} className="listing-editor-plain"><legend>重量与包装尺寸</legend>
      <small className="listing-fields-note">这里是包装数据的唯一输入入口。刊登时按 CBT 类目规则映射到 PACKAGE_WEIGHT 等包装属性，无需重复填写。</small>
      <div className="listing-dimension-row">
        <label className="listing-field">{"重量（g）"+(packageRequired("PACKAGE_WEIGHT")?" · 必填":"")}
          <span className="listing-weight-input">
            <input aria-required={packageRequired("PACKAGE_WEIGHT")} value={value.weight_g} onChange={event=>set("weight_g",event.target.value)}
              placeholder="克" maxLength={15} disabled={disabled}/>
            <span className="listing-weight-hint" aria-label="体积重量">抛重 {packaging.volumetric??"—"}</span>
          </span>
        </label>
        {field("长（cm）"+(packageRequired("PACKAGE_LENGTH")?" · 必填":""),"length_cm","厘米",15)}
        {field("宽（cm）"+(packageRequired("PACKAGE_WIDTH")?" · 必填":""),"width_cm","厘米",15)}
        {field("高（cm）"+(packageRequired("PACKAGE_HEIGHT")?" · 必填":""),"height_cm","厘米",15)}
      </div>
    </fieldset>

    <fieldset><legend>附加属性</legend>
      {(value.attributes??[]).map((a,i)=><div className="listing-attribute-row" key={i}>
        <input disabled={disabled} aria-label={"属性名称 "+(i+1)} value={a.name} placeholder="属性名称"
          onChange={e=>set("attributes",value.attributes.map((x,j)=>i===j?{...x,name:e.target.value}:x))}/>
        <input disabled={disabled} aria-label={"属性值 "+(i+1)} value={a.value} placeholder="属性值"
          onChange={e=>set("attributes",value.attributes.map((x,j)=>i===j?{...x,value:e.target.value}:x))}/>
        <button type="button" disabled={disabled} onClick={()=>set("attributes",value.attributes.filter((_,j)=>j!==i))}>删除</button>
      </div>)}
      <button type="button" disabled={disabled||value.attributes.length>=60}
        onClick={()=>set("attributes",[...value.attributes,{name:"",value:""}])}>+ 添加属性</button>
    </fieldset>
    <fieldset ref={pointsSection} tabIndex={-1} className="listing-editor-panel">
      <legend>商品卖点</legend>
      {productBox&&<small className="listing-fields-note">仅 AI 参考，不随商品刊登上传。</small>}
      <label className="listing-field">每行一条
        <textarea rows={4} disabled={disabled} value={(value.bullet_points??[]).join("\n")}
          onChange={e=>set("bullet_points",e.target.value.split("\n"))}
          placeholder="产品特点、适用场景等，仅录入真实信息"/>
      </label>
    </fieldset>
    </div>
    <div id="listing-images-panel" className="listing-editor-tab-panel" role="tabpanel" hidden={activeTab !== "images"}>
    <fieldset className="listing-editor-panel">
      <legend>图片管理</legend>
      {activeTab==="images"&&imageSetup}
      {activeTab==="images"&&!renderManagedImages&&<LocalBackgroundEditor/>}
      {renderManagedImages?renderManagedImages(activeTab==="images"):
        <ListingGalleryWall images={images} onChange={next=>set("images",next)} disabled={disabled}
          active={activeTab==="images"}/>}
    </fieldset>
    </div>
    <div id="listing-variants-panel" className="listing-editor-tab-panel" role="tabpanel" hidden={activeTab !== "variants"}>
    <section className="sku-section" aria-label="规格设置">
      <div className="listing-variant-toolbar"><strong>规格设置（属性）</strong><span>添加选项后自动组合，应用后写入草稿</span></div>
      {matrixError&&<p role="alert">{matrixError}</p>}
      {matrix.columns.map(({rule,values},i)=>{
        const editing=option?.id===rule.id&&option.category_id===categoryId;
        const colorPicker=editing&&colorOpen;
        const error=editing?(specIssue(option,rule)||(!option.value.trim()?"请输入规格值":values.has(specKey(rule,option))?"该选项已存在":"")):"";
        return <div className="sku-axis" key={rule.id}>
          <strong>{bilingual(rule.name||rule.id)}{mandatory(rule)&&" *"}</strong>
          <div className="sku-options">
            {[...values].map(([key,f])=><button type="button" className="sku-chip" disabled={disabled} key={key}
              aria-label={"移除 "+rule.name+" "+f.value+(f.unit_id??"")} onClick={()=>removeSpec(rule,key)}>
              {f.value} {childRuleUnits.get(rule)?.find(u=>u.id===f.unit_id)?.name??f.unit_id}{pendingSpecs.includes(f)&&" · 待应用"} ×
            </button>)}
            {!editing&&<button type="button" disabled={disabled||!!option} onClick={()=>{
              if(collapsedColor?.id===rule.id&&collapsedColor.category_id===categoryId){
                setOption(collapsedColor);setCollapsedColor(null);
              }else setOption({category_id:categoryId,id:rule.id,value:""});
            }}>+ 添加选项</button>}
            {editing&&<div className="sku-option-editor" ref={colorPicker?colorEditor:undefined}>
              {colorPicker&&<div className="sku-common-colors" role="group" aria-label="常用颜色">
                {COMMON_COLORS.map(([zh,en,swatch])=>{
                  const choices=childRuleChoices.get(rule)??[];
                  let matches=choices.filter(c=>normalize(c.name)===normalize(en));
                  if(!matches.length&&en==="Gray")matches=choices.filter(c=>normalize(c.name)==="grey");
                  if(matches.length>1||(!matches.length&&enumOnly(rule)))return null;
                  const official=matches[0];
                  const field={category_id:categoryId,id:rule.id,value:official?.name??en,value_id:official?String(official.id):undefined};
                  const key=specKey(rule,field);
                  const chosen=values.has(key);
                  const issue=specIssue(field,rule);
                  return <button key={en} type="button" disabled={disabled||(!chosen&&!!issue)} aria-pressed={chosen}
                    title={issue||undefined} onClick={()=>chosen?removeSpec(rule,key):setPendingSpecs([...pendingSpecs,field])}>
                    <span aria-hidden="true" className={en==="Clear"?"sku-clear-swatch":undefined} style={{backgroundColor:swatch}}/>{zh} {en}
                  </button>;
                })}
              </div>}
              <MemoVariantSpecField rule={rule} field={option} issue="" choices={childRuleChoices.get(rule)??[]}
                units={childRuleUnits.get(rule)??[]} candidate={undefined} customPlaceholder={colorPicker?"自定义颜色（英文）":undefined} label={"新增 "+rule.id} index={i} disabled={disabled}
                required={mandatory(rule)} supported hasChoices={hasChoices(rule)} enumOnly={enumOnly(rule)}
                search={specSearch[rule.id]??""} bilingual={bilingual} normalize={normalize}
                onSetOfficialSpec={(_,r,value,value_id,unit_id)=>setOption({category_id:categoryId,id:r.id,value,value_id,unit_id})}/>
              {(!colorPicker||option.value)&&<button type="button" disabled={disabled||!!error} onClick={()=>{setPendingSpecs([...pendingSpecs,option]);setOption(null);}}>添加</button>}
              {(!colorPicker||option.value)&&<button type="button" onClick={()=>setOption(null)}>取消</button>}
              {error&&(option.value||option.unit_id)&&<small role="status">{error}</small>}
            </div>}
          </div>
          <div className="sku-axis-actions">
            {axes.length>1&&<button type="button" disabled={disabled} aria-label={"调整顺序 "+rule.name} onClick={()=>{
              const ids=axes.map(r=>r.id),to=i===0?1:i-1;
              [ids[i],ids[to]]=[ids[to],ids[i]];setAxisOrder(ids);
            }}>{i===0?"↓":"↑"}</button>}
            {!mandatory(rule)&&<button type="button" disabled={disabled} aria-label={"删除属性 "+rule.name} onClick={()=>removeSpec(rule)}>移除</button>}
          </div>
        </div>;
      })}
      <div className="listing-variant-toolbar">
        {variants.map((v,i)=>!axes.some(rule=>currentSpec(v,rule)?.value.trim())&&
          <button type="button" className="sku-chip" key={skuIds[i]} disabled={disabled}
            aria-label={"移除未关联规格的变体 "+(i+1)} title={variantLabels[i]} onClick={()=>removeVariant(i)}>未关联规格 · 变体 {i+1} ×</button>)}
        {childRules.some(r=>supported(r)&&!axes.includes(r))&&<select disabled={disabled||axes.length>=12} aria-label="添加规格属性" value=""
          onChange={e=>setAxisOrder([...axes.map(r=>r.id),e.target.value])}>
          <option value="" disabled>＋ 添加规格属性</option>
          {childRules.filter(r=>supported(r)&&!axes.includes(r)).map(r=><option key={r.id} value={r.id}>{bilingual(r.name||r.id)}</option>)}
        </select>}
        {matrix.error?<span role="status">{matrix.error}</span>:!!axes.length&&<>
          {matrix.filled.length>0&&<span>缺失项将填入 {matrix.filled.join("、")}</span>}
          {(matrix.added.length>0||matrix.filled.length>0)&&<button type="button" className="sku-apply" disabled={disabled||!!option&&(!colorOpen||!!option.value)}
            onClick={()=>{if(applyMatrix(matrix.retained,matrix.added)){setOption(null);setCollapsedColor(null);}}}>应用组合（新增 {matrix.added.length}）</button>}
        </>}
        {!!pendingSpecs.length&&<button type="button" onClick={()=>{setPendingSpecs([]);setOption(null);setCollapsedColor(null);}}>取消待应用选项</button>}
      </div>
      {!activeRules&&<p className="listing-fields-note">先在基础信息中选择类目并读取官方规则。</p>}
      {activeRules&&!childRules.some(supported)&&<p className="listing-fields-note">当前类目没有可自动组合的规格，请逐行核对。</p>}
      {childRules.some(r=>!supported(r))&&<p className="listing-fields-note">特殊规格需在刊登前逐行核对：{childRules.filter(r=>!supported(r)).map(r=>bilingual(r.name||r.id)).join("、")}</p>}
      <div className="sku-checks">
      {childRules.some(hasChoices)&&<details><summary>筛选官方选项</summary><div className="listing-variant-rule-search">
        {childRules.filter(hasChoices).map(rule=><label className="listing-field" key={rule.id}>
          {bilingual(rule.name||rule.id)}{mandatory(rule)&&" · 必填"}
          <input aria-label={"搜索规格 "+rule.id} disabled={disabled} placeholder="英文 / 中文"
            value={specSearch[rule.id]??""} onChange={e=>setSpecSearch(old=>({...old,[rule.id]:e.target.value}))}/>
        </label>)}
      </div>
      </details>}
      </div>
    </section>
    <section className="sku-section" aria-label="SKU 列表">
      <div className="listing-variant-toolbar listing-sku-column-actions">
        <strong>SKU 列表</strong><span>共 {variants.length} 个 SKU{selected.length?" · 已选 "+selected.length:""}</span>
        <button type="button" disabled={disabled||variants.length>=100} onClick={()=>{store.addSku(newVariant([]));setReuseMode(null);closeBatch();}}>+ 添加变体</button>
        {!managedImages&&<button type="button" disabled={disabled||variants.length<2||!variants.some(v=>v.image_urls.length>1)}
          onClick={()=>{closeBatch();setVariantImageIndex(null);beginReuse("bulk");}}>批量复用副图</button>}
      </div>
      {!!variants.length&&<div className="sku-head">
        <label><input type="checkbox" aria-label="全选变体" disabled={disabled||!!batch} checked={selected.length===skuIds.length}
          ref={el=>{if(el)el.indeterminate=selected.length>0&&selected.length<skuIds.length;}}
          onChange={e=>setSelected(e.target.checked?[...skuIds]:[])}/>规格组合</label>
        {(["sku","cost","net","stock"] as const).map(kind=><div key={kind} className={kind==="net"?"sku-net-head":undefined}>
          <span>{{sku:"SKU 编码",cost:"成本（¥）",net:"净回款（$）",stock:"可售库存"}[kind]}</span>
          <button type="button" aria-label={batchLabels[kind]} disabled={disabled} onClick={()=>{setReuseMode(null);openBatch(kind);}}>
            批量<span>{batchLabels[kind].slice(2)}</span>
          </button>
        </div>)}
        <span>图片</span>
      </div>}
      {batch&&<section className="listing-sku-batch" aria-label={batchLabels[batch.kind]}>
        <strong>{batchLabels[batch.kind]}</strong>
        {!batchCurrent?<p role="status">SKU 已变化，请关闭后重新选择。</p>:<>
          {batch.kind==="sku"&&<label>方式<select disabled={disabled} value={batch.mode} onChange={e=>setBatch({...batch,mode:e.target.value as VariantSkuMode})}><option value="prefix">添加前缀</option><option value="suffix">添加后缀</option><option value="sequence">前缀 + 顺序编号（从1开始）</option></select></label>}
          <label>{batch.kind==="sku"?"编码内容":batch.kind==="net"?netBatchField:batch.kind==="cost"?"采购成本（¥）":"库存"}<input aria-label={batch.kind==="net"?netBatchField:"批量修改值"} value={batch.raw} inputMode={batch.kind==="stock"?"numeric":batch.kind==="sku"?"text":"decimal"} maxLength={batch.kind==="stock"?10:batch.kind==="sku"?120:21} disabled={disabled} onChange={e=>setBatch({...batch,raw:e.target.value})}/></label>
          <div className="listing-sku-batch-actions"><button type="button" disabled={disabled} onClick={()=>setBatch({...batch,targets:variants.map((_,i)=>i)})}>全选 SKU</button><button type="button" disabled={disabled} onClick={()=>setBatch({...batch,targets:[]})}>清空 SKU 选择</button><span>{batch.targets.length} / {variants.length}</span></div>
          <div className="listing-sku-batch-targets">{variants.map((_,i)=><label key={i}><input type="checkbox" aria-label={"批量选择变体 "+(i+1)} disabled={disabled} checked={batch.targets.includes(i)} onChange={e=>setBatch({...batch,targets:e.target.checked?[...batch.targets,i]:batch.targets.filter(x=>x!==i)})}/><span>{variantLabels[i]}</span></label>)}</div>
          {batchPlan?.error?<p role="status">{batchPlan.error}</p>:<div className="listing-sku-batch-targets" aria-label="批量修改预览">{batchPlan?.changes.length?batchPlan.changes.map(c=><div key={c.index}><span>{variantLabels[c.index]}</span><span>{c.before} → {c.after}</span></div>):<span>没有需要修改的值</span>}</div>}
        </>}
        <div className="listing-sku-batch-actions"><button type="button" onClick={closeBatch}>取消批量修改</button><button type="button" disabled={disabled||!batchCurrent||!batchPlan||!!batchPlan.error||!batchPlan.changes.length} onClick={()=>{if(disabled||!batchCurrent||!batchPlan||batchPlan.error||!batchPlan.changes.length)return;if(store.applySkuPlan(batch.snapshot,batchPlan.next))closeBatch();}}>应用批量修改</button></div>
      </section>}
      {!managedImages&&reuseMode==="bulk"&&reusePanel}
      {variantCards}
      {variants.length===0&&<p className="listing-fields-note">未采集到变体，可点击“添加变体”手动填写真实规格。</p>}
    </section>
    </div>
  </section>;
}

export default memo(ListingFieldsEditor);
