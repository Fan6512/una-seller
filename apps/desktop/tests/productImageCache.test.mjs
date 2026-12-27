import assert from "node:assert/strict";
import test from "node:test";
import {spawn} from "node:child_process";
import {once} from "node:events";
import {mkdtemp,rm} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {createServer} from "vite";
import {requireChrome} from "./chromeExecutable.mjs";
import {ProductThumbnailCache,publicThumbnailSource,thumbnailLimits,thumbnailDimensions,publicThumbnailDeadline} from "../src/productImageCache.ts";

const cdn=n=>"https://http2.mlstatic.com/D_NQ_NP_"+n+"-O.jpg";
const pixel="data:image/jpeg;base64,AA==";
const good=(now=performance.now())=>({data:pixel,expiresAt:now+1234});
test("only exact unsigned public product path enters cache",()=>{
  for(const ext of ["jpg","jpeg","png","webp"])assert.ok(publicThumbnailSource("https://http2.mlstatic.com/D_12-O."+ext));
  for(const url of [cdn(1)+"?token=a",cdn(1)+"#x",cdn(1).replace("http2.mlstatic.com","http2.mlstatic.com:443"),
    cdn(1).replace("http2.mlstatic.com","http2.mlstatic.com.attacker.invalid"),cdn(1).replace("https","http"),
    "https://someone@http2.mlstatic.com/D_1.jpg","https://http2.mlstatic.com/secret/D_1.jpg","https://other.invalid/D_1.jpg",
    "https://http2.mlstatic.com/D_..%2F1.jpg","https://http2.mlstatic.com/D_1.svg","data:image/png;base64,AA=="])
    assert.equal(publicThumbnailSource(url),false,url);
});
test("bounded LRU, monotonic expiry, failure cooldown and owner lifetime isolation",async()=>{
  let now=0,calls=0,fail=false;
  const cache=new ProductThumbnailCache(async()=>{calls++;return fail?null:good(now);},()=>now);
  const a=new AbortController(),b=new AbortController();
  for(let i=0;i<thumbnailLimits.entries;i++)assert.equal(await cache.get(cdn(i),a.signal),pixel);
  assert.equal(await cache.get(cdn(0),a.signal),pixel);assert.equal(calls,thumbnailLimits.entries);
  await cache.get(cdn(100),a.signal);await cache.get(cdn(0),a.signal);
  assert.equal(calls,thumbnailLimits.entries+1);
  await cache.get(cdn(1),a.signal);assert.equal(calls,thumbnailLimits.entries+2,"least-recent entry was not evicted");
  await cache.get(cdn(1),b.signal);assert.equal(calls,thumbnailLimits.entries+3,"owner B reused owner A entry");
  now+=1235;await cache.get(cdn(1),b.signal);assert.equal(calls,thumbnailLimits.entries+4);
  fail=true;assert.equal(await cache.get(cdn(9),b.signal),null);
  const after=calls;assert.equal(await cache.get(cdn(10),b.signal),null);assert.equal(calls,after,"failure caused repeated probe");
  a.abort();assert.equal(await cache.get(cdn(1),a.signal),null);
  now+=thumbnailLimits.cooldownMs+1;fail=false;assert.equal(await cache.get(cdn(10),b.signal),pixel);
});
test("pending work is shared, globally capped and cannot publish after logout",async()=>{
  const waiting=[],cache=new ProductThumbnailCache((url,life)=>new Promise(resolve=>waiting.push({url,life,resolve})));
  const a=new AbortController(),b=new AbortController();
  const p=cache.get(cdn(1),a.signal);
  assert.equal(p,cache.get(cdn(1),a.signal));
  const q=cache.get(cdn(2),a.signal),r=cache.get(cdn(3),a.signal);
  await Promise.resolve();assert.equal(waiting.length,thumbnailLimits.active);
  assert.equal(await cache.get(cdn(4),a.signal),null);
  a.abort();assert.equal(await cache.get(cdn(1),b.signal),null,"old physical work prematurely released slots");
  waiting.forEach(v=>v.resolve(good()));assert.deepEqual(await Promise.all([p,q,r]),[null,null,null]);
  const fresh=cache.get(cdn(1),b.signal);await Promise.resolve();assert.equal(waiting.length,4);
  waiting[3].resolve(good());assert.equal(await fresh,pixel);
});
test("cache byte cap and reject oversized derived payload",async()=>{
  let calls=0,n=0;
  const full="data:image/png;base64,"+"A".repeat(230000);
  const cache=new ProductThumbnailCache(async()=>{calls++;return {data:full,expiresAt:performance.now()+60000};});
  const a=new AbortController().signal;
  const count=Math.floor(thumbnailLimits.textBytes/(full.length*2));
  for(;n<count+1;n++)await cache.get(cdn(n),a);
  await cache.get(cdn(0),a);
  assert.equal(calls,count+2,"byte cap was not enforced");
  const oversized=new ProductThumbnailCache(async()=>({data:"data:image/png;base64,"+"A".repeat(thumbnailLimits.maxEntry),expiresAt:performance.now()+100}));
  assert.equal(await oversized.get(cdn(2),a),null);
});
test("freshness requires exposed valid Age and Date and fixes the monotonic deadline at headers",()=>{
  const date="Sun, 27 Dec 2026 04:00:00 GMT",wall=Date.parse(date)+500;
  const h=(overrides={})=>new Headers({"Cache-Control":"public, max-age=10",Age:"2",Date:date,...overrides});
  assert.equal(publicThumbnailDeadline(h(),100,400,wall),8100,"Age plus request delay must count");
  assert.equal(publicThumbnailDeadline(h({Age:"0"}),100,400,wall),9900,"origin date age must count");
  const missingAge=h(),missingDate=h();missingAge.delete("Age");missingDate.delete("Date");
  for(const headers of [missingAge,missingDate,h({Age:"0.5"}),h({Age:"-1"}),h({Age:"2, 2"}),
    h({Age:"9999999999999999999999"}),h({Date:"garbage"}),h({Date:"Mon, 27 Dec 2026 04:00:00 GMT"}),
    h({Date:"Sun, 27 Dec 2026 04:00:01 GMT"}),h({"Cache-Control":"public, max-age=2"}),
    h({"Cache-Control":"public, max-age=10, max-age=0"}),h({"Cache-Control":"private, max-age=10"}),
    h({"Cache-Control":'foo="x,public,max-age=300,y"'}),h({"Cache-Control":'public, max-age=10, foo="x"'}),
    h({"Cache-Control":"public, max-age=10, foo=x\\y"})])
    assert.equal(publicThumbnailDeadline(headers,100,400,wall),null);
  assert.equal(publicThumbnailDeadline(h({"Cache-Control":"public, max-age=31536000"}),100,400,wall),400+thumbnailLimits.ttlMs);
  assert.equal(publicThumbnailDeadline(h(),400,100,wall),null);
});
test("late decoding cannot extend a response deadline or publish a stale thumbnail",async()=>{
  let now=100,calls=0,release;
  const cache=new ProductThumbnailCache(()=>{calls++;return new Promise(resolve=>{release=resolve;});},()=>now);
  const a=new AbortController().signal;
  const pending=cache.get(cdn(1),a);await Promise.resolve();assert.equal(calls,1);
  now=1100;release({data:pixel,expiresAt:1100});
  assert.equal(await pending,null,"result expired at insertion but was published");
  assert.equal(await cache.get(cdn(1),a),null,"expired result was retained");
  now=1200;const b=new AbortController().signal;
  const next=cache.get(cdn(1),b);await Promise.resolve();
  now=1700;release({data:pixel,expiresAt:2200});assert.equal(await next,pixel);
  now=2199;assert.equal(await cache.get(cdn(1),b),pixel);assert.equal(calls,2);
  now=2200;const expired=cache.get(cdn(1),b);await Promise.resolve();assert.equal(calls,3,"entry TTL restarted at insertion");
  release(null);assert.equal(await expired,null);
});
test("dimension inspection rejects unbounded and malformed source bytes",()=>{
  const header=Buffer.alloc(33);Buffer.from([137,80,78,71,13,10,26,10]).copy(header);
  header.writeUInt32BE(13,8);header.write("IHDR",12);header.writeUInt32BE(100000,16);header.writeUInt32BE(100000,20);
  assert.equal(thumbnailDimensions(header,"image/png"),null);
  assert.equal(thumbnailDimensions(Buffer.from("<svg/>"),"image/png"),null);
  assert.equal(thumbnailDimensions(Buffer.from([255,216,255,192,0,2,255,217]),"image/jpeg"),null);
});

