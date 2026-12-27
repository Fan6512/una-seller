// This module only understands local pixels. No owner, gallery, URL input, or storage contract.
export const imageLimits = { bytes: 16 * 1024 * 1024, side: 4096, pixels: 12_000_000, history: 20 } as const;
export type Geometry = { width: number; height: number };
export type Edit = { x: number; y: number; cropW: number; cropH: number; width: number; height: number;
  angle: 0 | 90 | 180 | 270; background: "transparent" | "white" };
export type History = { past: Edit[]; current: Edit; future: Edit[] };

export function validSize(w: number, h: number) {
  return Number.isSafeInteger(w) && Number.isSafeInteger(h) && w > 0 && h > 0 &&
    w <= imageLimits.side && h <= imageLimits.side && w * h <= imageLimits.pixels;
}

// One in-flight decode or full-size encode per webview, including after dialog close.
// Result invalidation belongs to the UI; it never releases the native operation's slot.
let operation: symbol|null = null;
const listeners = new Set<() => void>();
export const imageProcessing = () => operation!==null;
export function subscribeImageProcessing(listener: () => void) {
  listeners.add(listener); return () => { listeners.delete(listener); };
}
function notifyImageProcessing() { listeners.forEach(listener=>listener()); }
async function singleFlight<T>(work:()=>Promise<T>):Promise<T> {
  if(operation!==null) throw Error("上一次图片处理尚未结束，请稍后重试。");
  const token=Symbol();operation=token;
  try { notifyImageProcessing();return await work(); }
  finally { if(operation===token){operation=null;notifyImageProcessing();} }
}

