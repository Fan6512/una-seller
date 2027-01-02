import {useEffect,useState} from "react";
import {Dialog} from "./uiInteractions";
import {Button} from "./ui";
import {getOrder,orderVariationText,type OrderLine,type OrderScope} from "./orders";
import {authLifetime} from "./auth";
import {copyVerifiedOrderImage,copyOrderText,trustedOrderImage,verifiedOriginalDimensions} from "./orderImageClipboard";

export type OrderProductSelection={orderId:string;scope:OrderScope;line:OrderLine};
function sameOrderLine(a:OrderLine,b:OrderLine){
  return a.item_id===b.item_id&&(a.variation_id??"")===(b.variation_id??"")&&
    (!a.element_id||a.element_id===b.element_id);
}
export default function OrderPurchaseProductDialog({selection,onClose,onNotice,onPurchase}:{
  onPurchase?:()=>void;
  selection:OrderProductSelection;onClose:()=>void;onNotice:(text:string)=>void
}){
  const [line,setLine]=useState<OrderLine|null>(null);
  const [loading,setLoading]=useState(true);
  const [error,setError]=useState("");
  const [notice,setNotice]=useState("");
  const [manualLink,setManualLink]=useState(false);
  const [picture,setPicture]=useState(0);
  useEffect(()=>{
    const controller=new AbortController();
    const signal=AbortSignal.any([controller.signal,authLifetime()]);
    void getOrder(selection.scope,selection.orderId,signal).then(record=>{
      if(signal.aborted)return;
      const matches=record.order_items.filter(item=>sameOrderLine(selection.line,item));
      if(record.order_id!==selection.orderId||matches.length!==1){setError("订单商品身份无法唯一核实，未读取资料。");return;}
      setLine(matches[0]);
    }).catch(()=>{if(!signal.aborted)setError("暂无法读取已保存的订单商品资料。");})
      .finally(()=>{if(!signal.aborted)setLoading(false);});
    return ()=>controller.abort();
  },[selection]);
  const product=line?.purchase_product;
  const pictures=product?.pictures?.filter(trustedOrderImage)??[];
  const image=pictures[picture]??(picture===0&&trustedOrderImage(line?.image_url)?line?.image_url:undefined);
  const copy=async(value:string|undefined)=>{
    if(!value)return;
    if(await copyOrderText(value))setNotice("已复制");else{if(value===line?.original_image_url)setManualLink(true);setNotice("复制失败，请手动选择文字。");}
  };
  const copyImage=async()=>{
    try{await copyVerifiedOrderImage(line?.original_image_url,line?.original_image_size);setNotice("已复制平台最大尺寸主图。");}
    catch{setManualLink(true);setNotice("无法核实或复制原图，请手动复制原图链接后打开；未使用缩略图。");}
  };
  return <div className="order-purchase-dialog-host"><Dialog open title="商品详情 · 采购资料"
    description={selection.orderId+" · "+selection.scope.site+" / "+selection.scope.logistic+" · 已保存的商品资料"}
    onRequestClose={onClose} onUnavailable={()=>{onNotice("当前环境无法打开商品详情浮窗。");onClose();}}
    onCloseFailure={()=>onNotice("商品详情窗口关闭失败，请重试。")}>
    {loading&&<p role="status">正在读取已保存的商品资料…</p>}
    {error&&<p role="alert">{error}</p>}
    {line&&<div className="order-purchase-details">
      <div>
        <div className="order-purchase-cover">{image?<img src={image} alt="商品图片" referrerPolicy="no-referrer"/>:<span>暂无已核实图片</span>}</div>
        {!!pictures.length&&<div className="order-purchase-pictures">{pictures.map((url,index)=><button key={index+":"+url} type="button" aria-pressed={picture===index}
          aria-label={"查看图片 "+(index+1)} onClick={()=>setPicture(index)}><img src={url} alt="" referrerPolicy="no-referrer"/></button>)}</div>}
        <div className="order-purchase-image-actions">
          <Button type="button" disabled={!trustedOrderImage(line.original_image_url)||!verifiedOriginalDimensions(line.original_image_size)} onClick={()=>void copyImage()}>复制原图</Button>
          <Button type="button" disabled={!trustedOrderImage(line.original_image_url)||!verifiedOriginalDimensions(line.original_image_size)} onClick={()=>void copy(line.original_image_url)}>复制原图链接</Button>
        </div>
        {manualLink&&trustedOrderImage(line.original_image_url)&&<input readOnly value={line.original_image_url} aria-label="手动复制原图链接" onFocus={event=>event.currentTarget.select()}/>}
        {(!line.original_image_url||!verifiedOriginalDimensions(line.original_image_size))&&<p className="order-purchase-muted">平台最大尺寸主图未核实；不会用缩略图代替复制。</p>}
      </div>
      <div>
        <h3>{product?.title||line.title||"商品标题未返回"}</h3>
        {product?.title&&product.title!==line.title&&<p className="order-purchase-muted">订单原标题：{line.title}</p>}
        <dl className="order-purchase-facts">
          <dt>刊登 ID</dt><dd>{line.item_id} <Button size="compact" onClick={()=>void copy(line.item_id)}>复制</Button></dd>
          <dt>SKU</dt><dd>{product?.sku||"未核实"} {product?.sku&&<Button size="compact" onClick={()=>void copy(product.sku)}>复制</Button>}</dd>
          <dt>订单规格</dt><dd>{orderVariationText(line)||"平台未返回规格"}</dd>
          <dt>购买数量</dt><dd>{line.quantity} 件</dd>
          <dt>商品类目</dt><dd>{product?.category_id||"未返回"}</dd>
          <dt>平台更新时间</dt><dd>{product?.last_updated||"未返回"}</dd>
        </dl>
        <h4>商品属性</h4>
        {product?.attributes?.length?<dl className="order-purchase-facts">{product.attributes.map((attr,i)=><div key={i}><dt>{attr.name}</dt><dd>{attr.value_name}</dd></div>)}</dl>:<p className="order-purchase-muted">已保存资料未返回商品属性。</p>}
        <h4>商品详情</h4><p className="order-purchase-description">{product?.description||"已保存资料未返回完整商品详情；未猜测或自动请求平台。"}</p>
        {!product&&<p role="status" className="order-purchase-muted">当前刊登缓存未能核实，仅展示订单事实。</p>}
      </div>
    </div>}
    {notice&&<p role="status">{notice}</p>}
    {line&&<div className="order-purchase-image-actions">
      <Button onClick={()=>void copy([product?.title||line.title,line.item_id,product?.sku,orderVariationText(line),line.quantity+" 件"].filter(Boolean).join("\n"))}>复制采购资料</Button>
      <Button disabled={!onPurchase} onClick={onPurchase}>关联整单采购</Button>
    </div>}
    <p className="order-purchase-muted">采购总价按整笔订单记录。打开表单不会下单或推送货代。</p>
  </Dialog></div>;
}