test("Chrome: actual image decode/resize and UI reuse, anonymous fetch gate, stale account and direct fallback",{timeout:90000},async t=>{
  const chrome=requireChrome();if(!chrome){t.skip("Chrome not installed");return;}
  const profile=await mkdtemp(join(tmpdir(),"una-thumbnail-cache-"));
  let server,child,timer,exited;
  try {
    let complete;const result=new Promise(r=>{complete=r;});
    server=await createServer({configFile:false,logLevel:"error",cacheDir:join(profile,"vite-cache"),server:{host:"127.0.0.1",port:0,hmr:false},optimizeDeps:{entries:["tests/fixtures/productImageCache.html"],include:["react","react-dom","react-dom/client","react/jsx-runtime"]},
      plugins:[{name:"fixture-transport",enforce:"pre",resolveId(id){if(id==="./auth")return "\0image-fixture-auth";},
        load(id){if(id==="\0image-fixture-auth")return "let life=new AbortController();export const authLifetime=()=>life.signal;window.__switchImageSession=()=>{life.abort();life=new AbortController();};";},
        configureServer(s){s.middlewares.use((req,res,next)=>{
          if(req.url!=="/fixture-result"||req.method!=="POST")return next();let body="";req.on("data",c=>{if(body.length<6000)body+=c;});
          req.on("end",()=>{res.end("ok");try{complete(JSON.parse(body));}catch{complete({error:"invalid fixture result"});}});
        });}}]});
    await server.listen();
    child=spawn(chrome,["--headless","--no-sandbox","--disable-gpu","--disable-background-networking","--disable-extensions","--no-first-run","--no-default-browser-check","--no-proxy-server",
      "--host-resolver-rules=MAP http2.mlstatic.com ~NOTFOUND, MAP *.invalid ~NOTFOUND","--user-data-dir="+profile,
      "http://127.0.0.1:"+server.httpServer.address().port+"/tests/fixtures/productImageCache.html"],{stdio:"ignore",windowsHide:true});
    exited=once(child,"exit").catch(()=>[]);
    const report=await Promise.race([result,new Promise(r=>{timer=setTimeout(()=>r({error:"fixture timed out"}),60_000);}),exited.then(()=>({error:"Chrome exited before reporting"}))]);
    assert.ok(!report.error,report.error);assert.equal(report.pass,true);
  }finally{clearTimeout(timer);if(child&&child.exitCode===null&&child.signalCode===null){child.kill();await exited;}await server?.close();await rm(profile,{recursive:true,force:true,maxRetries:8,retryDelay:200});}
});
