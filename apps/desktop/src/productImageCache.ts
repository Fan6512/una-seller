// Application-managed cache: local memory only, never merchant credentials or private/signed images.
export const thumbnailLimits={entries:64, textBytes:8*1024*1024, maxEntry:512*1024,
  active:3, ttlMs:5*60_000, cooldownMs:30_000, sourceBytes:4*1024*1024,
  sourceSide:4096, sourcePixels:12_000_000, edge:320, timeoutMs:8_000} as const;

// Only stable, public Mercado Libre picture paths can enter this cache. Other HTTPS
// URLs keep the original display-only path, including signed and arbitrary sources.
export function publicThumbnailSource(source:string) {
  return /^https:\/\/http2\.mlstatic\.com\/D_[A-Za-z0-9_-]{1,180}\.(?:jpe?g|png|webp)$/.test(source);
}
type Thumbnail={data:string;expiresAt:number};
type Entry={data:string; expires:number;bytes:number};
type Scope={ready:Map<string,Entry>;jobs:Map<string,Promise<string|null>>;bytes:number;pauseUntil:number};

// Shared by visible list images, not full-size previews. Single-flight per URL,
// at most three active operations in this webview even across session changes.
export class ProductThumbnailCache {
  private scopes=new WeakMap<AbortSignal,Scope>();
  private active=0;
  private readonly load:(url:string,life:AbortSignal)=>Promise<Thumbnail|null>;
  private readonly now:()=>number;
  constructor(load:(url:string,life:AbortSignal)=>Promise<Thumbnail|null>,now=()=>performance.now()) {
    this.load=load;this.now=now;
  }
  private scope(life:AbortSignal):Scope {
    let scope=this.scopes.get(life);
    if(!scope){
      scope={ready:new Map(),jobs:new Map(),bytes:0,pauseUntil:0};
      const current=scope;
      this.scopes.set(life,current);
      life.addEventListener("abort",()=>{current.ready.clear();current.jobs.clear();current.bytes=0;this.scopes.delete(life);},{once:true});
    }
    return scope;
  }
  private remove(s:Scope,url:string) {
    const old=s.ready.get(url);
    if(old){s.bytes-=old.bytes;s.ready.delete(url);}
  }
  discard(url:string,life:AbortSignal,data:string) {
    const s=this.scopes.get(life);
    if(s?.ready.get(url)?.data===data)this.remove(s,url);
  }
  get(url:string,life:AbortSignal):Promise<string|null> {
    if(life.aborted||!publicThumbnailSource(url))return Promise.resolve(null);
    const s=this.scope(life), now=this.now();
    for(const [key,v] of s.ready){if(v.expires<=now)this.remove(s,key);}
    const previous=s.ready.get(url);
    if(previous&&previous.expires>this.now()){s.ready.delete(url);s.ready.set(url,previous);return Promise.resolve(previous.data);}
    if(previous)this.remove(s,url);
    const job=s.jobs.get(url);if(job)return job;
    if(this.active>=thumbnailLimits.active||s.pauseUntil>now)return Promise.resolve(null);
    this.active++;
    // Start in a microtask so the in-flight record is installed before any result.
    const pending=Promise.resolve().then(()=>life.aborted?null:this.load(url,life)).then(result=>{
      if(life.aborted)return null;
      // The loader's deadline was fixed at response arrival; neither decode nor
      // insertion starts a new freshness window. Keep an independent max bound.
      if(!result||result.data.length*2>thumbnailLimits.maxEntry||!/^data:image\/(?:png|jpeg|webp);base64,[A-Za-z0-9+/=]+$/.test(result.data)||
        !Number.isFinite(result.expiresAt)||Math.min(result.expiresAt,now+thumbnailLimits.ttlMs)<=this.now()){
        s.pauseUntil=this.now()+thumbnailLimits.cooldownMs;
        return null;
      }
      const entry={data:result.data,expires:Math.min(result.expiresAt,now+thumbnailLimits.ttlMs),bytes:result.data.length*2};
      this.remove(s,url);s.ready.set(url,entry);s.bytes+=entry.bytes;
      while(s.ready.size>thumbnailLimits.entries||s.bytes>thumbnailLimits.textBytes){
        const key=s.ready.keys().next().value;if(key===undefined)break;
        this.remove(s,key);
      }
      if(entry.expires<=this.now()){this.remove(s,url);return null;}
      return entry.data;
    }).catch(()=>{if(!life.aborted)s.pauseUntil=this.now()+thumbnailLimits.cooldownMs;return null;})
      .finally(()=>{this.active--;if(s.jobs.get(url)===pending)s.jobs.delete(url);});
    s.jobs.set(url,pending);return pending;
  }
}

