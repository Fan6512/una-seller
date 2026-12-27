// IMG-02 restricted local background removal. No remote input, storage, model or product reference.
export const limits = {bytes:16*1024*1024, side:2048, pixels:2048*2048, preview:640, tolerance:64} as const;
export type Pixels = {width:number;height:number;rgba:Uint8ClampedArray};
export type Corner = "tl"|"tr"|"bl"|"br";
export type Background = "transparent"|"white";
export type Selection = {mask:Uint8Array;removed:number;remaining:number;sample:[number,number,number]};
const invalidFile = "请选择完整的单帧 PNG 或 JPEG。";
const tooLarge = "边长最多 2048 像素，文件最多 16 MiB。";
function validSize(w:number,h:number) {
  return Number.isSafeInteger(w)&&Number.isSafeInteger(h)&&w>0&&h>0&&w<=limits.side&&h<=limits.side&&w*h<=limits.pixels;
}
function checkImage(p:Pixels) {
  if(!validSize(p.width,p.height)||p.rgba.length!==4*p.width*p.height) throw Error(tooLarge);
}
export function inspectBackgroundFile(bytes:Uint8Array) {
  if(!bytes.length||bytes.length>limits.bytes) throw Error(tooLarge);
  const d=new DataView(bytes.buffer,bytes.byteOffset,bytes.byteLength);
  const size=(width:number,height:number,type:"image/png"|"image/jpeg")=>{
    if(!validSize(width,height)) throw Error(tooLarge);
    return {width,height,type};
  };
  if(bytes.length>=33&&d.getUint32(0)===0x89504e47&&d.getUint32(4)===0x0d0a1a0a) {
    if(d.getUint32(8)!==13||d.getUint32(12)!==0x49484452) throw Error(invalidFile);
    const dims=size(d.getUint32(16),d.getUint32(20),"image/png");
    let idat=false;
    for(let at=33,chunks=0;at+12<=bytes.length&&++chunks<=8192;) {
      const len=d.getUint32(at),tag=d.getUint32(at+4),next=at+12+len;
      if(next>bytes.length||[0x6163544c,0x6663544c,0x66644154,0x49484452].includes(tag)) throw Error(invalidFile);
      if(tag===0x49444154) idat=true;
      if(tag===0x49454e44) {
        if(idat&&len===0&&next===bytes.length)return dims;
        break;
      }
      at=next;
    }
  } else if(bytes[0]===255&&bytes[1]===216&&bytes.at(-2)===255&&bytes.at(-1)===217) {
    // Inspect every scan, not merely the first frame header; native decode validates actual image data.
    let dims:ReturnType<typeof size>|null=null,entropy=false,scanned=false;
    for(let at=2,segments=0;at<bytes.length&&++segments<=8192;) {
      if(entropy){at=bytes.indexOf(255,at);if(at<0)break;}
      if(bytes[at++]!==255)break;
      while(bytes[at]===255)at++;
      const tag=bytes[at++];
      if(entropy&&(tag===0||(tag>=0xd0&&tag<=0xd7))){--segments;continue;}
      entropy=false;
      if(tag===0xd9){if(dims&&scanned&&at===bytes.length)return dims;break;}
      if(at+2>bytes.length)break;
      const len=d.getUint16(at);
      if(len<2||at+len>bytes.length)break;
      if(tag===0xda) {
        if(!dims||len<8||len!==6+2*bytes[at+2]||bytes[at+2]===0)break;
        entropy=true;scanned=true;
      } else if(tag>=0xc0&&tag<=0xcf&&![0xc4,0xc8,0xcc].includes(tag)) {
        if(dims||![0xc0,0xc1,0xc2].includes(tag)||len<11||len!==8+3*bytes[at+7])break;
        dims=size(d.getUint16(at+5),d.getUint16(at+3),"image/jpeg");
      } else if(tag!==0xfe&&(tag<0xe0||tag>0xef)&&![0xc4,0xcc,0xdb,0xdd].includes(tag))break;
      at+=len;
    }
  }
  throw Error(invalidFile);
}

