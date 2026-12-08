import Icon from "./Icon";
import CategoryAttributesForm, { choicesFor, enumOnly, requiredAttribute, unitsFor, variantRuleEditable } from "./CategoryAttributesForm";
import AICopyPanel from "./AICopyPanel";
import type { ListingFields, ListingVariant } from "./listingFields";
import { pricingReason, detectTitleLanguage, listingTextCount, localizedTitleLimit, preferredTitle } from "./listingFields";
import { getCBTCategorySuggestions, type AICopyProduct, type CBTCategorySuggestion, type CBTCategoryRules, type CBTAttributeRule } from "./collections";
import { memo, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { buildVariantCombinationPreview } from "./variantCombinationPreview";
import { toggleVariantImage, renameVariantAttribute, planSecondaryImageReuse, planVariantBatch, type VariantBatchKind, type VariantSkuMode } from "./editorUx";
import { Tooltip } from "./uiInteractions";
import ListingGalleryWall from "./ListingGalleryWall";
import { useOperationFeedback } from "./operationFeedbackContext";
import { useSiteTitleMode } from "./titleModePreference";
import "./listingEditorTabs.css";
import { packagePresentation, modelUsesOfficialEntry } from "./workbenchPresentation";

const EMPTY_GALLERY:NonNullable<ListingFields["images"]> = [];
const PACKAGE_ATTRIBUTE_IDS = ["PACKAGE_WEIGHT","PACKAGE_LENGTH","PACKAGE_WIDTH","PACKAGE_HEIGHT"] as const;
const isPackageAttribute = (id: string) => (PACKAGE_ATTRIBUTE_IDS as readonly string[]).includes(id);

const VARIANT_GLOSSARY:Record<string,string>={Color:"颜色",Colour:"颜色",Size:"尺寸",Style:"款式",Material:"材质",Voltage:"电压",
    Capacity:"容量",Black:"黑色",White:"白色",Red:"红色",Blue:"蓝色",Green:"绿色",Yellow:"黄色",
    Pink:"粉色",Purple:"紫色",Gray:"灰色",Grey:"灰色",Brown:"棕色",Orange:"橙色",
    Beige:"米色","Navy Blue":"藏青色",Silver:"银色",Gold:"金色",Khaki:"卡其色",Burgundy:"酒红色"};
type VariantSpecData=Pick<ListingVariant,"attributes"|"category_attributes">;
type VariantSpecChoice=ReturnType<typeof choicesFor>[number];
type VariantSpecFieldProps={
  rule:CBTAttributeRule;field:NonNullable<ListingVariant["category_attributes"]>[number]|undefined;issue:string;
  choices:ReturnType<typeof choicesFor>;units:ReturnType<typeof unitsFor>;candidate:VariantSpecChoice|undefined;
  label:string;index:number;disabled:boolean;required:boolean;supported:boolean;hasChoices:boolean;enumOnly:boolean;search:string;
  bilingual:(name:string)=>string;normalize:(value:string)=>string;
  onSetOfficialSpec:(index:number,rule:CBTAttributeRule,entered:string,valueId?:string,unitId?:string)=>void;
};
const MemoVariantSpecField=memo(function MemoVariantSpecField({rule,field,issue,choices,units,candidate,label,index,disabled,required,supported,hasChoices,enumOnly,search,bilingual,normalize,onSetOfficialSpec}:VariantSpecFieldProps){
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
        value={field?.value??""} placeholder={rule.value_type==="string"?"English":"数字"}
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
  variant:ListingVariant;index:number;disabled:boolean;purchasePlaceholder:string;
  imageExpanded:boolean;updateVariant:(index:number,patch:Partial<ListingVariant>,deferParentRender?:boolean)=>void;
  onCommit:()=>void;onToggleImages:(index:number)=>void;
};
const MemoVariantMainFields=memo(function MemoVariantMainFields({variant,index,disabled,purchasePlaceholder,imageExpanded,updateVariant,onCommit,onToggleImages}:VariantMainFieldsProps){
  const v=variant;
  const skuInputRef=useRef<HTMLInputElement>(null);
  const purchaseInputRef=useRef<HTMLInputElement>(null);
  const proceedsInputRef=useRef<HTMLInputElement>(null);
  const quantityInputRef=useRef<HTMLInputElement>(null);
  const previousValues=useRef({
    identity:v.variant_id??"",sellerSku:v.seller_sku,purchaseCost:v.purchase_cost_cny??"",
    proceeds:v.target_net_proceeds_usd??"",quantity:v.available_quantity??null,
  });
  // These high-frequency fields are intentionally uncontrolled: each SKU owns
  // its input DOM value while the parent draft is updated through a row callback.
  // Sync only when an authoritative prop changes (batch, reload, save or identity).
  useLayoutEffect(()=>{
    const previous=previousValues.current;
    const identity=v.variant_id??"";
    const next={
      sellerSku:v.seller_sku,purchaseCost:v.purchase_cost_cny??"",
      proceeds:v.target_net_proceeds_usd??"",quantity:v.available_quantity??null,
    };
    if(previous.identity!==identity||previous.sellerSku!==next.sellerSku)
      if(skuInputRef.current)skuInputRef.current.value=next.sellerSku;
    if(previous.identity!==identity||previous.purchaseCost!==next.purchaseCost)
      if(purchaseInputRef.current)purchaseInputRef.current.value=next.purchaseCost;
    if(previous.identity!==identity||previous.proceeds!==next.proceeds)
      if(proceedsInputRef.current)proceedsInputRef.current.value=next.proceeds;
    if(previous.identity!==identity||previous.quantity!==next.quantity)
      if(quantityInputRef.current)quantityInputRef.current.value=next.quantity==null?"":String(next.quantity);
    previousValues.current={identity,...next};
  },[v.variant_id,v.seller_sku,v.purchase_cost_cny,v.target_net_proceeds_usd,v.available_quantity]);
  return <div className="listing-variant-card-fields listing-sku-values">
    <label className="listing-field">SKU 编码<input ref={skuInputRef} disabled={disabled} aria-label={"变体 "+(index+1)+" SKU"} defaultValue={v.seller_sku}
      maxLength={120} onChange={e=>updateVariant(index,{seller_sku:e.target.value},true)} onBlur={onCommit} placeholder="未填写"/></label>
    <div className="listing-field listing-sku-source-price"><span>来源价格</span><span>{v.price?v.price+" "+(v.currency||"币种未确认"):"—"}</span></div>
    <label className="listing-field">采购成本（¥）<input ref={purchaseInputRef} disabled={disabled} aria-label={"变体 "+(index+1)+" 采购成本（¥）"} defaultValue={v.purchase_cost_cny??""}
      inputMode="decimal" maxLength={21} onChange={e=>updateVariant(index,{purchase_cost_cny:e.target.value===""?null:e.target.value},true)} onBlur={onCommit} placeholder={purchasePlaceholder}/></label>
    <div className="listing-field listing-sku-net">
      <label className="listing-field">目标净回款（USD）<input ref={proceedsInputRef} disabled={disabled} aria-label={"变体 "+(index+1)+" 目标净回款（USD）"} defaultValue={v.target_net_proceeds_usd??""}
        inputMode="decimal" maxLength={21} onChange={e=>updateVariant(index,{target_net_proceeds_usd:e.target.value,pricing:{mode:"manual"}},true)} onBlur={onCommit} placeholder="保存后计算"/></label>
      <div className="listing-sku-pricing-actions"><SkuPricingHint index={index} mode={v.pricing?.mode ?? (v.target_net_proceeds_usd ? "manual" : "auto")} text={v.pricing?.basis?
        "服务器定价依据：（采购 ¥"+v.pricing.basis.purchase_cny+" + 包裹费 ¥"+v.pricing.basis.packing_fee_per_package_cny+"）×（1 + "+(v.pricing.basis.tier?.profit_rate_percent??"—")+"%）÷ 汇率 "+(v.pricing.basis.fx.rate??"—")+"；"+(v.pricing.basis.cost_source==="sku"?"SKU 独立成本":"继承商品成本")+"；最终美元保留4位。":
        "服务器保存时计算；（采购成本 + 单包裹费）×（1 + 利润率）÷ 汇率。"+pricingReason(v.pricing?.reason)}/><button type="button" disabled={disabled} onClick={()=>updateVariant(index,{target_net_proceeds_usd:"",pricing:{mode:"auto",restore_auto:true}})}>恢复此 SKU 自动计算</button></div>
      {v.pricing?.reason&&v.pricing.reason!=="ready"&&v.pricing.reason!=="manual"&&<small role="status">{pricingReason(v.pricing.reason)}</small>}
    </div>
    <label className="listing-field">可售库存<input ref={quantityInputRef} type="number" min={0} step={1} max={2147483647} disabled={disabled} aria-label={"变体 "+(index+1)+" 可售库存"}
      defaultValue={v.available_quantity??""} onChange={event=>updateVariant(index,{available_quantity:event.target.value===""?null:Number(event.target.value)},true)} onBlur={onCommit} placeholder="待填写"/></label>
    <div className="listing-field listing-sku-images"><span>图片</span>
      <button type="button" className="listing-variant-images-button" aria-expanded={imageExpanded} aria-label={"变体 "+(index+1)+" 选择图片（"+v.image_urls.length+" 张）"} disabled={disabled}
        onClick={()=>onToggleImages(index)}>
        <span className="listing-sku-image-strip">
          <span className="listing-sku-main-slot">{v.image_urls[0]?<img src={v.image_urls[0]} alt="主图" loading="lazy" referrerPolicy="no-referrer"/>:"主图"}</span>
          <span className="listing-sku-secondary-slots">{v.image_urls.slice(1,4).map((url,j)=><img key={j} src={url} alt={"副图 "+(j+1)} loading="lazy" referrerPolicy="no-referrer"/>)}{v.image_urls.length>4&&<span>+{v.image_urls.length-4}</span>}</span>
        </span><span>{imageExpanded?"收起图片":"选择图片"} ({v.image_urls.length})</span>
      </button>
    </div>
  </div>;
},(previous,next)=>{
  const a=previous.variant,b=next.variant;
  return previous.index===next.index&&a.variant_id===b.variant_id&&previous.disabled===next.disabled&&
    previous.purchasePlaceholder===next.purchasePlaceholder&&previous.imageExpanded===next.imageExpanded&&
    previous.updateVariant===next.updateVariant&&previous.onCommit===next.onCommit&&previous.onToggleImages===next.onToggleImages&&
    a.seller_sku===b.seller_sku&&a.price===b.price&&a.currency===b.currency&&
    a.purchase_cost_cny===b.purchase_cost_cny&&a.target_net_proceeds_usd===b.target_net_proceeds_usd&&
    a.pricing===b.pricing&&a.available_quantity===b.available_quantity&&a.image_urls===b.image_urls;
});
type ChangeMeta={deferParentRender?:boolean;variantIndex?:number};
type Props={value:ListingFields;onChange:(next:ListingFields,meta?:ChangeMeta)=>void;disabled?:boolean;aiProduct?:AICopyProduct;aiSaved?:Partial<ListingFields>};
function ListingFieldsEditor({value,onChange,disabled=false,aiProduct,aiSaved}:Props) {
  const feedback = useOperationFeedback();
  const imageFeedbackScope = useId();
  const [activeTab, setActiveTab] = useState<"basic" | "images" | "variants">("basic");
  // Stable row callbacks read only the latest draft, never a captured old array.
  const latestDraft=useRef({value,onChange});
  const lastPropValue=useRef(value);
  useLayoutEffect(()=>{
    // A dirty-state render may happen while a SKU keystroke is still deferred.
    // Only a new authoritative value prop may replace the row-local draft.
    if(lastPropValue.current!==value){
      lastPropValue.current=value;
      latestDraft.current.value=value;
    }
    latestDraft.current.onChange=onChange;
  },[value,onChange]);
  const set=(key:keyof ListingFields,val:ListingFields[typeof key])=>{
    const current=latestDraft.current.value;
    const next={...current,[key]:val};
    latestDraft.current={...latestDraft.current,value:next};
    onChange(next);
  };
  const [categoryRules,setCategoryRules]=useState<CBTCategoryRules|null>(null);
  const [suggestions,setSuggestions]=useState<CBTCategorySuggestion[]>([]);
  const [predicting,setPredicting]=useState(false);
  const [predictMessage,setPredictMessage]=useState("");
  const predictionRequest = useRef<AbortController|null>(null);
  const [copyMessage,setCopyMessage]=useState("");
  const [activeLanguage,setActiveLanguage]=useState<"en"|"es"|"pt">("en");
  const siteTitleMode=useSiteTitleMode();
  const platformAuto=siteTitleMode==="platform_auto";
  const [variantImageIndex,setVariantImageIndex]=useState<number|null>(null);
  const [variantImageUrlDraft,setVariantImageUrlDraft]=useState("");
  const [reuseMode,setReuseMode]=useState<"bulk"|"single"|null>(null);
  const [reuseSource,setReuseSource]=useState("");
  const [reuseTargets,setReuseTargets]=useState<number[]>([]);
  const [reuseMessage,setReuseMessage]=useState("");
  useEffect(()=>()=>predictionRequest.current?.abort(),[]);
  const chosenTitle=preferredTitle(value.titles);
  const legacyPurchase = Boolean(value.purchase_price && value.purchase_currency !== "CNY");
  const setLocalizedTitle=(lang:"en"|"es"|"pt",title:string)=>{
    predictionRequest.current?.abort();
    setPredicting(false);
    setSuggestions([]);
    const titles={...value.titles,[lang]:title};
    // Invalidate the category selected for the old English title, keeping its attribute history.
    if(lang==="en" && title.normalize("NFC")!==value.titles.en.normalize("NFC") && value.category_id) {
      onChange({...value,titles,category_id:"",category_path:""});
      setPredictMessage("英文标题已修改，请重新选择或手动填写 CBT 类目。");
    } else {
      set("titles",titles);
      setPredictMessage("");
    }
  };
  const setLocalizedDescription=(lang:"en"|"es"|"pt", text:string, sourceDigest?:string)=>{
    const descriptions={en:"",es:"",pt:"",...value.descriptions,[lang]:text};
    if(lang!=="en") {
      onChange({...value,descriptions,description_translation:{
        ...value.description_translation,[`${lang}_source_digest`]:sourceDigest??"",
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
  const variants=value.variants??[];
  const [batch,setBatch]=useState<{kind:VariantBatchKind;snapshot:ListingVariant[];targets:number[];raw:string;mode:VariantSkuMode}|null>(null);
  const batchCurrent=Boolean(batch&&batch.snapshot===(latestDraft.current.value.variants??[]));
  const batchPlan=batch&&batchCurrent?planVariantBatch(batch.snapshot,batch.targets,batch.kind,batch.raw,batch.mode):null;
  const openBatch=(kind:VariantBatchKind)=>{
    const current=latestDraft.current.value.variants??[];
    if(!disabled&&current.length)setBatch({kind,snapshot:current,targets:[],raw:kind==="stock"?"99":"",mode:"prefix"});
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
  const field=(label:string,key:keyof ListingFields,placeholder="",maxLength=120)=>
    <label className="listing-field">{label}
      <input aria-required={label.includes("· 必填")} value={String(value[key]??"")} onChange={e=>set(key,e.target.value)}
        placeholder={placeholder} maxLength={maxLength} disabled={disabled} />
    </label>;
  const updateVariant=useCallback((index:number,patch:Partial<ListingVariant>,deferParentRender=false)=>{
    const latest=latestDraft.current;
    const current=latest.value;
    if(!current.variants?.[index])return;
    const next={...current,variants:current.variants.map((v,i)=>i===index?{...v,...patch}:v)};
    latestDraft.current={...latest,value:next};
    latest.onChange(next,{variantIndex:index,deferParentRender});
  },[]);
  const commitVariantDraft=useCallback(()=>{
    const latest=latestDraft.current;
    if(latest.value===lastPropValue.current)return;
    latest.onChange(latest.value);
  },[]);
  const toggleVariantImages=useCallback((index:number)=>{
    setVariantImageIndex(current=>current===index?null:index);
    setVariantImageUrlDraft("");
    setReuseMode(null);
    setReuseMessage("");
    closeBatch();
  },[closeBatch]);
  const removeVariant=useCallback((index:number)=>{
    const {value:current,onChange:change}=latestDraft.current;
    if(!current.variants?.[index])return;
    change({...current,variants:current.variants.filter((_,i)=>i!==index)});
    setVariantImageIndex(null);
    setReuseMode(null);
    setReuseMessage("");
  },[]);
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
    const current=latestDraft.current.value.variants??[];
    const index=current.findIndex((v,i)=>i!==target&&v.image_urls.length>1);
    setReuseMode(mode);setReuseSource(index<0?"":String(index));
    setReuseTargets(mode==="single"&&target!==undefined?[target]:current.map((_,i)=>i).filter(i=>i!==index));
    setReuseMessage("");
  },[]);
  const applyReuse=()=>{
    if(disabled||reuseSource==="")return;
    const sourceIndex=Number(reuseSource);
    const currentVariants=latestDraft.current.value.variants??[];
    const source=currentVariants[sourceIndex];
    if(!source)return;
    const plans=new Map(reuseTargets.filter(i=>i!==sourceIndex&&currentVariants[i]).map(i=>[i,planSecondaryImageReuse(source.image_urls,currentVariants[i].image_urls)] as const));
    const changed=[...plans].filter(([,p])=>p.changed);
    if(changed.some(([i])=>currentVariants[i].image_urls.length>1)&&!window.confirm("将覆盖 "+changed.filter(([i])=>currentVariants[i].image_urls.length>1).length+" 个变体已有副图，保留主图。是否继续？"))return;
    if(changed.length)set("variants",currentVariants.map((v,i)=>plans.get(i)?.changed?{...v,image_urls:plans.get(i)!.urls}:v));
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
  const reusePanel=reuseMode&&<div className="listing-variant-image-picker" aria-label="复用副图">
    <strong>{reuseMode==="bulk"?"批量复用副图":"复用副图"}</strong>
    <label>来源变体
      <select disabled={disabled} value={reuseSource} onChange={e=>{
        setReuseSource(e.target.value);
        if(reuseMode==="bulk")setReuseTargets(variants.map((_,i)=>i).filter(i=>String(i)!==e.target.value));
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
    <button type="button" disabled={disabled||reuseSource===""||!reuseTargets.some(i=>String(i)!==reuseSource)} onClick={applyReuse}>应用复用副图</button>
    <button type="button" onClick={()=>{setReuseMode(null);setReuseMessage("");}}>关闭</button>
    {reuseMessage&&<p role="status">{reuseMessage}</p>}
  </div>;
  const setOfficialSpec=useCallback((index:number,rule:CBTAttributeRule,entered:string,valueId?:string,unitId?:string)=>{
    const current=latestDraft.current.value;
    const variant=current.variants?.[index];
    if(!variant)return;
    const history=(variant.category_attributes??[]).filter(a=>a.category_id!==current.category_id||a.id!==rule.id);
    if(entered||unitId)history.push({category_id:current.category_id,id:rule.id,value:entered,value_id:valueId,unit_id:unitId});
    updateVariant(index,{category_attributes:history});
  },[updateVariant]);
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
  const completeKeys=useMemo(()=>variants.map(v=>familyChildRules.length&&familyChildRules.every(r=>!specIssue(currentSpec(v,r),r))?JSON.stringify(familyChildRules.map(r=>{
    const f=currentSpec(v,r)!;
    let canonical=normalize(f.value);
    if(r.value_type==="number"||r.value_type==="number_unit") {
      canonical=canonical.replace(/^(-?)0+(?=\d)/,"$1").replace(/(\.\d*?)0+$/,"$1").replace(/\.$/,"");
      if(canonical==="-0")canonical="0";
    }
    const matches=(childRuleChoices.get(r)??[]).filter(o=>normalize(o.name)===canonical);
    const id=r.value_type==="number_unit"?"":f.value_id||(matches.length===1?String(matches[0].id):"");
    return [r.id,id?"id:"+id:"value:"+canonical,f.unit_id??""];
  })):""),[variants,familyChildRules,specIssue,currentSpec,normalize,childRuleChoices]);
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
  const combinationCounts=useMemo(()=>combinationRows.reduce((counts,row)=>{
    counts[row.status]++;
    return counts;
  },{complete:0,duplicate:0,incomplete:0}),[combinationRows]);
  const combinationValidCount=combinationCounts.complete;
  const combinationDuplicateCount=combinationCounts.duplicate;
  const combinationIncompleteCount=combinationCounts.incomplete;
  const focusVariant=(index:number)=>{
    const card=document.getElementById("listing-variant-"+index);
    card?.scrollIntoView({behavior:"smooth",block:"center"});
    card?.querySelector<HTMLInputElement>("input")?.focus({preventScroll:true});
  };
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
      <small>{listingTextCount(value.descriptions?.[lang]??"")} / 20000 字符</small>
    </label>
    <div className="localized-title-actions">
      <button type="button" disabled={!value.descriptions?.[lang]}
        onClick={()=>void copyListingText(value.descriptions?.[lang]??"","详情")}>复制详情</button>
    </div>
  </>;
  // Batch preview/selection does not touch the draft or row controls.
  const variantCards=useMemo(()=>(
    <div className="listing-variant-list">
        {variants.map((v,i)=><article id={"listing-variant-"+i} className="listing-variant-card" key={v.variant_id||"draft-"+i} aria-label={"变体 "+(i+1)}>
          <div className="listing-variant-card-heading">
            <strong>{variantLabels[i]}</strong>
            <button type="button" disabled={disabled} onClick={()=>removeVariant(i)}>删除</button>

          </div>
          <MemoVariantMainFields variant={v} index={i} disabled={disabled}
            purchasePlaceholder={legacyPurchase?"核实商品人民币成本":value.purchase_price?"继承 ¥"+value.purchase_price:"继承商品成本"}
            imageExpanded={variantImageIndex===i} updateVariant={updateVariant} onCommit={commitVariantDraft} onToggleImages={toggleVariantImages}/>
          {variantImageIndex===i&&<section className="listing-variant-image-picker" aria-label={"变体 "+(i+1)+" 图片选择"}>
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
          <MemoVariantSpecs attributes={v.attributes} categoryAttributes={v.category_attributes} index={i}
            duplicate={typeof completeKeys[i]==="string"&&(completeCounts.get(completeKeys[i] as string)??0)>1} render={renderVariantSpecs}/>
        </article>)}
      </div>
  ),[variants,images,legacyPurchase,value.purchase_price,disabled,variantImageIndex,variantImageUrlDraft,reuseMode,reusePanel,renderVariantSpecs,variantLabels,completeKeys,completeCounts,updateVariant,toggleVariantImages,removeVariant,beginReuse]);
  return <section className="listing-fields">
    <div className="listing-editor-tabs" role="tablist" aria-label="商品编辑分区">
      <button type="button" role="tab" aria-selected={activeTab === "basic"} aria-controls="listing-basic-panel"
        onClick={() => setActiveTab("basic")}>基础与类目属性</button>
      <button type="button" role="tab" aria-selected={activeTab === "images"} aria-controls="listing-images-panel"
        onClick={() => setActiveTab("images")}>图片管理</button>
      <button type="button" role="tab" aria-selected={activeTab === "variants"} aria-controls="listing-variants-panel"
        onClick={() => setActiveTab("variants")}>SKU 变体</button>
    </div>
    <div id="listing-basic-panel" className="listing-editor-tab-panel" role="tabpanel" hidden={activeTab !== "basic"}>
    {platformAuto ? <>
      <fieldset key="platform-auto-title" className="listing-editor-panel">
        <legend>UP 英文主标题</legend>
        <p className="listing-fields-note">平台自动生成模式：仅编辑英文标题和详情。已保存的西语、葡语标题与详情会原样保留。</p>
        {renderTitle("en","英文主标题（UP Family Name 参考）")}
        {!value.titles.en.trim()&&<p className="listing-fields-note">尚未填写英文主标题。未来使用 UP 自动生成模式刊登前须填写英文标题；现有工作稿仍可按原规则保存。</p>}
      </fieldset>
      <fieldset key="platform-auto-description" className="listing-editor-panel">
        <legend>英文商品详情</legend>
        {renderDescription("en")}
      </fieldset>
    </> : <fieldset key="localized-title-description" className="listing-editor-panel">
      <legend>多语言标题与描述</legend>
      <p className="listing-fields-note">自定义站点标题：分别编辑英文、西语和葡语；最终能否提交站点级标题取决于 CBT 账号与官方接口。</p>
      {languageTabs}
      {renderTitle(activeLanguage,selectedLanguage.full)}
      {renderDescription(activeLanguage)}
    </fieldset>}
    {copyMessage&&<p className="listing-fields-note" role="status">{copyMessage}</p>}
    {!chosenTitle&&<p className="listing-validation">至少需要一个语言标题，才能保存。</p>}
    {aiProduct&&<AICopyPanel product={aiProduct} value={value} saved={aiSaved} disabled={disabled} englishOnly={platformAuto} onAdoptPoints={points=>{
      if(value.bullet_points.some(text=>text.trim()) &&
        JSON.stringify(value.bullet_points)!==JSON.stringify(points) &&
        !window.confirm("采纳 AI 卖点会替换当前全部商品卖点，是否继续？"))return;
      set("bullet_points",points);
    }} onAdopt={(field,lang,text,sourceDigest)=>{
      if(platformAuto&&lang!=="en")return;
      if(field==="descriptions"){
        setLocalizedDescription(lang,text,sourceDigest);
        return;
      }
      if(lang==="en"&&value.category_id&&text!==value.titles.en.normalize("NFC")&&!window.confirm(
        "采纳新的英文标题会清空当前 CBT 类目及路径，但已填写属性会保留为历史参考。"
      ))return;
      setLocalizedTitle(lang,text);
    }}/>}
    <h4 className="listing-editor-section-title">基础信息</h4>
    <fieldset><legend>分类建议与基本属性</legend>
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
              onChange({...value, category_id: item.category_id,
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
              onChange({...value,category_id:event.target.value.trim().toUpperCase(),category_path:""});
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

    <fieldset className="listing-editor-plain" aria-label="采购成本与目标净回款">
      <div className="listing-field-grid">
      <label className="listing-field">采购成本（¥）
        <input value={legacyPurchase ? "" : value.purchase_price} disabled={disabled}
          placeholder={legacyPurchase ? "核实后输入人民币金额" : "人民币金额"}
          onChange={event=>onChange({...value,purchase_price:event.target.value,purchase_currency:"CNY"})}/>
      </label>
      <label className="listing-field">目标净回款（USD）<input disabled={disabled} value={value.target_net_proceeds_usd??""} inputMode="decimal" maxLength={21}
        onChange={e=>onChange({...value,target_net_proceeds_usd:e.target.value,pricing:{mode:"manual"}})} placeholder="自动值保存后计算"/></label>
      <div><span>{(value.pricing?.mode ?? (value.target_net_proceeds_usd ? "manual" : "auto"))==="auto"?"自动":"手动"} · {pricingReason(value.pricing?.reason)}</span>
        <button type="button" disabled={disabled} onClick={()=>onChange({...value,target_net_proceeds_usd:"",pricing:{mode:"auto",restore_auto:true}})}>恢复自动计算</button></div>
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

    <fieldset className="listing-editor-plain"><legend>重量与包装尺寸</legend>
      <small className="listing-fields-note">这里是包装数据的唯一输入入口。刊登准备时按当前 CBT 类目官方规则自动映射到 PACKAGE_WEIGHT / PACKAGE_LENGTH / PACKAGE_WIDTH / PACKAGE_HEIGHT；不需要在上方官方属性区重复填写。</small>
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
    <fieldset className="listing-editor-panel">
      <legend>商品卖点</legend>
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
      <ListingGalleryWall images={images} onChange={next=>set("images",next)} disabled={disabled}
        active={activeTab==="images"}/>
    </fieldset>
    </div>
    <div id="listing-variants-panel" className="listing-editor-tab-panel" role="tabpanel" hidden={activeTab !== "variants"}>
    <fieldset className="listing-editor-panel">
      <legend>变体 SKU</legend>
      <div className="listing-variant-toolbar">
        <strong>现有 {variants.length} 个变体</strong>
        <button type="button" disabled={disabled||variants.length>=100}
          onClick={()=>set("variants",[...variants,{seller_sku:"",variant_id:"",available_quantity:99,attributes:{},price:"",currency:"",image_urls:[],
            pricing:{mode:"auto"},purchase_cost_cny:"",target_net_proceeds_usd:"",category_attributes:[]}])}>
          + 添加变体
        </button>
      </div>
      {!activeRules&&variants.length>0&&<p className="listing-fields-note">先在基础信息中选择类目并读取官方规则。</p>}
      {activeRules&&childRules.length===0&&variants.length>0&&
        <p className="listing-fields-note">当前规则未返回可编辑的变体规格。</p>}
      {familyChildRules.length>0&&variants.length>0&&<details className="listing-variant-preview">
        <summary>
          <strong>规格组合预览</strong>
          <span>有效 {combinationValidCount} · 重复 {combinationDuplicateCount} · 待补全 {combinationIncompleteCount}</span>
        </summary>
        <div className="listing-variant-preview-list">
          {combinationRows.map((row,index)=><button type="button" className="listing-variant-preview-row"
            key={variants[index].variant_id||"draft-"+index} onClick={()=>focusVariant(index)}
            aria-label={"定位到 "+row.sku+" 变体"}>
            <span>{row.sku}</span>
            <strong>{row.combination}</strong>
            <em className={"listing-variant-preview-state "+row.status}>
              {row.status==="duplicate"?"重复":row.status==="complete"?"完整":"待补全"}
            </em>
            {row.status==="duplicate"&&row.duplicateOf&&<small>与 SKU {row.duplicateOf} 相同</small>}
          </button>)}
        </div>
        <p className="listing-fields-note">中文仅辅助阅读；提交以官方英文值或属性 ID 为准。</p>
      </details>}
      {childRules.some(hasChoices)&&<div className="listing-variant-rule-search">
        {childRules.filter(hasChoices).map(rule=><label className="listing-field" key={rule.id}>
          {bilingual(rule.name||rule.id)}{mandatory(rule)&&" · 必填"}
          <input aria-label={"搜索规格 "+rule.id} disabled={disabled} placeholder="英文 / 中文"
            value={specSearch[rule.id]??""} onChange={e=>setSpecSearch(old=>({...old,[rule.id]:e.target.value}))}/>
        </label>)}
      </div>}
      {variants.length>0&&<div className="listing-sku-column-actions" aria-label="SKU 列操作">
        <div><span>SKU 编码</span><button type="button" disabled={disabled} onClick={()=>{setReuseMode(null);openBatch("sku");}}>批量改编码</button></div>
        <div><span>来源价格</span></div>
        <div><span>采购成本（¥）</span></div>
        <div><span>目标净回款（USD）</span></div>
        <div><span>可售库存</span><button type="button" disabled={disabled} onClick={()=>{setReuseMode(null);openBatch("stock");}}>批量改库存</button></div>
        <div><span>图片</span><button type="button" disabled={disabled||variants.length<2||!variants.some(v=>v.image_urls.length>1)} onClick={()=>{closeBatch();setVariantImageIndex(null);beginReuse("bulk");}}>批量复用副图</button></div>
      </div>}
      {batch&&<section className="listing-sku-batch" aria-label={batch.kind==="sku"?"批量改编码":"批量改库存"}>
        <strong>{batch.kind==="sku"?"批量改编码":"批量改库存"}</strong>
        {!batchCurrent?<p role="status">SKU 已变化，请关闭后重新选择。</p>:<>
          {batch.kind==="sku"&&<label>方式<select disabled={disabled} value={batch.mode} onChange={e=>setBatch({...batch,mode:e.target.value as VariantSkuMode})}><option value="prefix">添加前缀</option><option value="suffix">添加后缀</option><option value="sequence">前缀 + 顺序编号（从1开始）</option></select></label>}
          <label>{batch.kind==="sku"?"编码内容":"库存"}<input aria-label="批量修改值" value={batch.raw} inputMode={batch.kind==="stock"?"numeric":"text"} maxLength={batch.kind==="stock"?10:120} disabled={disabled} onChange={e=>setBatch({...batch,raw:e.target.value})}/></label>
          <div className="listing-sku-batch-actions"><button type="button" disabled={disabled} onClick={()=>setBatch({...batch,targets:variants.map((_,i)=>i)})}>全选 SKU</button><button type="button" disabled={disabled} onClick={()=>setBatch({...batch,targets:[]})}>清空 SKU 选择</button><span>{batch.targets.length} / {variants.length}</span></div>
          <div className="listing-sku-batch-targets">{variants.map((_,i)=><label key={i}><input type="checkbox" aria-label={"批量选择变体 "+(i+1)} disabled={disabled} checked={batch.targets.includes(i)} onChange={e=>setBatch({...batch,targets:e.target.checked?[...batch.targets,i]:batch.targets.filter(x=>x!==i)})}/><span>{variantLabels[i]}</span></label>)}</div>
          {batchPlan?.error?<p role="status">{batchPlan.error}</p>:<div className="listing-sku-batch-targets" aria-label="批量修改预览">{batchPlan?.changes.length?batchPlan.changes.map(c=><div key={c.index}><span>{variantLabels[c.index]}</span><span>{c.before} → {c.after}</span></div>):<span>没有需要修改的值</span>}</div>}
        </>}
        <div className="listing-sku-batch-actions"><button type="button" onClick={closeBatch}>取消批量修改</button><button type="button" disabled={disabled||!batchCurrent||!batchPlan||!!batchPlan.error||!batchPlan.changes.length} onClick={()=>{if(disabled||!batchCurrent||!batchPlan||batchPlan.error||!batchPlan.changes.length)return;set("variants",batchPlan.next);closeBatch();}}>应用批量修改</button></div>
      </section>}
      {reuseMode==="bulk"&&reusePanel}
      {variantCards}
      {variants.length===0&&<p className="listing-fields-note">未采集到变体，可点击“添加变体”手动填写真实规格。</p>}
    </fieldset>
    </div>
  </section>;
}

export default memo(ListingFieldsEditor);
