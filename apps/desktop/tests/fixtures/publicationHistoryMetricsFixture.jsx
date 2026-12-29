import React from "react";
import {createRoot} from "react-dom/client";
import PublicationHistory from "../../src/PublicationHistory";
import {marketDetails} from "../../src/PublicationMarketDetails";
const realFetch=window.fetch.bind(window),methods=[];
let checks=0;
const check=(truth,msg)=>{if(!truth)throw Error(msg);checks++};
const wait=async(fn)=>{for(let i=0;i<180;i++){const v=fn();if(v)return v;await new Promise(r=>setTimeout(r,20));}throw Error("state missing: "+fn);};
const base={store_id:"store",store_name:"Synthetic",site_id:"MLB",logistic_type:"remote",scope_current:true,state:"success",product_revision:1,request_id:"r",product_id:"p",product_title:"Single",submitted_at:"2026-12-22T00:00:00Z"};
const exact={listing_id:"MLB1",sku:"red",cache_confirmed:true,price:"9999999999999999.12345678",currency_id:"BRL",available_quantity:"0",sold_quantity:"23",net_proceeds_usd:"15.001",thumbnail:"https://http2.mlstatic.com/example.jpg"};
const partial={listing_id:"MLB2",sku:"blue",cache_confirmed:false,price:"SECRET",net_proceeds_usd:"777.77"};
const records=[
  {...base,market_items:[exact]},
  {...base,request_id:"r2",product_title:"Family",market_items:[exact,partial]},
  {...base,request_id:"r3",product_title:"Old mapping",scope_current:false,market_items:[{...exact,sku:"foreign-private"}]},
  {...base,request_id:"r4",product_title:"No cache",market_items:[partial]},
  {...base,request_id:"r5",product_title:"Pending",main_image_url:"https://example.invalid/cover.jpg",state:"pending_verify",market_items:[{...exact,sku:"pending-private"}]},
  {...base,request_id:"r6",product_title:"Legacy API"},
];
async function run(){
  check(marketDetails(records[0])[0].price===exact.price,"decimal rounded");
  check(marketDetails(records[2]).length===0,"stale mapping disclosed");
  check(marketDetails(records[4]).length===0,"pending result treated as known");
  check(marketDetails({...base,market_items:[exact,exact]}).length===0,"duplicate identity");
  check(marketDetails({...base,market_items:[{...exact,listing_id:"MLM1"}]}).length===0,"foreign site");
  const invalid=marketDetails({...base,market_items:[{...exact,price:"25",currency_id:null,available_quantity:-1,net_proceeds_usd:"1e6",thumbnail:"https://evil.invalid/a.jpg"}]})[0];
  check(invalid.price===undefined&&invalid.available_quantity===undefined&&invalid.net_proceeds_usd===undefined&&invalid.thumbnail===undefined,"malformed data rendered");
  window.fetch=async(url,opt={})=>{
    const u=new URL(typeof url==="string"?url:url.url,location.href);
    if(u.pathname!=="/api/v1/products/publication-records")return realFetch(url,opt);
    methods.push(opt.method??"GET");
    return Response.json({records,more:false});
  };
  createRoot(document.querySelector("main")).render(<PublicationHistory open={()=>{throw Error("unexpected product navigation");}}/>);
  await wait(()=>document.querySelectorAll("tbody tr").length===6);
  const recordsUI=[...document.querySelectorAll("tbody > tr")];
  check(!document.querySelector(".history-market-item"),"details initially expanded");
  check(recordsUI[0].querySelector(".history-cover:not(.image-fallback),.history-cover.product-image-failure"),"verified SKU thumbnail fallback missing");
  check(recordsUI[4].querySelector(".history-cover:not(.image-fallback),.history-cover.product-image-failure"),"pending product cover missing");
  check(recordsUI[2].querySelector(".history-cover.image-fallback:not(.product-image-failure)") && recordsUI[5].querySelector(".history-cover.image-fallback:not(.product-image-failure)"),"old mapping or missing cover reused a listing");
  for(const row of recordsUI) row.querySelector("button[aria-expanded]").click();
  await wait(()=>document.querySelectorAll(".history-detail").length===6);
  const rows=recordsUI.map(row=>row.nextElementSibling);
  check(rows[0].textContent.includes("请求 ID") && rows[0].id===recordsUI[0].querySelector("[aria-controls]").getAttribute("aria-controls"),"request details misplaced");
  check(rows[0].textContent.includes("9999999999999999.12345678 BRL"),"price/precision missing");
  check(rows[0].textContent.includes("平台净回款（USD）")&&rows[0].textContent.includes("15.001 USD"),"net proceeds missing");
  check([...rows[0].querySelectorAll("dd")].map(x=>x.textContent).join("|")==="9999999999999999.12345678 BRL|0|23|15.001 USD","known zero or sold count lost");
  check(rows[0].querySelector("img")!==null||rows[0].textContent.includes("图片加载失败"),"existing image consumer did not render");
  check(!rows[2].textContent.includes("foreign-private")&&!rows[4].textContent.includes("pending-private"),"forbidden details exposed");
  check(rows[3].querySelectorAll("dd").length===4&&[...rows[3].querySelectorAll("dd")].every(x=>x.textContent==="未知"),"unknown cache appeared as data");
  check(rows[5].textContent.includes("线上商品资料：未核实"),"legacy response missing unknown state");
  await wait(()=>rows[1].querySelectorAll(".history-market-item").length===2);
  check(rows[1].textContent.includes("MLB1 · red")&&rows[1].textContent.includes("MLB2 · blue"),"SKU listing identities not distinct");
  check(!document.body.textContent.includes("777.77")&&!document.body.textContent.includes("SECRET"),"unverified cache leaked");
  recordsUI[1].querySelector("[aria-expanded]").click();
  await wait(()=>!rows[1].isConnected);
  check(rows[0].isConnected,"closing a row disturbed other requests");
}
try{await run();await realFetch("/history-result",{method:"POST",body:JSON.stringify({checks,methods})});}catch(e){await realFetch("/history-result",{method:"POST",body:JSON.stringify({checks,methods,error:String(e.stack??e)})});}