// One physical decode, segmentation or encode per webview, even after a modal closes.
let operation:symbol|null=null;
const listeners=new Set<()=>void>();
export const backgroundBusy=()=>operation!==null;
export function subscribeBackgroundBusy(listener:()=>void) {listeners.add(listener);return()=>{listeners.delete(listener);};}
function notify(){listeners.forEach(f=>f());}
async function one<T>(work:()=>Promise<T>):Promise<T>{
  if(operation)throw Error("上一项本地背景处理尚未结束。");
  const token=Symbol();operation=token;
  try{notify();return await work();}
  finally{if(operation===token){operation=null;notify();}}
}
const cancelled=()=>Error("本次处理已作废。");
const alive=()=>true;
export function decodeBackground(file:File,current:()=>boolean=alive):Promise<Pixels>{
  return one(async()=>{
    if(!file.size||file.size>limits.bytes)throw Error(tooLarge);
    const bytes=await file.arrayBuffer(),head=inspectBackgroundFile(new Uint8Array(bytes));
    if(!current())throw cancelled();
    if(typeof createImageBitmap!=="function")throw Error("当前客户端不支持本地图片解码。");
    const bitmap=await createImageBitmap(new Blob([bytes],{type:head.type}));
    const canvas=document.createElement("canvas");
    try {
      if(!current())throw cancelled();
      if(!((bitmap.width===head.width&&bitmap.height===head.height)||(bitmap.width===head.height&&bitmap.height===head.width)))throw Error("解码尺寸与原图不一致。");
      canvas.width=bitmap.width;canvas.height=bitmap.height;
      const ctx=canvas.getContext("2d",{willReadFrequently:true});
      if(!ctx)throw Error("无法创建本地画布。");
      ctx.drawImage(bitmap,0,0);
      return {width:bitmap.width,height:bitmap.height,rgba:ctx.getImageData(0,0,bitmap.width,bitmap.height).data};
    } finally {bitmap.close();canvas.width=canvas.height=1;}
  });
}
export function sampleCorner(p:Pixels,corner:Corner):[number,number,number] {
  checkImage(p);
  if(!["tl","tr","bl","br"].includes(corner))throw Error("请选择图片角落。");
  const x=corner.endsWith("r")?p.width-1:0,y=corner.startsWith("b")?p.height-1:0,i=4*(y*p.width+x);
  if(p.rgba[i+3]!==255)throw Error("该角落不是不透明背景，请选择其他角落。");
  return [p.rgba[i],p.rgba[i+1],p.rgba[i+2]];
}
const yieldTask=()=>new Promise<void>(resolve=>setTimeout(resolve,0));
export function analyzeBackground(p:Pixels,corner:Corner,tolerance:number,current:()=>boolean=alive):Promise<Selection>{
  return one(async()=>{
    if(!Number.isSafeInteger(tolerance)||tolerance<0||tolerance>limits.tolerance)throw Error("颜色容差须为 0–64 整数。");
    const sample=sampleCorner(p,corner),{width:w,height:h,rgba}=p,n=w*h;
    if(!current())throw cancelled();
    const mask=new Uint8Array(n),queue=new Uint32Array(n);
    let head=0,tail=0,removed=0;
    // Only original transparent pixels or opaque pixels matching the one explicit reference.
    const visit=(i:number)=>{
      if(mask[i])return;
      const q=i*4,a=rgba[q+3];
      if(a!==0&&(a!==255||Math.abs(rgba[q]-sample[0])>tolerance||Math.abs(rgba[q+1]-sample[1])>tolerance||Math.abs(rgba[q+2]-sample[2])>tolerance))return;
      mask[i]=1;queue[tail++]=i;if(a===255)removed++;
    };
    for(let x=0;x<w;x++){visit(x);visit((h-1)*w+x);}
    for(let y=1;y<h-1;y++){visit(y*w);visit(y*w+w-1);}
    // Four-connected, no recursion, no full-size RGBA copy. Yield and observe session cancellation.
    while(head<tail) {
      const end=head+65536;
      while(head<tail&&head<end){
        const i=queue[head++],x=i%w;
        if(x>0)visit(i-1);if(x<w-1)visit(i+1);if(i>=w)visit(i-w);if(i<n-w)visit(i+w);
      }
      if(head<tail){await yieldTask();if(!current())throw cancelled();}
    }
    let remaining=0;
    for(let i=0;i<n;i++){
      if(!mask[i]&&rgba[4*i+3]!==0)remaining++;
      if((i&0x3ffff)===0x3ffff&&i+1<n){await yieldTask();if(!current())throw cancelled();}
    }
    if(!current())throw cancelled();
    return {mask,removed,remaining,sample};
  });
}