const badFile = "仅支持完整的单帧 PNG 或 JPEG 原图。";
const badSize = "图片边长须在 1–4096 像素内，总像素不得超过 1200 万。";
export function inspectFile(bytes: Uint8Array): Geometry & {type: "image/png" | "image/jpeg"} {
  if (!bytes.length || bytes.length > imageLimits.bytes) throw Error("文件为空或超过 16 MiB。");
  const data = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const size = (w: number, h: number, type: "image/png" | "image/jpeg") => {
    if (!validSize(w,h)) throw Error(badSize);
    return { width:w, height:h, type };
  };
  if (bytes.length >= 33 && data.getUint32(0) === 0x89504e47 && data.getUint32(4) === 0x0d0a1a0a) {
    if (data.getUint32(8) !== 13 || data.getUint32(12) !== 0x49484452) throw Error(badFile);
    const dims = size(data.getUint32(16), data.getUint32(20), "image/png");
    // Reject animated PNG and extra headers/trailing data before asking the host to decode.
    let idat = false;
    for (let at=33, chunks=0; at+12<=bytes.length && ++chunks<=8192;) {
      const len = data.getUint32(at), tag = data.getUint32(at+4);
      const next = at + 12 + len;
      if (next>bytes.length || tag===0x6163544c || tag===0x6663544c || tag===0x66644154 || tag===0x49484452) throw Error(badFile);
      if (tag===0x49444154) idat=true;
      if (tag===0x49454e44) {
        if (!idat || len!==0 || next!==bytes.length) throw Error(badFile);
        return dims;
      }
      at=next;
    }
    throw Error(badFile);
  }
  if (bytes[0]===0xff && bytes[1]===0xd8 && bytes.at(-2)===0xff && bytes.at(-1)===0xd9) {
    // Walk all scans (including progressive JPEG), not just the first SOS.
    // Entropy bytes can contain FF00 byte stuffing and restart markers; only the
    // first real EOI, at the exact end of the file, is accepted. A second SOF or
    // SOI, DNL, truncated segment, extra image or raw trailing payload is rejected.
    let dims: ReturnType<typeof size> | null=null, scanned=false, entropy=false;
    for (let at=2, segments=0; at<bytes.length && ++segments<=8192;) {
      if(entropy) {
        at=bytes.indexOf(0xff,at);
        if(at<0) break;
      }
      if(bytes[at++]!==0xff) break;
      while(bytes[at]===0xff) at++;
      const tag=bytes[at++];
      if(entropy && (tag===0 || (tag>=0xd0 && tag<=0xd7))) {--segments;continue;}
      entropy=false;
      if(tag===0xd9) { if(dims && scanned && at===bytes.length) return dims; break; }
      if(at+2>bytes.length) break;
      const len=data.getUint16(at);
      if(len<2 || at+len>bytes.length) break;
      if(tag===0xda) {
        if(!dims || len<8 || len!==6+2*bytes[at+2] || bytes[at+2]===0) break;
        scanned=true;entropy=true;
      } else if (tag>=0xc0 && tag<=0xcf && ![0xc4,0xc8,0xcc].includes(tag)) {
        if(dims || ![0xc0,0xc1,0xc2].includes(tag) || len<11 || len!==8+3*bytes[at+7]) break;
        dims=size(data.getUint16(at+5), data.getUint16(at+3),"image/jpeg");
      } else if(tag!==0xfe && (tag<0xe0 || tag>0xef) && ![0xc4,0xcc,0xdb,0xdd].includes(tag)) break;
      at+=len;
    }
  }
  throw Error(badFile);
}
export function original(size: Geometry): Edit {
  return { x:0,y:0,cropW:size.width,cropH:size.height,width:size.width,height:size.height,angle:0,background:"transparent" };
}
export function invalidEdit(e: Edit, source: Geometry): string {
  if (!Number.isSafeInteger(e.x)||!Number.isSafeInteger(e.y)||e.x<0||e.y<0||!validSize(e.cropW,e.cropH)||
    e.x+e.cropW>source.width || e.y+e.cropH>source.height) return "裁剪范围必须位于原图内，且宽高为正整数。";
  if (!validSize(e.width,e.height)) return badSize;
  return [0,90,180,270].includes(e.angle) && ["transparent","white"].includes(e.background) ? "" : "不支持此旋转或背景。";
}
export function sameEdit(a:Edit,b:Edit) {
  return (Object.keys(a) as (keyof Edit)[]).every(k=>a[k]===b[k]);
}
export function record(h:History,e:Edit):History {
  return sameEdit(h.current,e)?h:{past:[...h.past,h.current].slice(-imageLimits.history),current:e,future:[]};
}
export function undo(h:History):History {
  return h.past.length?{past:h.past.slice(0,-1),current:h.past[h.past.length-1],future:[h.current,...h.future]}:h;
}
export function redo(h:History):History {
  return h.future.length?{past:[...h.past,h.current],current:h.future[0],future:h.future.slice(1)}:h;
}
export function decodeLocal(file:File):Promise<ImageBitmap> {
  return singleFlight(()=>decodeFile(file));
}
async function decodeFile(file:File):Promise<ImageBitmap> {
  if(!file.size || file.size>imageLimits.bytes) throw Error("文件为空或超过 16 MiB。");
  const bytes=await file.arrayBuffer(), head=inspectFile(new Uint8Array(bytes));
  if (typeof createImageBitmap!=="function") throw Error("此客户端不支持安全的本地图片解码。");
  let bitmap:ImageBitmap;
  try { bitmap=await createImageBitmap(new Blob([bytes],{type:head.type})); }
  catch { throw Error("文件无法解码，请选择完好的 PNG 或 JPEG 原图。"); }
  // EXIF orientation may swap axes. No arbitrary post-decode geometry is accepted.
  if (!((bitmap.width===head.width&&bitmap.height===head.height)||(bitmap.width===head.height&&bitmap.height===head.width))) {
    bitmap.close(); throw Error("解码尺寸与原图不符。");
  }
  return bitmap;
}
export function drawEdit(canvas:HTMLCanvasElement, bitmap:ImageBitmap, edit:Edit, preview=false) {
  const issue=invalidEdit(edit, bitmap);
  if(issue) throw Error(issue);
  const scale=preview?Math.min(1,1000/Math.max(edit.width,edit.height)):1;
  canvas.width=Math.max(1,Math.round(edit.width*scale));
  canvas.height=Math.max(1,Math.round(edit.height*scale));
  const ctx=canvas.getContext("2d"); if(!ctx) throw Error("当前客户端无法创建画布。");
  if(edit.background==="white"){ctx.fillStyle="#fff";ctx.fillRect(0,0,canvas.width,canvas.height);}
  const sideways=edit.angle===90||edit.angle===270;
  const fit=Math.min(canvas.width/(sideways?edit.cropH:edit.cropW),canvas.height/(sideways?edit.cropW:edit.cropH));
  const w=edit.cropW*fit,h=edit.cropH*fit;
  ctx.translate(canvas.width/2,canvas.height/2);ctx.rotate(edit.angle*Math.PI/180);
  ctx.drawImage(bitmap,edit.x,edit.y,edit.cropW,edit.cropH,-w/2,-h/2,w,h);
}
export function exportPng(bitmap:ImageBitmap, edit:Edit):Promise<Blob> {
  return singleFlight(()=>encodePng(bitmap,edit));
}
async function encodePng(bitmap:ImageBitmap, edit:Edit):Promise<Blob> {
  const canvas=document.createElement("canvas");
  try {
    drawEdit(canvas,bitmap,edit);
    const blob=await new Promise<Blob|null>(resolve=>canvas.toBlob(resolve,"image/png"));
    if(!blob?.size || blob.type!=="image/png" || blob.size>imageLimits.bytes) throw Error("无法导出或 PNG 超过 16 MiB，请缩小输出尺寸。");
    return blob;
  } finally { canvas.width=canvas.height=1; }
}
