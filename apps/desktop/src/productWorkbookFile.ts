import { ZipReader, ZipWriter, BlobReader, BlobWriter, TextReader } from "@zip.js/zip.js/lib/zip-core-native.js";
import { hiddenColumns, limits, type Sheet } from "./productWorkbookModel";

// Read a constrained, passive spreadsheet, never an executable Office document.
// This is not an XLSX renderer: no calculation, URL resolution, embedded images or file extraction.
const M="http://schemas.openxmlformats.org/spreadsheetml/2006/main";
const R="http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const P="http://schemas.openxmlformats.org/package/2006/relationships";
const CT="http://schemas.openxmlformats.org/package/2006/content-types";
const prefix="application/vnd.openxmlformats-officedocument.spreadsheetml.";
const mime="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
const options={useWebWorkers:false,useCompressionStream:true};
const fail=(s:string):never=>{throw Error(s);};
const literal=(s:string)=>s.replace(/_(?=x[\da-f]{4}_)/gi,"_x005F_").replaceAll("&","&amp;").replaceAll("<","&lt;").replaceAll(">","&gt;").replaceAll("\r","&#13;");
const col=(n:number)=>String.fromCharCode(65+n); // schema never exceeds Z
export async function writeWorkbook(sheets:Sheet[]):Promise<Blob>{
  const writer=new ZipWriter(new BlobWriter(mime),{...options,level:0});
  const add=(path:string,xml:string)=>writer.add(path,new TextReader('<?xml version="1.0" encoding="UTF-8" standalone="yes"?>'+xml),{...options,level:0});
  const rel=(id:string,t:string,path:string)=>'<Relationship Id="'+id+'" Type="'+R+'/'+t+'" Target="'+path+'"/>';
  await add("_rels/.rels",'<Relationships xmlns="'+P+'">'+rel("rId1","officeDocument","xl/workbook.xml")+'</Relationships>');
  await add("xl/workbook.xml",'<workbook xmlns="'+M+'" xmlns:r="'+R+'"><sheets>'+sheets.map((s,i)=>'<sheet name="'+s.name+'" sheetId="'+(i+1)+'" r:id="rId'+(i+1)+'"/>').join("")+'</sheets></workbook>');
  await add("xl/_rels/workbook.xml.rels",'<Relationships xmlns="'+P+'">'+sheets.map((_,i)=>rel("rId"+(i+1),"worksheet","worksheets/sheet"+(i+1)+".xml")).join("")+rel("styles","styles","styles.xml")+'</Relationships>');
  const over=(path:string,t:string)=>'<Override PartName="/'+path+'" ContentType="'+prefix+t+'+xml"/>';
  await add("[Content_Types].xml",'<Types xmlns="'+CT+'"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>'+over("xl/workbook.xml","sheet.main")+over("xl/styles.xml","styles")+sheets.map((_,i)=>over("xl/worksheets/sheet"+(i+1)+".xml","worksheet")).join("")+'</Types>');
  await add("xl/styles.xml",'<styleSheet xmlns="'+M+'"><fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>');
  for(const [i,{rows}] of sheets.entries()){
    const xml='<worksheet xmlns="'+M+'"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols><col min="1" max="'+hiddenColumns+'" width="16" hidden="1" customWidth="1"/><col min="'+(hiddenColumns+1)+'" max="'+rows[0].length+'" width="24" style="1" customWidth="1"/></cols><sheetData>'+rows.map((r,y)=>'<row r="'+(y+1)+'">'+r.map((s,x)=>'<c r="'+col(x)+(y+1)+'" s="1" t="inlineStr"><is><t xml:space="preserve">'+literal(s)+'</t></is></c>').join("")+'</row>').join("")+'</sheetData></worksheet>';
    if(new TextEncoder().encode(xml).length>limits.part)fail("表格超出大小限制，请分批导出。");
    await add("xl/worksheets/sheet"+(i+1)+".xml",xml);
  }
  const file=await writer.close();
  if(file.size>limits.file)fail("文件过大，请减少选定商品。");
  return file;
}
const allowed=/^(?:\[Content_Types\]\.xml|_rels\/\.rels|docProps\/(?:app|core)\.xml|xl\/(?:workbook|sharedStrings|styles)\.xml|xl\/_rels\/workbook\.xml\.rels|xl\/theme\/theme1\.xml|xl\/worksheets\/sheet[12]\.xml|xl\/worksheets\/_rels\/sheet[12]\.xml\.rels|xl\/printerSettings\/printerSettings[12]\.bin)$/;
function xml(s:string,path:string){
  if(/<!\s*(?:DOCTYPE|ENTITY)|<\?(?!xml\s)/i.test(s))fail("不接受 DTD、实体或处理指令。");

  const doc=new DOMParser().parseFromString(s,"application/xml");
  if(doc.getElementsByTagNameNS("*","parsererror").length)fail("工作簿 XML 无效。");
  for(const e of doc.getElementsByTagName("*")){
    // Excel 16 adds style names and a save-directory hint even to a plain workbook.
    // Permit only these exact passive shapes; never retain or dereference their values.
    if(e.localName==="extLst"){
      if(path!=="xl/styles.xml"||e.parentElement!==doc.documentElement||!Array.from(e.children).every(x=>{
        const child=x.firstElementChild;
        return x.namespaceURI===M&&x.localName==="ext"&&x.children.length===1&&!!child&&!child.children.length&&
          ((child.localName==="slicerStyles"&&child.namespaceURI==="http://schemas.microsoft.com/office/spreadsheetml/2009/9/main")||
           (child.localName==="timelineStyles"&&child.namespaceURI==="http://schemas.microsoft.com/office/spreadsheetml/2010/11/main"));
      }))fail("不支持的扩展对象。");
    }
    if(e.localName==="AlternateContent"){
      const choice=e.firstElementChild,hint=choice?.firstElementChild;
      if(path!=="xl/workbook.xml"||e.parentElement!==doc.documentElement||e.namespaceURI!=="http://schemas.openxmlformats.org/markup-compatibility/2006"||
        e.children.length!==1||choice?.localName!=="Choice"||choice.namespaceURI!==e.namespaceURI||choice.children.length!==1||
        hint?.localName!=="absPath"||hint.namespaceURI!=="http://schemas.microsoft.com/office/spreadsheetml/2010/11/ac"||hint.children.length)fail("不支持的备用内容。");
    }
    if(/^(?:f|formula\d*|definedName|hyperlink|externalReference|oleObject|control|legacyDrawing|drawing|conditionalFormatting|dataValidation)$/i.test(e.localName)
      ||e.getAttribute("TargetMode")?.toLowerCase()==="external")fail("不接受公式、超链接、外部目标或扩展对象。");
  }
  return doc.documentElement;
}
const kids=(n:Element,tag:string,ns=M)=>Array.from(n.children).filter(e=>e.localName===tag&&e.namespaceURI===ns);
function one(n:Element,tag:string,ns=M) {const es=kids(n,tag,ns); if(es.length!==1)fail("工作簿结构不明确："+tag);return es[0];}
function root(parts:Map<string,Element>,path:string,name:string,ns:string=M){
  const e=parts.get(path);if(!e||e.namespaceURI!==ns||e.localName!==name)throw Error("工作簿缺少有效的 "+name+"。");return e;
}
function relations(e:Element,workbook:boolean){
  const used=new Map<string,{kind:string;path:string}>(); const targets=new Set<string>();
  for(const r of e.children){
    const id=r.getAttribute("Id")??"",type=r.getAttribute("Type")??"";
    let target=r.getAttribute("Target")??"";
    if(r.namespaceURI!==P||r.localName!=="Relationship"||!id||used.has(id)||r.hasAttribute("TargetMode")||/[:%\\#?]/.test(target)||target.includes(".."))fail("不接受外部或不明确的工作簿关系。");
    if(target.startsWith("/"))target=target.slice(1);else if(workbook)target="xl/"+target;
    const kind=type.slice(type.lastIndexOf("/")+1);
    const exact:Record<string,string>={officeDocument:"xl/workbook.xml",worksheet:"",sharedStrings:"xl/sharedStrings.xml",styles:"xl/styles.xml",theme:"xl/theme/theme1.xml", "core-properties":"docProps/core.xml","extended-properties":"docProps/app.xml"};
    const expected=kind==="core-properties"?"http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties":R+"/"+kind;
    if(type!==expected||!(workbook?["worksheet","sharedStrings","styles","theme"]:["officeDocument","core-properties","extended-properties"]).includes(kind)
      ||(kind==="worksheet"?!/^xl\/worksheets\/sheet[12]\.xml$/.test(target):target!==exact[kind])||targets.has(target))fail("不支持此工作簿关系。");
    used.set(id,{kind,path:target});targets.add(target);
  }
  return used;
}
// Strict passive cell shapes; do not concatenate content of hidden/malformed nested elements.
const isTag=(e:Element,tag:string)=>e.namespaceURI===M&&e.localName===tag;
function elementChildren(node:Element){
  if(Array.from(node.childNodes).some(n=>n.nodeType!==Node.ELEMENT_NODE&&
    !(n.nodeType===Node.TEXT_NODE&&!n.textContent!.trim())))fail("单元格结构不明确。");
  return Array.from(node.children);
}
function textOnly(node:Element){
  if(Array.from(node.childNodes).some(n=>n.nodeType!==Node.TEXT_NODE&&n.nodeType!==Node.CDATA_SECTION_NODE))fail("单元格必须为纯文本。");
  return node.textContent??"";
}
function onlyValue(node:Element,tag:string){
  const c=elementChildren(node);
  if(c.length!==1||!isTag(c[0],tag))fail("单元格结构不明确。");
  return c[0];
}
function cellString(node:Element){
  const children=elementChildren(node);let v:string;
  // Decode each XML text value, not the concatenated formatting runs: an
  // ordinary literal can straddle multiple runs without being an escape.
  const decoded=(t:Element)=>textOnly(t).replace(/_x([0-9a-f]{4})_/gi,(_,hex:string)=>String.fromCharCode(parseInt(hex,16)));
  if(children.length===1&&isTag(children[0],"t"))v=decoded(children[0]);
  else if(children.length&&children.every(r=>isTag(r,"r")))v=children.map(r=>{
    const items=elementChildren(r),t=items[items.length-1];
    if(!t||!isTag(t,"t")||!(items.length===1||(items.length===2&&isTag(items[0],"rPr"))))fail("不支持此富文本格式。");
    return decoded(t);
  }).join("");
  else throw Error("不支持此文本格式。");
  if(v.length>32767||/[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\uFFFE\uFFFF\p{Surrogate}]/u.test(v))fail("单元格文本超长或含不可见控制字符。");
  return v;
}
function index(raw:string|null,fallback=0):number{
  if(raw===null)return fallback;
  if(!/^(?:0|[1-9]\d{0,7})$/.test(raw))fail("工作簿样式索引不正确。");
  return Number(raw);
}
// Only ordinary built-in number/text formats. Do not guess at user-defined display
// formats or interpret date serials, percent fractions, scientific notation or currency.
function numericStyles(styles?:Element){
  const safe=new Set([0,1,2,3,4,49]);if(!styles)return [true];
  const custom=kids(styles,"numFmts"),declared=new Set<number>();
  if(custom.length>1)fail("工作簿数字格式不明确。");
  for(const f of custom[0]?.children??[]){
    const id=index(f.getAttribute("numFmtId"),-1);
    if(!isTag(f,"numFmt")||id<164||declared.has(id))fail("重复或冲突的数字格式。");
    declared.add(id);
  }
  function ordinary(xf:Element){return isTag(xf,"xf")&&safe.has(index(xf.getAttribute("numFmtId"),-1));}
  const base=kids(styles,"cellStyleXfs");
  if(base.length>1)fail("工作簿样式不明确。");
  const baseEntries=Array.from(base[0]?.children??[]),cells=Array.from(one(styles,"cellXfs").children);
  if(baseEntries.length>4096||!cells.length||cells.length>4096||[...baseEntries,...cells].some(x=>!isTag(x,"xf")))fail("工作簿样式无效或超限。");
  const baseStyles=baseEntries.map(ordinary);
  return cells.map(xf=>{
    const parent=index(xf.getAttribute("xfId"),-1);
    return ordinary(xf)&&(parent===-1||baseStyles[parent]===true);
  });
}
function unpackRows(sheet:Element,strings:string[],name:string,safeStyles:boolean[]):string[][]{
  const data=one(sheet,"sheetData"),rows:string[][]=[];let previous=0;
  // A workbook may also apply formatting at column/row level. If an edited
  // numeric cell lacks explicit style information, do not silently ignore it.
  const columns=new Map<number,number>();
  const cols=kids(sheet,"cols");
  if(cols.length>1)fail("工作簿列样式不明确。");
  for(const c of cols[0]?.children??[]){
    const low=index(c.getAttribute("min"),-1),high=index(c.getAttribute("max"),-1),style=index(c.getAttribute("style"));
    if(!isTag(c,"col")||low<1||high<low||high>16384)fail("工作簿列样式无效。");
    if(c.hasAttribute("style"))for(let x=low;x<=Math.min(high,24);x++){
      if(columns.has(x-1))fail("工作簿列样式重叠。");
      columns.set(x-1,style);
    }
  }
  for(const row of data.children){
    const y=Number(row.getAttribute("r"));
    if(row.namespaceURI!==M||row.localName!=="row"||!Number.isInteger(y)||y<=previous||y>limits.rows+1)fail("工作表行号重复或超限。");
    previous=y;const cells:string[]=[];
    for(const c of row.children){
      const m=/^([A-X])([1-9][0-9]{0,3})$/.exec(c.getAttribute("r")??"");
      if(c.namespaceURI!==M||c.localName!=="c"||!m||Number(m[2])!==y)throw Error("单元格坐标不正确。");
      const x=m[1].charCodeAt(0)-65;
      if(cells[x]!==undefined)fail("单元格重复。");
      const t=c.getAttribute("t")??"n";let val="";
      if(t==="inlineStr")val=cellString(onlyValue(c,"is"));
      else if(t==="s"){
        const raw=textOnly(onlyValue(c,"v"));if(!/^(?:0|[1-9]\d{0,5})$/.test(raw)||Number(raw)>=strings.length)fail("共享字符串索引不正确。");val=strings[Number(raw)];
      }else if(t==="n"){
        if(elementChildren(c).length){
          const raw=textOnly(onlyValue(c,"v"));
          const active=[index(c.getAttribute("s"))];
          if(!c.hasAttribute("s")){
            if(columns.has(x))active.push(columns.get(x)!);
            if(row.hasAttribute("s"))active.push(index(row.getAttribute("s")));
          }
          if(active.some(s=>safeStyles[s]!==true))fail("不接受日期、百分比、科学计数或其他非普通数字格式。");
          // Excel numeric storage can silently round amounts or strip identifiers' leading zeroes.
          // Require text in identity/label/SKU cells. Numeric business values only if not rounded/scientific.
          const numeric=(name==="商品"?x>=12:[8,10,11].includes(x));
          if(!numeric||!/^\d{1,15}(?:\.\d{1,15})?$/.test(raw)||raw.replace(".","").length>15)fail("编号及高精度数字须为文本；请使用导出的模板。");
          val=raw;
        }
      }else fail("不接受公式结果、错误值或其他单元格类型。");
      cells[x]=val;
    }
    if(cells.some(v=>v!==""))rows[y-1]=Array.from(cells,v=>v??"");
  }
  return Array.from(rows,r=>r??[]);
}
function checkExtraFields(bytes:Uint8Array){
  const view=new DataView(bytes.buffer,bytes.byteOffset,bytes.byteLength);
  for(let i=0;i<bytes.length;){
    if(i+4>bytes.length)fail("ZIP 扩展字段无效。");
    if(view.getUint16(i,true)===1)fail("不支持 ZIP64 工作簿条目。");
    i+=4+view.getUint16(i+2,true);
    if(i>bytes.length)fail("ZIP 扩展字段无效。");
  }
}
export async function readWorkbook(file:Blob,signal?:AbortSignal):Promise<Sheet[]> {
  if(!file.size||file.size>limits.file)fail("请选择不超过 3 MiB 的 .xlsx 文件。");
  // Small, single-volume standard ZIP only. Bound the directory count before the ZIP
  // library can allocate metadata (including an untrusted ZIP64 count).
  if(file.size<22)fail("ZIP 文件不完整。");
  const footer=new DataView(await file.slice(-22).arrayBuffer()),entries=footer.getUint16(10,true);
  if(footer.getUint32(0,true)!==0x06054b50||footer.getUint16(4,true)||footer.getUint16(6,true)||
    footer.getUint16(20,true)||!entries||entries>18||footer.getUint16(8,true)!==entries||
    footer.getUint32(12,true)+footer.getUint32(16,true)!==file.size-22)fail("不支持带注释、多卷、ZIP64 或过多条目的工作簿。");
  const reader=new ZipReader(new BlobReader(file),{...options,strictness:"strict",checkSignature:true,checkOverlappingEntry:true});
  const parts=new Map<string,Element>(),printers=new Set<string>(),seen=new Set<string>();let total=0,tags=0;
  try{
    for await(const e of reader.getEntriesGenerator()){
      signal?.throwIfAborted();
      if(e.directory)throw Error("工作簿含未预期的目录项。");
      if(e.encrypted||![0,8].includes(e.compressionMethod)||!allowed.test(e.filename)||seen.has(e.filename)||seen.size>=18||e.uncompressedSize>limits.part||total+e.uncompressedSize>limits.expanded)fail("不支持此 XLSX：含额外对象、宏、重复文件或超出大小限制。");
      checkExtraFields(e.rawExtraField);
      // ZIP64 may exist solely in the local header even with a small standard
      // end-of-directory record; inspect before decompression, not only after.
      if(!Number.isSafeInteger(e.offset)||e.offset<0||e.offset+30>file.size-22)fail("ZIP 条目位置无效。");
      const local=new DataView(await file.slice(e.offset,e.offset+30).arrayBuffer());
      if(local.getUint32(0,true)!==0x04034b50)fail("ZIP 文件头无效。");
      if(local.getUint32(18,true)===0xffffffff||local.getUint32(22,true)===0xffffffff)fail("不支持 ZIP64 工作簿条目。");
      const extraAt=e.offset+30+local.getUint16(26,true),extraEnd=extraAt+local.getUint16(28,true);
      if(extraEnd>file.size-22)fail("ZIP 扩展字段超限。");
      checkExtraFields(new Uint8Array(await file.slice(extraAt,extraEnd).arrayBuffer()));
      seen.add(e.filename);
      const printer=e.filename.endsWith(".bin");
      if(printer&&e.uncompressedSize>65536)fail("打印机配置块过大。");
      const chunks:Uint8Array<ArrayBuffer>[]=[];let size=0;
      await e.getData(new WritableStream<Uint8Array>({write(b){signal?.throwIfAborted();size+=b.length;
        if(size>e.uncompressedSize||size>limits.part||total+size>limits.expanded)fail("工作簿展开大小超限。");if(!printer)chunks.push(new Uint8Array(b));}}),{...options,signal,checkSignature:true});
      if(size!==e.uncompressedSize)fail("工作簿长度不符。"); total+=size;
      if(printer){printers.add(e.filename);continue;} // discard inert printer data; never parse, return or download it
      const documentText=new TextDecoder("utf-8",{fatal:true}).decode(await new Blob(chunks).arrayBuffer());
      for(let n=documentText.indexOf("<");n>=0;n=documentText.indexOf("<",n+1))if(++tags>90000)fail("工作簿结构过大。");
      parts.set(e.filename,xml(documentText,e.filename));
    }
  }finally{await reader.close();}
  const content=root(parts,"[Content_Types].xml","Types",CT);
  const defaults=new Set<string>(),overrides=new Set<string>();
  const types:Record<string,string>={"xl/workbook.xml":prefix+"sheet.main+xml","xl/styles.xml":prefix+"styles+xml",
    "xl/sharedStrings.xml":prefix+"sharedStrings+xml","docProps/core.xml":"application/vnd.openxmlformats-package.core-properties+xml",
    "docProps/app.xml":"application/vnd.openxmlformats-officedocument.extended-properties+xml","xl/theme/theme1.xml":"application/vnd.openxmlformats-officedocument.theme+xml"};
  for(const e of content.children){
    const ct=e.getAttribute("ContentType")??"",ext=e.getAttribute("Extension")??"",part=e.getAttribute("PartName")??"";
    if(e.namespaceURI!==CT)fail("未知的内容类型。");
    if(e.localName==="Default"&&!defaults.has(ext)&&((ext==="xml"&&ct==="application/xml")||(ext==="rels"&&ct==="application/vnd.openxmlformats-package.relationships+xml")||(ext==="bin"&&printers.size>0&&ct===prefix+"printerSettings"))){defaults.add(ext);continue;}
    const path=part.slice(1);
    if(e.localName!=="Override"||!part.startsWith("/")||overrides.has(path)||!parts.has(path)||
       ct!==(path.startsWith("xl/worksheets/")?prefix+"worksheet+xml":types[path]))fail("不支持的内容声明（宏或其他格式）。");
    overrides.add(path);
  }
  if(!defaults.has("rels")||!overrides.has("xl/workbook.xml"))fail("不是标准的无宏 XLSX。");
  const outer=relations(root(parts,"_rels/.rels","Relationships",P),false);
  if(!Array.from(outer.values()).some(r=>r.kind==="officeDocument"))fail("缺少工作簿入口。");
  const book=root(parts,"xl/workbook.xml","workbook");
  const rels=relations(root(parts,"xl/_rels/workbook.xml.rels","Relationships",P),true);
  for(const r of [...outer.values(),...rels.values()])if(!parts.has(r.path))fail("工作簿关系指向缺失文件。");
  const sst=parts.has("xl/sharedStrings.xml")?root(parts,"xl/sharedStrings.xml","sst"):null;
  const strings=sst?kids(sst,"si").map(cellString):[];
  if(strings.length>20000)fail("工作簿文本条目过多。");
  const safeStyles=numericStyles(parts.has("xl/styles.xml")?root(parts,"xl/styles.xml","styleSheet"):undefined);
  const sheets:Sheet[]=[];const used=new Set<string>();
  for(const s of one(book,"sheets").children){
    const name=s.getAttribute("name")??"",rid=s.getAttributeNS(R,"id")??"",r=rels.get(rid);
    if(s.namespaceURI!==M||s.localName!=="sheet"||!["商品","SKU"].includes(name)||sheets.some(x=>x.name===name)||!r||r.kind!=="worksheet"||used.has(r.path))throw Error("工作表名称或关系不匹配。");
    used.add(r.path);sheets.push({name,rows:unpackRows(root(parts,r.path,"worksheet"),strings,name,safeStyles)});
  }
  const reached=new Set(["[Content_Types].xml","_rels/.rels","xl/_rels/workbook.xml.rels",...Array.from(outer.values(),v=>v.path),...Array.from(rels.values(),v=>v.path)]);
  for(const sheet of used){
    const relPath="xl/worksheets/_rels/"+sheet.slice(sheet.lastIndexOf("/")+1)+".rels";
    if(!parts.has(relPath))continue;
    const rs=root(parts,relPath,"Relationships",P),r=rs.firstElementChild;
    const m=/^\.\.\/printerSettings\/(printerSettings[12]\.bin)$/.exec(r?.getAttribute("Target")??"");
    if(rs.children.length!==1||r?.localName!=="Relationship"||r.namespaceURI!==P||r.getAttribute("Type")!==R+"/printerSettings"||r.hasAttribute("TargetMode")||!m)throw Error("工作表包含不支持的附件或外部引用。");
    const printPath="xl/printerSettings/"+m[1];
    if(!defaults.has("bin")||!printers.has(printPath)||!r.getAttribute("Id")||!kids(root(parts,sheet,"worksheet"),"pageSetup").some(n=>n.getAttributeNS(R,"id")===r.getAttribute("Id")))fail("打印机配置关系无效。");
    reached.add(relPath);reached.add(printPath);
  }
  for(const printer of printers)if(!reached.has(printer))fail("未声明的二进制附件。");
  for(const path of parts.keys()){
    if(!reached.has(path)||(/^xl\/worksheets\/sheet/.test(path)&&!used.has(path))||(!path.endsWith(".rels")&&path!=="[Content_Types].xml"&&!overrides.has(path)))fail("工作簿包含未声明的组件。");
  }
  return sheets;
}
