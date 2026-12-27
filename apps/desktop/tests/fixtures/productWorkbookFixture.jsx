import React from "react";
import {createRoot} from "react-dom/client";
import {ZipReader,ZipWriter,BlobReader,BlobWriter,TextReader,TextWriter} from "@zip.js/zip.js/lib/zip-core-native.js";
import {readWorkbook,writeWorkbook} from "../../src/productWorkbookFile";
import {makeSheets,compareSheets,ownerMarker} from "../../src/productWorkbookModel";
import {ProductWorkbookAction} from "../../src/ProductWorkbookAction";
const realFetch=window.fetch.bind(window);
let checks=0;const writes=[];
const expect=(b,msg)=>{if(!b)throw Error(msg);++checks;};
const reject=async(fn,re)=>{let message="";try{await fn();}catch(e){message=e.message;}expect(re.test(message),"Expected "+re+" but received "+message);};
const owner="00000000-0000-4000-a000-000000000001",id="00000000-0000-4000-a000-000000000002",sku="d".repeat(32);
const p={id,revision:9,title:"铁架测试",product_number:"00042",description:"private source",variants:[],images:[{url:"https://private.example/fact.jpg"}],listing_fields:{titles:{en:"=literal",es:"",pt:""},descriptions:{en:"One\nTwo _x0041_ & < 5",pt:"",es:""},weight_g:"12",length_cm:"1.1234567890123456",variants:[{variant_id:sku,seller_sku:"000010",attributes:{Size:"L"},price:"9999999999999999.1234",currency:"BRL",available_quantity:0,purchase_cost_cny:"0.0300",image_urls:[]}]}};
const clone=x=>structuredClone(x);
const options={useWebWorkers:false,useCompressionStream:true};
async function repack(blob,edit){
  const rr=new ZipReader(new BlobReader(blob),options),files=new Map();
  for(const e of await rr.getEntries())files.set(e.filename,await e.getData(new TextWriter()));
  await rr.close();edit(files);const zw=new ZipWriter(new BlobWriter(),options);
  for(const [name,xml] of files)await zw.add(name,new TextReader(xml),{...options,level:6});
  return zw.close();
}
const wait=async(fn)=>{for(let i=0;i<180;i++){const v=fn();if(v)return v;await new Promise(r=>setTimeout(r,25));}throw Error("UI state missing: "+String(fn));};
const button=(s)=>Array.from(document.querySelectorAll("button")).find(e=>e.textContent===s);
async function run(){
  const scope=await ownerMarker(owner),sheets=makeSheets(scope,[p],"products");
  const blob=await writeWorkbook(sheets),read=await readWorkbook(blob);
  const other=await readWorkbook(await (await realFetch(new URL("./productWorkbook-openpyxl.xlsx",import.meta.url))).blob());
  const excel=await readWorkbook(await (await realFetch(new URL("./productWorkbook-excel16.xlsx",import.meta.url))).blob());
  const excelDiff=compareSheets(scope,[p],excel);
  expect(excelDiff.length===1&&excelDiff[0].field==="库存"&&excelDiff[0].after==="23","Excel 16 edited + saved");
  const otherDiff=compareSheets(scope,[p],other);
  expect(otherDiff.length===1&&otherDiff[0].field==="库存"&&otherDiff[0].after==="17","independent openpyxl producer");
  await reject(()=>makeSheets(scope,[{...p,archived:true}],"products"),/归档/);
  expect(JSON.stringify(sheets)===JSON.stringify(read),"Round trip lost exact decimals or literal text");
  expect(compareSheets(scope,[p],read).length===0,"unchanged");
  const edited=clone(read);edited[0].rows[1][6]="New name";edited[0].rows[1][9]="";edited[1].rows[1][7]="000011";edited[1].rows[1][11]="17";
  const result=compareSheets(scope,[p],edited);
  expect(result.length===3&&result.find(v=>v.field==="库存").before==="0","row changes");
  expect(result.find(v=>v.field==="卖家 SKU").before==="000010","SKU identity is not the visible SKU");
  const spec=clone(read);spec[1].rows[1][12]="XL";expect(compareSheets(scope,[p],spec)[0].field==="规格：Size","existing named spec");
  const v2={...p.listing_fields.variants[0],variant_id:"c".repeat(32),attributes:{Size:"XL"}};
  const multi={...p,listing_fields:{...p.listing_fields,variants:[...p.listing_fields.variants,v2]}};
  await reject(()=>compareSheets(scope,[multi],spec),/另一个 SKU 重复/);
  const alien={...p,id:owner,listing_fields:{variants:[{...v2,attributes:{Color:"blue"}}]}};
  const missing=makeSheets(scope,[p,alien],"sku");const color=missing[0].rows[0].indexOf("规格：Color");
  missing[0].rows[1][color]="red";await reject(()=>compareSheets(scope,[p,alien],missing),/不存在的规格/);
  expect(!JSON.stringify(read).includes("private.example"),"private images exported");
  expect(read[0].rows[1][4]==="00042","display code lost leading zeros");
  const skuOnly=makeSheets(scope,[p],"sku");const sv=await readWorkbook(await writeWorkbook(skuOnly));expect(sv.length===1&&sv[0].name==="SKU","SKU-only export");
  await reject(()=>compareSheets("b".repeat(64),[p],edited),/账号/);
  await reject(()=>compareSheets(scope,[{...p,revision:10}],edited),/版本/);
  await reject(()=>compareSheets(scope,[{...p,id:owner}],edited),/范围/);
  const duplicate=clone(edited);duplicate[1].rows.push(duplicate[1].rows[1]);await reject(()=>compareSheets(scope,[p],duplicate),/重复/);
  const unknown=clone(edited);unknown[1].rows[1][2]="e".repeat(32);await reject(()=>compareSheets(scope,[p],unknown),/范围/);
  const readonly=clone(edited);readonly[0].rows[1][4]="42";await reject(()=>compareSheets(scope,[p],readonly),/只读/);
  const precision=clone(edited);precision[0].rows[1][13]="10000.0000000000000001";await reject(()=>compareSheets(scope,[p],precision),/范围/);
  const blank=clone(read);blank[0].rows[1][6]="  ";blank[1].rows.splice(1);expect(!compareSheets(scope,[p],blank).length,"blank overwrote or absent row deleted");
  await reject(()=>makeSheets(scope,[{...p,listing_fields:{variants:[{...p.listing_fields.variants[0],variant_id:""}]}}],"products"),/稳定/);
  const sheet="xl/worksheets/sheet1.xml",bookrels="xl/_rels/workbook.xml.rels";
  for(const [msg,edit,re] of [
    ["formula",f=>f.set(sheet,f.get(sheet).replace(/<c r="G2"[^>]*>[\s\S]*?<\/c>/,'<c r="G2"><f>2+2</f><v>4</v></c>')),/公式/],
    ["macro",f=>f.set("xl/vbaProject.bin","unused"),/宏/],
    ["external",f=>f.set(bookrels,f.get(bookrels).replace('Target="styles.xml"','TargetMode="External" Target="https://example.invalid/"')),/外部/],
    ["DTD",f=>f.set(sheet,f.get(sheet).replace("<worksheet","<!DOCTYPE sheet><worksheet")),/DTD/],
    ["typed SKU",f=>f.set("xl/worksheets/sheet2.xml",f.get("xl/worksheets/sheet2.xml").replace(/<c r="H2"[^>]*>[\s\S]*?<\/c>/,'<c r="H2"><v>10</v></c>')),/文本/],
    ["row bounds",f=>f.set(sheet,f.get(sheet).replace('row r="2"','row r="90000"')),/行号/],
  ]){await reject(async()=>readWorkbook(await repack(blob,edit)),re);void msg;}
  const shared=await repack(blob,f=>{
    f.set(sheet,f.get(sheet).replace(/<c r="G2"[^>]*>[\s\S]*?<\/c>/,'<c r="G2" t="s"><v>0</v></c>'));
    f.set("xl/sharedStrings.xml",'<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Revised</t></si></sst>');
    f.set(bookrels,f.get(bookrels).replace("</Relationships>",'<Relationship Id="shared" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/></Relationships>'));
    f.set("[Content_Types].xml",f.get("[Content_Types].xml").replace("</Types>",'<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/></Types>'));
  });
  expect(compareSheets(scope,[p],await readWorkbook(shared))[0].after==="Revised","deflate/shared strings resave");
  await reject(()=>readWorkbook(new Blob([new Uint8Array(3*1024*1024+1)])),/3 MiB/);
  const tooMany=new Uint8Array(await blob.arrayBuffer());new DataView(tooMany.buffer).setUint16(tooMany.length-12,60000,true);
  await reject(()=>readWorkbook(new Blob([tooMany])),/条目/);
  let details=0,lists=0;
  window.fetch=async(url,opt={})=>{
    const u=new URL(typeof url==="string"?url:url.url,location.href);
    if(!u.pathname.startsWith("/api/"))return realFetch(url,opt);
    if(opt.method!=="GET"){writes.push(opt.method);throw Error("unexpected write");}
    if(u.pathname==="/api/v1/products"){lists++;return Response.json({items:[p],total:1});}
    if(u.pathname==="/api/v1/products/"+id){details++;return Response.json(p);}
    throw Error("unexpected read");
  };
  createRoot(document.querySelector("main")).render(<ProductWorkbookAction accountId={owner} disabled={false}/>);
  (await wait(()=>button("Excel 工作簿"))).click();
  (await wait(()=>button("查找"))).click();(await wait(()=>document.querySelector('input[type="checkbox"]'))).click();
  (await wait(()=>button("生成 Excel")&&!button("生成 Excel").disabled&&button("生成 Excel"))).click();
  const a=await wait(()=>document.querySelector('a[download]'));expect(a.href.startsWith("blob:"),"No download target");
  const dt=new DataTransfer();dt.items.add(new File([shared],"edited.xlsx"));
  const input=document.querySelector('input[type="file"]');input.files=dt.files;input.dispatchEvent(new Event("change",{bubbles:true}));
  (await wait(()=>!button("比较已保存版本").disabled&&button("比较已保存版本"))).click();
  await wait(()=>document.querySelector('section[aria-label="差异结果"]'));
  expect(document.querySelector('section[aria-label="差异结果"]').textContent.includes("Revised"),"UI didn't display exact change");
  expect(lists===1&&details===2&&!writes.length,"unexpected network calls");expect(JSON.stringify(p).includes("fact.jpg"),"source mutated");
}
try{await run();await realFetch("/workbook-result",{method:"POST",body:JSON.stringify({checks,writes})});}
catch(e){await realFetch("/workbook-result",{method:"POST",body:JSON.stringify({checks,writes,error:String(e.stack??e)})});}
