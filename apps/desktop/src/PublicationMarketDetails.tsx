import { useState } from "react";
import { ProductImage } from "./ProductImage";

type HistoryItem = {
  listing_id:string; sku:string; cache_confirmed:boolean;
  thumbnail?:string; price?:string; currency_id?:string;
  available_quantity?:string; sold_quantity?:string; net_proceeds_usd?:string;
  listing_last_updated?:string;
};

function imageURL(raw:unknown):string|undefined{
  if(typeof raw!=="string"||raw.length>2048)return;
  try{
    const u=new URL(raw);
    if(u.protocol==="https:"&&!u.username&&!u.password&&!u.port&&
      (u.hostname==="mlstatic.com"||u.hostname.endsWith(".mlstatic.com")))return raw;
  }catch{/* an unknown image stays unknown */}
}
const decimal=(v:unknown)=>typeof v==="string"&&/^\d{1,16}(\.\d{1,8})?$/.test(v)?v:undefined;
const count=(v:unknown)=>typeof v==="string"&&/^(0|[1-9]\d{0,9})$/.test(v)&&Number(v)<=2147483647?v:undefined;
// The older API has no market_items field. Missing evidence is not zero,
// and historical success is never authority to display a foreign cache.
export function marketDetails(record:{site_id:string;state:string;scope_current:boolean;market_items?:unknown}):HistoryItem[]{
  if(record.state!=="success"||record.scope_current!==true||!Array.isArray(record.market_items)||record.market_items.length>100)return [];
  const result:HistoryItem[]=[],seen=new Set<string>();
  for(const item of record.market_items){
    if(!item||typeof item.listing_id!=="string"||!/^[A-Z]{3}[1-9][0-9]{0,29}$/.test(item.listing_id)||
      !item.listing_id.startsWith(record.site_id)||typeof item.sku!=="string"||!item.sku.trim()||item.sku.length>480||
      typeof item.cache_confirmed!=="boolean"||seen.has(item.listing_id))return [];
    seen.add(item.listing_id);
    const row:HistoryItem={listing_id:item.listing_id,sku:item.sku,cache_confirmed:item.cache_confirmed};
    if(row.cache_confirmed){
      const price=decimal(item.price);
      if(price!==undefined&&typeof item.currency_id==="string"&&/^[A-Z]{3}$/.test(item.currency_id)){
        row.price=price;row.currency_id=item.currency_id;
      }
      row.thumbnail=imageURL(item.thumbnail);
      row.available_quantity=count(item.available_quantity);row.sold_quantity=count(item.sold_quantity);
      row.net_proceeds_usd=decimal(item.net_proceeds_usd);
      if(typeof item.listing_last_updated==="string"&&item.listing_last_updated.length<=64&&Number.isFinite(Date.parse(item.listing_last_updated)))
        row.listing_last_updated=item.listing_last_updated;
    }
    result.push(row);
  }
  return result;
}
function MarketItem({item}:{item:HistoryItem}){
  const price=item.price===undefined?"未知":item.price+" "+item.currency_id;
  return <li className="history-market-item">
    <ProductImage src={item.thumbnail} alt={item.sku+" 线上商品图片"} className="history-market-thumb" placeholder={<span className="history-market-thumb history-market-placeholder">暂无图片</span>}/>
    <div>
      <strong>{item.listing_id} · {item.sku}</strong>
      <small>{item.cache_confirmed?"当前已同步缓存（非当次刊登快照、非实时）":"线上缓存未核实"}</small>
      <dl>
        <dt>售价</dt><dd>{price}</dd>
        <dt>库存</dt><dd>{item.available_quantity??"未知"}</dd>
        <dt>销量（平台返回）</dt><dd>{item.sold_quantity??"未知"}</dd>
        <dt>平台净回款（USD）</dt><dd>{item.net_proceeds_usd===undefined?"未知":item.net_proceeds_usd+" USD"}</dd>
      </dl>
      {item.listing_last_updated&&<small>平台资料时间：{new Date(item.listing_last_updated).toLocaleString()}</small>}
    </div>
  </li>;
}
export function PublicationMarketDetails({record}:{record:{site_id:string;state:string;scope_current:boolean;market_items?:unknown}}){
  const items=marketDetails(record);const [expanded,setExpanded]=useState(false);
  if(!items.length)return <small>线上商品资料：未核实</small>;
  const list = <><ul className="history-market-items">{items.map(item=><MarketItem key={item.listing_id} item={item}/>)}</ul>
    <small>净回款不是售价或实际利润。资料仅用于查看，不会重发或更新刊登。</small></>;
  return items.length===1?list:<details onToggle={e=>setExpanded(e.currentTarget.open)}>
    <summary>{items.length} 个已核实刊登身份 · 查看 SKU 资料</summary>{expanded&&list}
  </details>;
}
