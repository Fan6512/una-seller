import assert from "node:assert/strict";
import test from "node:test";
import {imageLimits,inspectFile,invalidEdit,original,record,redo,undo} from "../src/localImageEdit.ts";

const size={width:300,height:200};
test("edit plan never mutates the original, validates both axes, rotations and exact pixel budget",()=>{
  const base=Object.freeze(original(size));
  for(const override of [{x:299},{y:-1},{cropW:0},{cropH:0.5},{width:0},{width:4097},{width:4000,height:3001},{height:Infinity},{angle:45},{background:"url"}])
    assert.ok(invalidEdit({...base,...override},size));
  assert.equal(invalidEdit({...base,width:4000,height:3000},size),"");
  const h={past:[],current:base,future:[]};
  let s=h;
  for(let i=0;i<30;i++)s=record(s,{...base,width:301+i});
  assert.equal(s.past.length,imageLimits.history);assert.equal(h.current,base);
  assert.deepEqual(redo(undo(s)),s);const fork=record(undo(s),base);assert.equal(fork.future.length,0);
  assert.equal(record(fork,{...base}),fork);
});
test("reject out-of-bounds or animated PNG and malformed JPEG before decoding",()=>{
  function png(w,h,extra=[]) {
    const chunk=(tag,buf)=>{const out=Buffer.alloc(12+buf.length);out.writeUInt32BE(buf.length);out.write(tag,4);buf.copy(out,8);return out;};
    const ihdr=Buffer.alloc(13);ihdr.writeUInt32BE(w);ihdr.writeUInt32BE(h,4);
    return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]),chunk("IHDR",ihdr),...extra.map(tag=>chunk(tag,Buffer.alloc(0))),chunk("IDAT",Buffer.from([1])),chunk("IEND",Buffer.alloc(0))]);
  }
  assert.deepEqual(inspectFile(png(3,2)),{width:3,height:2,type:"image/png"});
  for(const b of [Buffer.from("<svg/>"),png(0,8),png(4000,4000),png(4,4,["acTL"]),png(4,4,["fcTL"]),png(4,4,["IHDR"]),png(3,2).subarray(0,-1),Buffer.concat([png(3,2),Buffer.from([1])]),Buffer.from([255,216,255,192,0,255,255,217]),new Uint8Array(imageLimits.bytes+1)])
    assert.throws(()=>inspectFile(b));
});
test("walk complete JPEG scans, permitting stuffing/restarts but rejecting additional frames and tails",()=>{
  const segment=(marker,payload)=>{
    const b=Buffer.alloc(payload.length+4);b.set([0xff,marker]);b.writeUInt16BE(payload.length+2,2);b.set(payload,4);return b;
  };
  const start=Buffer.from([0xff,0xd8]),end=Buffer.from([0xff,0xd9]);
  const sof=segment(0xc2,[8,0,2,0,3,1,1,0x11,0]);
  const startScan=segment(0xda,[1,1,0,0,0,0]), endScan=segment(0xda,[1,1,0,1,63,0]);
  // FF00 is a literal entropy byte, so a subsequent D9 byte is not an end marker.
  const scan=Buffer.from([1,0xff,0,0xd9,0xff,0xd0,2]), dht=segment(0xc4,[1,2]);
  const jpeg=Buffer.concat([start,sof,startScan,scan,dht,endScan,scan,end]);
  assert.deepEqual(inspectFile(jpeg),{width:3,height:2,type:"image/jpeg"});
  for(const file of [
    Buffer.concat([jpeg,jpeg]),Buffer.concat([jpeg,Buffer.from([1]),end]),
    Buffer.concat([start,sof,startScan,scan,sof,endScan,scan,end]),
    Buffer.concat([start,sof,startScan,scan,start,end]),
    Buffer.concat([start,sof,startScan,scan,segment(0xdc,[0,8]),end]),
    Buffer.concat([start,sof,startScan,scan,Buffer.from([0xff,0xc4,0xff,0xff]),end]),
    Buffer.concat([start,sof,end]),Buffer.concat([start,sof,startScan,scan])
  ])assert.throws(()=>inspectFile(file));
});
