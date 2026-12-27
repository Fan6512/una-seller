import React from "react";
import OwnProductsPage from "/src/OwnProductsPage.tsx";

// Same actual React/Vite/Chrome fixture as publication history. Never fetch a real API.
export async function exerciseProductTrash({root,wait,assert,button,flushSync}) {
  let archived=false,revision=1;
  const writes=[];
  const id="ef6581c7-4616-4330-8610-667df9802035";
  const row=()=>({id,product_number:"9007199254740993",archived,revision,title:"Cleaner 200ml",source_title:"Cleaner",
    source_platform:"example",source_site:"MLB",source_url:"",notes:"preserve",description:"",bullet_points:[],price:null,currency:null,main_image_url:null,images:[],variants:[],listing_fields:{},
    created_at:"2026-01-01T00:00:00Z",updated_at:"2026-01-01T00:00:00Z"});
  window.fetch=async(url,options={})=>{
    const u=new URL(url,location.href);
    if(u.pathname==="/api/v1/products" && options.method==="GET"){
      const visible=(u.searchParams.get("view")==="trash")===archived;
      return Response.json({items:visible?[row()]:[],total:visible?1:0});
    }
    if(u.pathname==="/api/v1/products/"+id && options.method==="GET")return Response.json(row());
    if(u.pathname==="/api/v1/products/lifecycle" && options.method==="POST"){
      const b=JSON.parse(options.body);
      assert(b.products.length===1&&b.products[0].id===id&&b.products[0].expected_revision===revision,"wrong product or revision");
      writes.push(b.action);archived=b.action==="archive";revision++;return Response.json({changed:1});
    }
    throw Error("unexpected product test request: "+u.pathname);
  };
  flushSync(()=>root.render(React.createElement(OwnProductsPage,{onRegisterSave:()=>{},onRequestLeave:f=>f()})));
  const tile=()=>document.querySelector('[aria-label="打开产品箱商品 Cleaner 200ml"]');
  await wait(()=>tile(),"active product tile missing");
  assert(document.body.textContent.includes("产品编号 9007199254740993"),"missing number");
  let confirm=false;window.confirm=()=>confirm;
  flushSync(()=>document.querySelector('[aria-label="选择 Cleaner 200ml"]').click());
  await wait(()=>button("移入回收站（1）"),"no batch archive action");
  flushSync(()=>button("移入回收站（1）").click());
  assert(writes.length===0,"cancelled archive wrote a product");
  confirm=true;flushSync(()=>button("移入回收站（1）").click());
  await wait(()=>!tile()&&document.body.textContent.includes("已移入回收站：1 件"),"archive failed");
  const view=[...document.querySelectorAll("select")].find(s=>Array.from(s.options).some(o=>o.value==="trash"));
  flushSync(()=>{view.value="trash";view.dispatchEvent(new Event("change",{bubbles:true}))});
  await wait(()=>tile(),"trash row missing");
  flushSync(()=>tile().click());
  await wait(()=>button("恢复原商品"),"archive detail editable or unavailable");
  assert(!button("准备刊登"),"archive exposed publish action");
  flushSync(()=>button("恢复原商品").click());
  await wait(()=>!tile()&&document.body.textContent.includes("已恢复：1 件"),"restore failed");
  assert(!archived && writes.join(",")==="archive,restore","unexpected repeated or missing write");
}