export function publicThumbnailDeadline(headers:Headers,startedAt:number,receivedAt:number,receivedWall:number):number|null{
  const policy=headers.get("cache-control")??"";
  // Only ordinary unquoted directives are recognized; quoted extensions or
  // escapes can contain commas and misleading directive-like text.
  if(/["\\]/.test(policy))return null;
  // Do not keep responses explicitly private, uncacheable, or requiring revalidation.
  if(!/(?:^|,)\s*public\s*(?:,|$)/i.test(policy)||/(?:^|,)\s*(?:private|no-store|no-cache)\b/i.test(policy))return null;
  const maxAges=policy.split(",").filter(v=>/^\s*max-age\b/i.test(v));
  const match=maxAges.length===1?maxAges[0].match(/^\s*max-age\s*=\s*(\d+)\s*$/i):null;
  const ageHeader=headers.get("age"),dateHeader=headers.get("date");
  // CORS may hide Age/Date. Missing is unknown, not Age=0. Ordinary image
  // display still works; only the optional application cache is denied.
  if(!match||ageHeader===null||!/^\d+$/.test(ageHeader)||!dateHeader)return null;
  const age=Number(ageHeader)*1000,maxAge=Number(match[1])*1000,date=Date.parse(dateHeader);
  if(!Number.isSafeInteger(age)||!Number.isSafeInteger(maxAge)||!Number.isFinite(date)||
    new Date(date).toUTCString()!==dateHeader||![startedAt,receivedAt,receivedWall].every(Number.isFinite)||
    receivedAt<startedAt||date>receivedWall)return null;
  // Corrected initial age: account for both origin Date and reported Age plus
  // elapsed request time. Convert once, at headers, to a monotonic deadline.
  const correctedAge=Math.max(receivedWall-date,age+receivedAt-startedAt);
  const remaining=Math.min(thumbnailLimits.ttlMs,maxAge-correctedAge);
  return remaining>0?receivedAt+remaining:null;
}
function safeSize(w:number,h:number) {
  return Number.isSafeInteger(w)&&Number.isSafeInteger(h)&&w>0&&h>0&&w<=thumbnailLimits.sourceSide&&
    h<=thumbnailLimits.sourceSide&&w*h<=thumbnailLimits.sourcePixels;
}
// Inspect common non-animated source headers before creating a full-size decoder.
export function thumbnailDimensions(bytes:Uint8Array,type:string):{width:number;height:number}|null {
  const d=new DataView(bytes.buffer,bytes.byteOffset,bytes.byteLength), n=bytes.length;
  const size=(width:number,height:number)=>safeSize(width,height)?{width,height}:null;
  if(type==="image/png"&&n>=33&&d.getUint32(0)===0x89504e47&&d.getUint32(4)===0x0d0a1a0a&&d.getUint32(8)===13&&d.getUint32(12)===0x49484452){
    const dim=size(d.getUint32(16),d.getUint32(20));if(!dim)return null;
    let idat=false;
    for(let i=33, count=0;i+12<=n&&++count<=8192;){
      const len=d.getUint32(i),tag=d.getUint32(i+4),next=i+12+len;
      if(next>n||[0x49484452,0x6163544c,0x6663544c,0x66644154].includes(tag))return null;
      if(tag===0x49444154)idat=true;
      if(tag===0x49454e44)return idat&&len===0&&next===n?dim:null;
      i=next;
    }
  }else if(type==="image/jpeg"&&n>=4&&bytes[0]===0xff&&bytes[1]===0xd8){
    let dims: ReturnType<typeof size>=null,scanned=false,entropy=false;
    for(let i=2,count=0;i<n&&++count<=8192;){
      if(entropy){i=bytes.indexOf(0xff,i);if(i<0)return null;}
      if(bytes[i++]!==0xff)return null;
      while(bytes[i]===0xff)i++;
      const marker=bytes[i++];
      if(entropy&&(marker===0||(marker>=0xd0&&marker<=0xd7))){--count;continue;}
      entropy=false;
      if(marker===0xd9)return scanned&&i===n?dims:null;
      if(i+2>n)return null;
      const len=d.getUint16(i);
      if(len<2||i+len>n)return null;
      if(marker===0xda){
        if(!dims||len<8||len!==6+2*bytes[i+2])return null;
        scanned=true;entropy=true;
      }else if([0xc0,0xc1,0xc2].includes(marker)){
        if(dims||len<11||len!==8+3*bytes[i+7])return null;
        dims=size(d.getUint16(i+5),d.getUint16(i+3));if(!dims)return null;
      }else if(marker!==0xfe&&(marker<0xe0||marker>0xef)&&![0xc4,0xdb,0xdd].includes(marker))return null;
      i+=len;
    }
  }else if(type==="image/webp"&&n>=26&&d.getUint32(0)===0x52494646&&d.getUint32(8)===0x57454250&&d.getUint32(4,true)+8===n){
    const tag=d.getUint32(12),len=d.getUint32(16,true);
    // Only simple single-chunk WebP is eligible. Extended/animated images retain direct display.
    if(20+len+(len&1)!==n)return null;
    if(tag===0x56503820&&len>=10&&bytes[23]===0x9d&&bytes[24]===1&&bytes[25]===0x2a)
      return size(d.getUint16(26,true)&0x3fff,d.getUint16(28,true)&0x3fff);
    if(tag===0x5650384c&&len>=5&&bytes[20]===0x2f){
      const bits=d.getUint32(21,true);return size((bits&0x3fff)+1,((bits>>>14)&0x3fff)+1);
    }
  }
  return null;
}

async function readBounded(response:Response,signal:AbortSignal):Promise<Uint8Array<ArrayBuffer>|null>{
  const count=Number(response.headers.get("content-length")??0);
  if(!response.body||!Number.isFinite(count)||count>thumbnailLimits.sourceBytes||count<0)return null;
  const reader=response.body.getReader(),bytes=new Uint8Array(thumbnailLimits.sourceBytes);
  let total=0;
  try{
    while(!signal.aborted){
      const next=await reader.read();if(next.done)break;
      if(total+next.value.byteLength>bytes.length)return null;
      bytes.set(next.value,total);total+=next.value.byteLength;
    }
    if(signal.aborted||total===0)return null;
    return bytes.slice(0,total);
  }finally{reader.releaseLock();}
}

export async function loadPublicThumbnail(url:string,life:AbortSignal,
  now=()=>performance.now(),wall=()=>Date.now()):Promise<Thumbnail|null>{
  if(life.aborted||!publicThumbnailSource(url)||typeof createImageBitmap!=="function")return null;
  const controller=new AbortController(),cancel=()=>controller.abort();
  life.addEventListener("abort",cancel,{once:true});
  const timer=setTimeout(cancel,thumbnailLimits.timeoutMs);
  let bitmap:ImageBitmap|undefined,canvas:HTMLCanvasElement|undefined;
  try{
    const startedAt=now();
    const response=await fetch(url,{method:"GET",credentials:"omit",mode:"cors",redirect:"error",cache:"no-store",
      referrerPolicy:"no-referrer",signal:controller.signal});
    if(!response.ok||response.status!==200||response.type!=="cors"||response.redirected||response.url!==url)return null;
    const expiresAt=publicThumbnailDeadline(response.headers,startedAt,now(),wall());
    const type=(response.headers.get("content-type")??"").trim().toLowerCase();
    if(expiresAt===null||!["image/jpeg","image/png","image/webp"].includes(type))return null;
    const bytes=await readBounded(response,controller.signal);if(!bytes)return null;
    const dim=thumbnailDimensions(bytes,type);if(!dim||controller.signal.aborted||now()>=expiresAt)return null;
    bitmap=await createImageBitmap(new Blob([bytes],{type}));
    if(controller.signal.aborted||now()>=expiresAt||!((bitmap.width===dim.width&&bitmap.height===dim.height)||(bitmap.width===dim.height&&bitmap.height===dim.width)))return null;
    const scale=Math.min(1,thumbnailLimits.edge/Math.max(bitmap.width,bitmap.height));
    canvas=document.createElement("canvas");
    canvas.width=Math.max(1,Math.round(bitmap.width*scale));canvas.height=Math.max(1,Math.round(bitmap.height*scale));
    const ctx=canvas.getContext("2d");if(!ctx)return null;
    ctx.drawImage(bitmap,0,0,canvas.width,canvas.height);
    const data=canvas.toDataURL(type==="image/jpeg"?"image/jpeg":"image/webp",0.82);
    return !controller.signal.aborted&&now()<expiresAt&&data.length*2<=thumbnailLimits.maxEntry?{data,expiresAt}:null;
  }catch{return null;}finally{
    clearTimeout(timer);life.removeEventListener("abort",cancel);cancel();bitmap?.close();
    if(canvas)canvas.width=canvas.height=1;
  }
}
export const productThumbnailCache=new ProductThumbnailCache(loadPublicThumbnail);