function putPixel(source:Uint8ClampedArray,i:number,dest:Uint8ClampedArray,j:number,remove:boolean,white:boolean) {
  const q=i*4,k=j*4,a=remove?0:source[q+3];
  for(let c=0;c<3;c++) dest[k+c]=white?Math.round((source[q+c]*a+255*(255-a))/255):a===0?0:source[q+c];
  dest[k+3]=white?255:a;
}
function validateSelection(p:Pixels,s:Selection,background:Background) {
  checkImage(p);
  if(s.mask.length!==p.width*p.height||s.removed<1||s.remaining<1||!["transparent","white"].includes(background))throw Error("没有可确认的独立背景和主体，不能生成副本。");
}
export function renderBackgroundPreview(canvas:HTMLCanvasElement,p:Pixels,s?:Selection,background:Background="transparent") {
  checkImage(p);
  if(s&&s.mask.length!==p.width*p.height)throw Error("预览数据已失效。");
  const scale=Math.min(1,limits.preview/Math.max(p.width,p.height));
  const w=Math.max(1,Math.round(p.width*scale)),h=Math.max(1,Math.round(p.height*scale));
  canvas.width=w;canvas.height=h;
  const ctx=canvas.getContext("2d");if(!ctx)throw Error("预览不可用。");
  const frame=ctx.createImageData(w,h);
  for(let y=0;y<h;y++)for(let x=0;x<w;x++){
    const i=Math.min(p.height-1,Math.floor((y+.5)*p.height/h))*p.width+Math.min(p.width-1,Math.floor((x+.5)*p.width/w));
    putPixel(p.rgba,i,frame.data,y*w+x,!!s?.mask[i],!!s&&background==="white");
  }
  ctx.putImageData(frame,0,0);
}
export function encodeBackground(p:Pixels,s:Selection,background:Background,current:()=>boolean=alive):Promise<Blob>{
  return one(async()=>{
    validateSelection(p,s,background);
    const canvas=document.createElement("canvas");
    try{
      canvas.width=p.width;canvas.height=p.height;
      const ctx=canvas.getContext("2d");if(!ctx)throw Error("无法生成本地画布。");
      // Reuse a short strip to avoid retaining another full-size RGBA array.
      const rows=Math.min(64,p.height),strip=ctx.createImageData(p.width,rows);
      for(let y=0;y<p.height;y+=rows){
        if(!current())throw cancelled();
        const n=Math.min(rows,p.height-y)*p.width;
        for(let j=0;j<n;j++){const i=y*p.width+j;putPixel(p.rgba,i,strip.data,j,!!s.mask[i],background==="white");}
        ctx.putImageData(strip,0,y,0,0,p.width,Math.min(rows,p.height-y));
        if(y+rows<p.height)await yieldTask();
      }
      if(!current())throw cancelled();
      const png=await new Promise<Blob|null>(resolve=>canvas.toBlob(resolve,"image/png"));
      if(!current())throw cancelled();
      if(!png||!png.size||png.type!=="image/png"||png.size>limits.bytes)throw Error("PNG 无法导出或超过 16 MiB。");
      return png;
    }finally{canvas.width=canvas.height=1;}
  });
}
