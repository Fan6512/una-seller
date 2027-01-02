// Current server slots are authoritative; presentation URLs never enter edit payloads.
export type CopyImageSlot={
  variant_key:string;position:number;state:"pending"|"ready"|"failed";
  asset_id:string|null;error_code:string;attempts:number;can_retry:boolean;
};
export type CopyImageState={
  revision:number;slots:CopyImageSlot[];source_review:unknown;
  review_confirmed:boolean;local_ready:boolean;publication_blocked:boolean|null;reasons:string[];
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
    (value.publication_blocked!==null&&typeof value.publication_blocked!=="boolean"))throw new Error("图片槽位响应无法核实");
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
  const positions=new Map(imageGroup(state,key).map(s=>[s.position,s]));
  const assets=new Set(state.slots.filter(s=>s.state==="ready"&&s.asset_id).map(s=>s.asset_id));
  const used=new Set<number>();
  const usedAssets=new Set<string>();
  if(choices.length>(key?30:60))throw new Error("图片数量超过限制");
  for(const choice of choices){
    let assetId:string|null;
    if("position" in choice){
      const slot=positions.get(choice.position);
      if(!slot||used.has(choice.position))throw new Error("图片位置已变化");
      used.add(choice.position);
      assetId=slot.asset_id;
    }else{
      if(!assets.has(choice.asset_id))throw new Error("图片资产尚未就绪");
      assetId=choice.asset_id;
    }
    if(assetId){
      const identity=assetId.toLowerCase();
      if(usedAssets.has(identity))throw new Error("同一图片组不能重复使用同一资产");
      usedAssets.add(identity);
    }
  }
  return {expected_revision:state.revision,action:"set_group",variant_key:key,slots:choices};
}
// Keep the first occurrence, preserve pending/failed slots and order.
export function uniqueImagePositions(slots:readonly CopyImageSlot[]){
  const used=new Set<string>();
  return slots.filter(slot=>{
    if(!slot.asset_id)return true;
    const id=slot.asset_id.toLowerCase();
    if(used.has(id))return false;
    used.add(id);
    return true;
  }).map(slot=>slot.position);
}
export function imageReasonLabel(reason:string){
  const labels:Record<string,string>={invalid_fields:"商品字段不符合要求",copy_missing:"缺少有效英文标题或详情",
    category_missing:"缺少类目",package_missing:"缺少包装重量或尺寸",sku_price_or_stock_missing:"SKU、库存或目标净回款待补全",
    image_too_large:"单张刊登图片超过 10 MB，请替换原图",images_not_ready:"图片或主图组尚未就绪",source_review_required:"来源资料需核实"};
  return labels[reason]??"存在尚未识别的核实项";
}
