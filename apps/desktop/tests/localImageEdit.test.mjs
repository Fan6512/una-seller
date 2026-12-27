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
