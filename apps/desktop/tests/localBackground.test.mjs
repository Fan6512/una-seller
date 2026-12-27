import {decodeLocal,exportPng} from "../src/localImageEdit.ts";
import { imageProcessing } from "../src/localImageProcessing.ts";
import assert from "node:assert/strict";
import test from "node:test";
import {analyzeBackground,inspectBackgroundFile,limits,sampleCorner} from "../src/localBackground.ts";

function pixels(w=7,h=7) {
  const rgba=new Uint8ClampedArray(w*h*4);
  for(let i=0;i<w*h;i++)rgba.set([240,240,240,255],i*4);
  return {width:w,height:h,rgba};
}
function point(p,x,y,c){p.rgba.set(c,(y*p.width+x)*4);}
test("edge-connected four-neighbor removal preserves enclosed matching color and translucent foreground",async()=>{
  const p=pixels();
  for(let y=2;y<=4;y++)for(let x=2;x<=4;x++)point(p,x,y,[0,0,200,255]);
  point(p,3,3,[240,240,240,255]);point(p,1,0,[233,240,244,255]);
  point(p,1,3,[0,0,0,128]);point(p,0,3,[0,0,0,0]);
  const before=p.rgba.slice(),s=await analyzeBackground(p,"tl",12);
  assert.deepEqual(s.sample,[240,240,240]);
  assert.equal(s.mask[1],1);assert.equal(s.mask[3*7+3],0);assert.equal(s.mask[3*7+1],0);
  assert.equal(s.mask[3*7],1);assert.equal(s.removed,38);assert.equal(s.remaining,10);
  const exact=await analyzeBackground(p,"tl",0);assert.equal(exact.mask[1],0);assert.equal(exact.removed,37);
  assert.deepEqual(p.rgba,before);assert.equal(imageProcessing(),false);
});
test("never treats diagonal-only color as connected and identifies all-background",async()=>{
  const p=pixels(3,3);
  for(let y=0;y<3;y++)for(let x=0;x<3;x++)point(p,x,y,[0,0,200,255]);
  point(p,0,0,[240,240,240,255]);point(p,1,1,[240,240,240,255]);
  const s=await analyzeBackground(p,"tl",0);assert.equal(s.removed,1);assert.equal(s.mask[4],0);
  const blank=await analyzeBackground(pixels(2,2),"tl",0);assert.equal(blank.remaining,0);
  point(p,0,0,[0,0,0,0]);assert.throws(()=>sampleCorner(p,"tl"));
  await assert.rejects(analyzeBackground(p,"tl",65));assert.equal(imageProcessing(),false);
});
test("bounded processing rejects overlap, releases cancelled operation and never mutates pixels",async()=>{
  const p=pixels(400,400);let current=true;
  const first=analyzeBackground(p,"tl",0,()=>current);
  assert.equal(imageProcessing(),true);await assert.rejects(analyzeBackground(p,"tl",0),/尚未结束/);
  // Pin both crop entry points while background segmentation has yielded but still owns the slot.
  const noRead={get size(){throw Error("unexpected crop file access");}};
  await assert.rejects(decodeLocal(noRead),/尚未结束/);
  await assert.rejects(exportPng(null,null),/尚未结束/);
  current=false;await assert.rejects(first,/已作废/);assert.equal(imageProcessing(),false);
  assert.equal((await analyzeBackground(p,"tl",0)).removed,160000);
});
test("strict input framing checks before decode and caps allocation geometry",()=>{
  const chunk=(tag,body)=>{const b=Buffer.alloc(body.length+12);b.writeUInt32BE(body.length);b.write(tag,4);b.set(body,8);return b;};
  function png(w,h,extra=[]){const dims=Buffer.alloc(13);dims.writeUInt32BE(w);dims.writeUInt32BE(h,4);
    return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]),chunk("IHDR",dims),...extra.map(t=>chunk(t,Buffer.alloc(0))),chunk("IDAT",Buffer.from([1])),chunk("IEND",Buffer.alloc(0))]);}
  assert.deepEqual(inspectBackgroundFile(png(2048,2048)),{width:2048,height:2048,type:"image/png"});
  const marker=(n,p)=>Buffer.from([255,n,0,p.length+2,...p]),soi=Buffer.from([255,216]),eoi=Buffer.from([255,217]);
  const sof=marker(0xc2,[8,0,2,0,3,1,1,0x11,0]),scan=marker(0xda,[1,1,0,0,0,0]),stuff=Buffer.from([1,255,0,217,255,0xd0,2]);
  const jpg=Buffer.concat([soi,sof,scan,stuff,scan,stuff,eoi]);
  assert.deepEqual(inspectBackgroundFile(jpg),{width:3,height:2,type:"image/jpeg"});
  for(const bad of [Buffer.from("<svg/>"),png(2049,1),png(0,1),png(3,3,["acTL"]),png(3,3,["fcTL"]),png(3,3,["IHDR"]),
    Buffer.concat([png(3,3),Buffer.from([1])]),Buffer.concat([jpg,jpg]),Buffer.concat([soi,sof,scan,stuff,sof,eoi]),
    Buffer.concat([soi,sof,scan,stuff,marker(0xdc,[0,8]),eoi]),new Uint8Array(limits.bytes+1)])assert.throws(()=>inspectBackgroundFile(bad));
});
