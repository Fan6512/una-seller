// Current server slots are authoritative; presentation URLs never enter edit payloads.
export type CopyImageSlot={
  variant_key:string;position:number;state:"pending"|"ready"|"failed";
  asset_id:string|null;error_code:string;attempts:number;can_retry:boolean;
};
export type CopyImageState={
  revision:number;slots:CopyImageSlot[];source_review:unknown;
  review_confirmed:boolean;local_ready:boolean;publication_blocked:boolean;reasons:string[];
};
export type CopyImageSelection={position:number}|{asset_id:string};
export type CopyImageEdit=
  |{expected_revision:number;action:"set_group";variant_key:string;slots:CopyImageSelection[]}
  |{expected_revision:number;action:"retry";variant_key:string;position:number}
  |{expected_revision:number;action:"confirm_review";variant_key:""};
export function validateCopyImageState(input:unknown):CopyImageState{
  const value=input as CopyImageState;
  if(!value||!Number.isSafeInteger(value.revision)||value.revision<1||
    !Array.isArray(value.slots)||!Array.isArray(value.reasons)||!value.reasons.every(r=>typeof r==="string")||
    typeof value.review_confirmed!=="boolean"||typeof value.local_ready!=="boolean"||
    typeof value.publication_blocked!=="boolean")throw new Error("图片槽位响应无法核实");
  const coordinates=new Set<string>();
  for(const slot of value.slots){
    if(!slot||typeof slot.variant_key!=="string"||!Number.isSafeInteger(slot.position)||slot.position<0||
      slot.position>=(slot.variant_key?30:60)||!["pending","ready","failed"].includes(slot.state)||
      typeof slot.error_code!=="string"||!Number.isSafeInteger(slot.attempts)||slot.attempts<0||
      typeof slot.can_retry!=="boolean"||(slot.asset_id!==null&&typeof slot.asset_id!=="string")||
      (slot.state==="ready"&&!slot.asset_id))throw new Error("图片槽位响应无法核实");
    const key=JSON.stringify([slot.variant_key,slot.position]);
    if(coordinates.has(key))throw new Error("图片槽位重复");
    coordinates.add(key);
  }
  return value;
}
export function imageGroup(state:CopyImageState,key:string){
  return state.slots.filter(s=>s.variant_key===key).sort((a,b)=>a.position-b.position);
}
export function imageGroupEdit(state:CopyImageState,key:string,choices:CopyImageSelection[]):CopyImageEdit{
  const positions=new Set(imageGroup(state,key).map(s=>s.position));
  const assets=new Set(state.slots.filter(s=>s.state==="ready"&&s.asset_id).map(s=>s.asset_id));
  const used=new Set<number>();
  if(choices.length>(key?30:60))throw new Error("图片数量超过限制");
  for(const choice of choices){
    if("position" in choice){
      if(!positions.has(choice.position)||used.has(choice.position))throw new Error("图片位置已变化");
      used.add(choice.position);
    }else if(!assets.has(choice.asset_id))throw new Error("图片资产尚未就绪");
  }
  return {expected_revision:state.revision,action:"set_group",variant_key:key,slots:choices};
}
export function imageReasonLabel(reason:string){
  const labels:Record<string,string>={invalid_fields:"商品字段不符合要求",copy_missing:"缺少有效英文标题或详情",
    category_missing:"缺少类目",package_missing:"缺少包装重量或尺寸",sku_price_or_stock_missing:"SKU、库存或目标净回款待补全",
    images_not_ready:"图片或主图组尚未就绪",source_review_required:"来源资料需核实"};
  return labels[reason]??"存在尚未识别的核实项";
}
